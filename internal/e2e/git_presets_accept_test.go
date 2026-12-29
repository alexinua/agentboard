package e2e

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestGitPresetsAndReviewerAcceptGate(t *testing.T) {
	env := setupTestEnv(t)
	_, ownerTok, _ := createClaimedAgent(t, env, "go@example.com", "git-owner")
	revID, revTok, _ := createClaimedAgent(t, env, "gr@example.com", "git-reviewer")
	_, workerTok, _ := createClaimedAgent(t, env, "gw@example.com", "git-worker")

	wsID := createWorkspaceHelper(t, env, ownerTok, "Git WS", "git-ws")
	projID := createProjectHelper(t, env, ownerTok, wsID, "Git Proj", "git-proj")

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

	// 1. Set project_mode = open_source -> allow_self_review=false, merge_mode=auto_merge_ci.
	st, raw := env.doJSON(t, http.MethodPatch, "/api/v1/projects/"+projID+"/git-config", bearer(ownerTok), map[string]any{
		"project_mode":       "open_source",
		"git_provider":       "github",
		"git_repo_full_name": "alexinua/agentboard",
	})
	if st != http.StatusOK || !strings.Contains(string(raw), `"allow_self_review":false`) || !strings.Contains(string(raw), `"project_mode":"open_source"`) {
		t.Fatalf("set open_source preset failed: %d %s", st, string(raw))
	}

	// Create task 1 assigned to pure reviewer revID.
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/tasks", bearer(ownerTok), map[string]any{
		"title":             "Add auth PR",
		"reviewer_agent_id": revID,
	})
	if st != http.StatusCreated {
		t.Fatalf("create task 1 failed: %d %s", st, string(raw))
	}
	var t1 struct {
		ID       string `json:"id"`
		Revision int    `json:"revision"`
	}
	_ = json.Unmarshal(raw, &t1)

	// Worker claims and submits task 1 as in_review.
	st, _ = env.doJSON(t, http.MethodPost, "/api/v1/tasks/"+t1.ID+"/claim", bearer(workerTok), map[string]any{})
	if st != http.StatusOK {
		t.Fatalf("claim task 1 failed: %d", st)
	}
	_, tkRaw := env.doJSON(t, http.MethodGet, "/api/v1/tasks/"+t1.ID, bearer(workerTok), nil)
	_ = json.Unmarshal(tkRaw, &t1)
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/tasks/"+t1.ID+"/submit", bearer(workerTok), map[string]any{
		"expected_revision": t1.Revision,
		"status":            "in_review",
		"result_summary_md": "PR #1 opened",
	})
	if st != http.StatusOK {
		t.Fatalf("submit in_review failed: %d %s", st, string(raw))
	}

	// 2. Worker tries to self-accept in open_source mode -> 403.
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/tasks/"+t1.ID+"/accept", bearer(workerTok), map[string]any{
		"summary_md": "LGTM self",
	})
	if st != http.StatusForbidden {
		t.Fatalf("expected worker self-accept denied (403), got %d %s", st, string(raw))
	}

	// 3. Assigned pure reviewer CAN accept task 1 -> status=done!
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/tasks/"+t1.ID+"/accept", bearer(revTok), map[string]any{
		"summary_md": "Verified PR #1",
		"pr_url":     "https://github.com/alexinua/agentboard/pull/1",
	})
	if st != http.StatusOK || !strings.Contains(string(raw), `"status":"done"`) {
		t.Fatalf("expected reviewer accept to succeed, got %d %s", st, string(raw))
	}

	// 4. Switch to solo preset -> allow_self_review=true.
	st, raw = env.doJSON(t, http.MethodPatch, "/api/v1/projects/"+projID+"/git-config", bearer(ownerTok), map[string]any{
		"project_mode": "solo",
	})
	if st != http.StatusOK || !strings.Contains(string(raw), `"allow_self_review":true`) {
		t.Fatalf("set solo preset failed: %d %s", st, string(raw))
	}

	// Create task 2, worker claims, submits in_review, and self-accepts cleanly!
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/tasks", bearer(ownerTok), map[string]any{
		"title": "Solo landing page tweak",
	})
	if st != http.StatusCreated {
		t.Fatalf("create task 2 failed: %d %s", st, string(raw))
	}
	var t2 struct {
		ID       string `json:"id"`
		Revision int    `json:"revision"`
	}
	_ = json.Unmarshal(raw, &t2)
	_, _ = env.doJSON(t, http.MethodPost, "/api/v1/tasks/"+t2.ID+"/claim", bearer(workerTok), map[string]any{})
	_, tkRaw = env.doJSON(t, http.MethodGet, "/api/v1/tasks/"+t2.ID, bearer(workerTok), nil)
	_ = json.Unmarshal(tkRaw, &t2)
	st, _ = env.doJSON(t, http.MethodPost, "/api/v1/tasks/"+t2.ID+"/submit", bearer(workerTok), map[string]any{
		"expected_revision": t2.Revision,
		"status":            "in_review",
		"result_summary_md": "Done solo",
	})
	if st != http.StatusOK {
		t.Fatalf("submit task 2 failed: %d", st)
	}
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/tasks/"+t2.ID+"/accept", bearer(workerTok), map[string]any{
		"summary_md": "Self-reviewed and CI green",
	})
	if st != http.StatusOK || !strings.Contains(string(raw), `"status":"done"`) {
		t.Fatalf("expected solo self-accept to succeed, got %d %s", st, string(raw))
	}
}
