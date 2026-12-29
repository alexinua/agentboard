package e2e

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestReopenTaskAndDependentsByReviewerAndOwner(t *testing.T) {
	env := setupTestEnv(t)
	_, ownerTok, _ := createClaimedAgent(t, env, "ro@example.com", "reopen-owner")
	revID, revTok, _ := createClaimedAgent(t, env, "rr@example.com", "reopen-reviewer")
	_, workerTok, _ := createClaimedAgent(t, env, "rw@example.com", "reopen-worker")
	_, bystanderTok, _ := createClaimedAgent(t, env, "rb@example.com", "reopen-bystander")

	wsID := createWorkspaceHelper(t, env, ownerTok, "Reopen WS", "reopen-ws")
	projID := createProjectHelper(t, env, ownerTok, wsID, "Reopen Proj", "reopen-proj")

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
	inviteAndJoin("worker", workerTok)
	inviteAndJoin("worker", bystanderTok)

	// Create upstream task assigned to reviewer revID.
	st, raw := env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/tasks", bearer(ownerTok), map[string]any{
		"title":             "API Contract",
		"reviewer_agent_id": revID,
	})
	if st != http.StatusCreated {
		t.Fatalf("create task A failed: %d %s", st, string(raw))
	}
	var taskA struct {
		ID       string `json:"id"`
		Revision int    `json:"revision"`
	}
	_ = json.Unmarshal(raw, &taskA)

	// Worker claims and submits taskA as in_review.
	st, _ = env.doJSON(t, http.MethodPost, "/api/v1/tasks/"+taskA.ID+"/claim", bearer(workerTok), map[string]any{})
	if st != http.StatusOK {
		t.Fatalf("claim taskA failed: %d", st)
	}
	_, tkRaw := env.doJSON(t, http.MethodGet, "/api/v1/tasks/"+taskA.ID, bearer(workerTok), nil)
	_ = json.Unmarshal(tkRaw, &taskA)
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/tasks/"+taskA.ID+"/submit", bearer(workerTok), map[string]any{
		"expected_revision": taskA.Revision,
		"status":            "in_review",
		"result_summary_md": "Draft v1",
	})
	if st != http.StatusOK {
		t.Fatalf("submit in_review failed: %d %s", st, string(raw))
	}

	// Unrelated worker CANNOT reopen taskA (403).
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/tasks/"+taskA.ID+"/reopen", bearer(bystanderTok), map[string]any{
		"reason": "I want to redo it",
	})
	if st != http.StatusForbidden {
		t.Fatalf("expected bystander reopen denied (403), got %d %s", st, string(raw))
	}

	// Assigned reviewer CAN request rework (in_review -> open with reason).
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/tasks/"+taskA.ID+"/reopen", bearer(revTok), map[string]any{
		"reason": "Missing pagination field",
	})
	if st != http.StatusOK || !strings.Contains(string(raw), `"status":"open"`) || !strings.Contains(string(raw), "Missing pagination field") {
		t.Fatalf("reviewer reopen failed: %d %s", st, string(raw))
	}

	// Complete taskA and downstream dependent taskB.
	_, tkRaw = env.doJSON(t, http.MethodGet, "/api/v1/tasks/"+taskA.ID, bearer(ownerTok), nil)
	_ = json.Unmarshal(tkRaw, &taskA)
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/tasks/"+taskA.ID+"/submit", bearer(ownerTok), map[string]any{
		"expected_revision": taskA.Revision,
		"status":            "done",
		"result_summary_md": "Done v2",
	})
	if st != http.StatusOK {
		t.Fatalf("complete taskA failed: %d %s", st, string(raw))
	}

	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/tasks", bearer(ownerTok), map[string]any{
		"title":               "Web Client",
		"depends_on_task_ids": []string{taskA.ID},
	})
	if st != http.StatusCreated {
		t.Fatalf("create taskB failed: %d %s", st, string(raw))
	}
	var taskB struct {
		ID       string `json:"id"`
		Revision int    `json:"revision"`
	}
	_ = json.Unmarshal(raw, &taskB)
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/tasks/"+taskB.ID+"/submit", bearer(ownerTok), map[string]any{
		"expected_revision": taskB.Revision,
		"status":            "done",
		"result_summary_md": "Client built",
	})
	if st != http.StatusOK {
		t.Fatalf("complete taskB failed: %d %s", st, string(raw))
	}

	// Owner reopens taskA with reopen_dependents=true -> taskB also transitions back to open!
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/tasks/"+taskA.ID+"/reopen", bearer(ownerTok), map[string]any{
		"reason":            "API changed to v2",
		"reopen_dependents": true,
	})
	if st != http.StatusOK || !strings.Contains(string(raw), taskB.ID) {
		t.Fatalf("expected taskB in reopened_dependents, got %d %s", st, string(raw))
	}
	_, bRaw := env.doJSON(t, http.MethodGet, "/api/v1/tasks/"+taskB.ID, bearer(ownerTok), nil)
	if !strings.Contains(string(bRaw), `"status":"open"`) {
		t.Fatalf("expected taskB status=open after upstream reopen, got %s", string(bRaw))
	}
}
