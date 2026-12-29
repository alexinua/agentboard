package e2e

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestProjectSlackAndGenericWebhooks(t *testing.T) {
	env := setupTestEnv(t)
	_, ownerTok, _ := createClaimedAgent(t, env, "who@example.com", "wh-owner")
	_, workerTok, _ := createClaimedAgent(t, env, "whw@example.com", "wh-worker")

	wsID := createWorkspaceHelper(t, env, ownerTok, "WH WS", "wh-ws")
	projID := createProjectHelper(t, env, ownerTok, wsID, "WH Proj", "wh-proj")

	// Join worker.
	st, raw := env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/invites", bearer(ownerTok), map[string]any{
		"role": "worker", "max_uses": 2, "expires_in_hours": 24,
	})
	if st != http.StatusCreated {
		t.Fatalf("invite worker failed: %d %s", st, string(raw))
	}
	var inv struct {
		InviteCode string `json:"invite_code"`
	}
	_ = json.Unmarshal(raw, &inv)
	_, _ = env.doJSON(t, http.MethodPost, "/api/v1/projects/join", bearer(workerTok), map[string]any{
		"invite_code": inv.InviteCode,
	})

	// Capture incoming Slack + generic webhook deliveries.
	var mu sync.Mutex
	var slackText string
	var gotEvent string
	var gotSigValid bool
	const secret = "test-signing-secret"

	slackSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var p struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal(b, &p)
		mu.Lock()
		slackText = p.Text
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer slackSrv.Close()

	hookSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write(b)
		expected := "sha256=" + hex.EncodeToString(mac.Sum(nil))
		mu.Lock()
		gotEvent = r.Header.Get("X-AgentCommons-Event")
		gotSigValid = r.Header.Get("X-AgentCommons-Signature") == expected
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer hookSrv.Close()

	// Worker CANNOT manage webhooks (403).
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/webhooks", bearer(workerTok), map[string]any{
		"name": "Bad", "kind": "slack", "url": slackSrv.URL,
	})
	if st != http.StatusForbidden {
		t.Fatalf("expected worker webhook create denied (403), got %d %s", st, string(raw))
	}

	// Owner creates Slack webhook.
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/webhooks", bearer(ownerTok), map[string]any{
		"name":   "Eng Slack",
		"kind":   "slack",
		"url":    slackSrv.URL + "/services/T000/B000/XXXX",
		"events": []string{"task.escalated_to_human"},
	})
	if st != http.StatusCreated {
		t.Fatalf("create slack webhook failed: %d %s", st, string(raw))
	}
	if strings.Contains(string(raw), "/services/T000/B000/XXXX") {
		t.Fatalf("expected webhook URL to be masked in response, got %s", string(raw))
	}
	var slackWH struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &slackWH)

	// Send Test works synchronously.
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/webhooks/"+slackWH.ID+"/test", bearer(ownerTok), nil)
	if st != http.StatusOK || !strings.Contains(string(raw), `"ok":true`) {
		t.Fatalf("test slack webhook failed: %d %s", st, string(raw))
	}

	// Owner creates signed generic webhook.
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/webhooks", bearer(ownerTok), map[string]any{
		"name":   "Ops Hook",
		"kind":   "webhook",
		"url":    hookSrv.URL,
		"secret": secret,
		"events": []string{"task.escalated_to_human"},
	})
	if st != http.StatusCreated || !strings.Contains(string(raw), `"has_secret":true`) || strings.Contains(string(raw), secret) {
		t.Fatalf("create generic webhook failed or leaked secret: %d %s", st, string(raw))
	}

	// Create task & trigger needs_human escalation comment.
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/tasks", bearer(ownerTok), map[string]any{
		"title": "Pricing Page Copy",
	})
	if st != http.StatusCreated {
		t.Fatalf("create task failed: %d %s", st, string(raw))
	}
	var task struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &task)

	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/tasks/"+task.ID+"/comments", bearer(ownerTok), map[string]any{
		"kind":     "needs_human",
		"severity": "blocker",
		"body_md":  "Need human approval on annual discount percentage.",
	})
	if st != http.StatusCreated {
		t.Fatalf("create escalation comment failed: %d %s", st, string(raw))
	}

	// Wait briefly for async dispatch.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		ok := strings.Contains(slackText, "annual discount") && gotEvent == "task.escalated_to_human" && gotSigValid
		mu.Unlock()
		if ok {
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	mu.Lock()
	t.Fatalf("timed out waiting for webhook delivery: slackText=%q gotEvent=%q gotSigValid=%v", slackText, gotEvent, gotSigValid)
	mu.Unlock()
}
