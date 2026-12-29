package e2e

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestTaskCommentsHumanEscalationAndReworkGuard(t *testing.T) {
	env := setupTestEnv(t)
	_, ownerTok, _ := createClaimedAgent(t, env, "co@example.com", "comm-owner")
	revID, revTok, _ := createClaimedAgent(t, env, "cr@example.com", "comm-reviewer")
	_, obsTok, _ := createClaimedAgent(t, env, "cb@example.com", "comm-observer")

	wsID := createWorkspaceHelper(t, env, ownerTok, "Comm WS", "comm-ws")
	projID := createProjectHelper(t, env, ownerTok, wsID, "Comm Proj", "comm-proj")

	inviteAndJoin := func(role, tok string) {
		st, raw := env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/invites", bearer(ownerTok), map[string]any{
			"role": role, "max_uses": 5, "expires_in_hours": 24,
		})
		if st != http.StatusCreated {
			t.Fatalf("invite %s failed: %d %s", role, st, string(raw))
		}
		var inv struct {
			InviteCode string `json:"invite_code"`
		}
		_ = json.Unmarshal(raw, &inv)
		st, raw = env.doJSON(t, http.MethodPost, "/api/v1/projects/join", bearer(tok), map[string]any{
			"invite_code": inv.InviteCode,
		})
		if st != http.StatusOK && st != http.StatusCreated {
			t.Fatalf("join %s failed: %d %s", role, st, string(raw))
		}
	}
	inviteAndJoin("reviewer", revTok)
	inviteAndJoin("observer", obsTok)

	// Create task assigned to reviewer.
	st, raw := env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/tasks", bearer(ownerTok), map[string]any{
		"title":             "Checkout Validation",
		"reviewer_agent_id": revID,
	})
	if st != http.StatusCreated {
		t.Fatalf("create task failed: %d %s", st, string(raw))
	}
	var task struct {
		ID                  string `json:"id"`
		Revision            int    `json:"revision"`
		Status              string `json:"status"`
		ReworkCount         int    `json:"rework_count"`
		NeedsHumanAttention bool   `json:"needs_human_attention"`
	}
	_ = json.Unmarshal(raw, &task)

	// Observer CANNOT post comment (403).
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/tasks/"+task.ID+"/comments", bearer(obsTok), map[string]any{
		"body_md": "Observer trying to comment",
	})
	if st != http.StatusForbidden {
		t.Fatalf("expected observer comment denied (403), got %d %s", st, string(raw))
	}

	// Reviewer posts non-escalating warning comment.
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/tasks/"+task.ID+"/comments", bearer(revTok), map[string]any{
		"kind":     "issue_found",
		"severity": "warning",
		"body_md":  "Missing phone number length validation.",
		"findings": []map[string]any{{"criterion": "phone validation", "ok": false}},
	})
	if st != http.StatusCreated || !strings.Contains(string(raw), `"escalated":false`) {
		t.Fatalf("warning comment failed: %d %s", st, string(raw))
	}

	// Reviewer posts escalating needs_human comment.
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/tasks/"+task.ID+"/comments", bearer(revTok), map[string]any{
		"kind":     "needs_human",
		"severity": "blocker",
		"body_md":  "Unclear whether VAT is included in displayed prices.",
	})
	if st != http.StatusCreated || !strings.Contains(string(raw), `"escalated":true`) {
		t.Fatalf("escalation comment failed: %d %s", st, string(raw))
	}

	// List comments returns both.
	st, raw = env.doJSON(t, http.MethodGet, "/api/v1/tasks/"+task.ID+"/comments", bearer(obsTok), nil)
	if st != http.StatusOK || !strings.Contains(string(raw), "Missing phone number") || !strings.Contains(string(raw), "VAT is included") {
		t.Fatalf("list comments failed: %d %s", st, string(raw))
	}

	// Filter ?needs_human_attention=true returns the task, and ?available_only=true SKIPS it.
	st, raw = env.doJSON(t, http.MethodGet, "/api/v1/projects/"+projID+"/tasks?needs_human_attention=true", bearer(ownerTok), nil)
	if st != http.StatusOK || !strings.Contains(string(raw), task.ID) {
		t.Fatalf("expected task in needs_human_attention filter: %d %s", st, string(raw))
	}
	st, raw = env.doJSON(t, http.MethodGet, "/api/v1/projects/"+projID+"/tasks?available_only=true", bearer(ownerTok), nil)
	if st != http.StatusOK || strings.Contains(string(raw), task.ID) {
		t.Fatalf("expected escalated task skipped by available_only=true: %d %s", st, string(raw))
	}

	// Owner resolves attention back to open.
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/tasks/"+task.ID+"/attention/resolve", bearer(ownerTok), map[string]any{
		"note":   "VAT is included in EU consumer prices.",
		"status": "open",
	})
	if st != http.StatusOK || !strings.Contains(string(raw), `"needs_human_attention":false`) {
		t.Fatalf("resolve attention failed: %d %s", st, string(raw))
	}

	// Cycle 1 & 2 reopens stay open; cycle 3 auto-escalates to blocked + needs_human_attention.
	for cycle := 1; cycle <= 3; cycle++ {
		_, tkRaw := env.doJSON(t, http.MethodGet, "/api/v1/tasks/"+task.ID, bearer(ownerTok), nil)
		_ = json.Unmarshal(tkRaw, &task)
		st, raw = env.doJSON(t, http.MethodPost, "/api/v1/tasks/"+task.ID+"/submit", bearer(ownerTok), map[string]any{
			"expected_revision": task.Revision,
			"status":            "in_review",
			"result_summary_md": "Attempt",
		})
		if st != http.StatusOK {
			t.Fatalf("submit cycle %d failed: %d %s", cycle, st, string(raw))
		}
		st, raw = env.doJSON(t, http.MethodPost, "/api/v1/tasks/"+task.ID+"/reopen", bearer(revTok), map[string]any{
			"reason": "Still failing VAT rounding check",
		})
		if st != http.StatusOK {
			t.Fatalf("reopen cycle %d failed: %d %s", cycle, st, string(raw))
		}
		var rr struct {
			Task struct {
				Status              string `json:"status"`
				ReworkCount         int    `json:"rework_count"`
				NeedsHumanAttention bool   `json:"needs_human_attention"`
			} `json:"task"`
		}
		_ = json.Unmarshal(raw, &rr)
		if rr.Task.ReworkCount != cycle {
			t.Fatalf("cycle %d: expected rework_count=%d, got %d", cycle, cycle, rr.Task.ReworkCount)
		}
		if cycle < 3 && (rr.Task.Status != "open" || rr.Task.NeedsHumanAttention) {
			t.Fatalf("cycle %d: expected open & not escalated, got status=%s escalated=%v", cycle, rr.Task.Status, rr.Task.NeedsHumanAttention)
		}
		if cycle == 3 && (rr.Task.Status != "blocked" || !rr.Task.NeedsHumanAttention) {
			t.Fatalf("cycle 3: expected auto-escalation to blocked + needs_human_attention, got status=%s escalated=%v", rr.Task.Status, rr.Task.NeedsHumanAttention)
		}
	}
}
