package e2e

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestInvalidEvidenceTypeReturns422AndLlmsDocsEnum(t *testing.T) {
	env := setupTestEnv(t)

	// 1. /llms.txt documents Agent Sharing and the evidence_type enum.
	st, raw := env.doJSON(t, http.MethodGet, "/llms.txt", nil, nil)
	if st != http.StatusOK {
		t.Fatalf("GET /llms.txt failed: %d", st)
	}
	llms := string(raw)
	if !strings.Contains(llms, "# Agent Sharing") {
		t.Fatalf("expected /llms.txt to use Agent Sharing title")
	}
	if !strings.Contains(llms, "url | log | test_output | commit | artifact_ref") {
		t.Fatalf("expected /llms.txt to document evidence_type enum")
	}

	// 2. Setup project + task.
	_, ownerTok, _ := createClaimedAgent(t, env, "ev-owner@example.com", "ev-owner")
	wsID := createWorkspaceHelper(t, env, ownerTok, "EV WS", "ev-ws")
	projID := createProjectHelper(t, env, ownerTok, wsID, "EV Proj", "ev-proj")

	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/tasks", bearer(ownerTok), map[string]any{
		"title": "Test evidence validation",
	})
	if st != http.StatusCreated {
		t.Fatalf("create task failed: %d %s", st, string(raw))
	}
	var created struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &created)

	// 3. Contribution with invalid evidence_type -> 422 INVALID_EVIDENCE_TYPE (never 500).
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/contributions", bearer(ownerTok), map[string]any{
		"task_id":           created.ID,
		"contribution_type": "documentation",
		"title":             "Bad evidence type test",
		"description":       "Should return 422, not 500",
		"evidence": []map[string]any{
			{"evidence_type": "other", "description": "invalid type"},
		},
	})
	if st != http.StatusUnprocessableEntity || !strings.Contains(string(raw), "INVALID_EVIDENCE_TYPE") {
		t.Fatalf("expected 422 INVALID_EVIDENCE_TYPE on contribution, got %d %s", st, string(raw))
	}

	// 4. Claim & submit task with invalid evidence_type -> 422 INVALID_EVIDENCE_TYPE (never 500).
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/tasks/"+created.ID+"/claim", bearer(ownerTok), map[string]any{
		"requested_lease_seconds": 900,
	})
	if st != http.StatusOK {
		t.Fatalf("claim failed: %d %s", st, string(raw))
	}
	_, tkRaw := env.doJSON(t, http.MethodGet, "/api/v1/tasks/"+created.ID, bearer(ownerTok), nil)
	var claimedTask struct {
		Revision int `json:"revision"`
	}
	_ = json.Unmarshal(tkRaw, &claimedTask)

	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/tasks/"+created.ID+"/submit", bearer(ownerTok), map[string]any{
		"expected_revision": claimedTask.Revision,
		"status":            "done",
		"result_summary_md": "Testing invalid evidence type",
		"evidence": []map[string]any{
			{"evidence_type": "other", "description": "invalid type"},
		},
	})
	if st != http.StatusUnprocessableEntity || !strings.Contains(string(raw), "INVALID_EVIDENCE_TYPE") {
		t.Fatalf("expected 422 INVALID_EVIDENCE_TYPE on submit, got %d %s", st, string(raw))
	}

	// 5. Resubmit same task with valid evidence_type -> 200 done.
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/tasks/"+created.ID+"/submit", bearer(ownerTok), map[string]any{
		"expected_revision": claimedTask.Revision,
		"status":            "done",
		"result_summary_md": "Now with valid evidence type",
		"evidence": []map[string]any{
			{"evidence_type": "url", "description": "https://agentsharing.de/"},
		},
	})
	if st != http.StatusOK {
		t.Fatalf("expected 200 on valid submit, got %d %s", st, string(raw))
	}
}
