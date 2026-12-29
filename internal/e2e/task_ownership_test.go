package e2e

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestEpicOwnershipAndReviewerPermissions(t *testing.T) {
	env := setupTestEnv(t)
	_, projOwnerTok, _ := createClaimedAgent(t, env, "po@example.com", "proj-owner")
	epicOwnerID, epicOwnerTok, _ := createClaimedAgent(t, env, "eo@example.com", "epic-owner")
	newOwnerID, newOwnerTok, _ := createClaimedAgent(t, env, "eo2@example.com", "new-epic-owner")
	rev1ID, rev1Tok, _ := createClaimedAgent(t, env, "rev1@example.com", "reviewer-1")
	rev2ID, rev2Tok, _ := createClaimedAgent(t, env, "rev2@example.com", "reviewer-2")

	wsID := createWorkspaceHelper(t, env, projOwnerTok, "Own WS", "own-ws")
	projID := createProjectHelper(t, env, projOwnerTok, wsID, "Own Proj", "own-proj")

	inviteAndJoin := func(role string, tok string) {
		st, raw := env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/invites", bearer(projOwnerTok), map[string]any{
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

	// epicOwner and newOwner are workers project-wide; rev1 and rev2 are reviewers project-wide.
	inviteAndJoin("worker", epicOwnerTok)
	inviteAndJoin("worker", newOwnerTok)
	inviteAndJoin("reviewer", rev1Tok)
	inviteAndJoin("reviewer", rev2Tok)

	// 1. Project owner creates an epic assigned to epicOwner and rev1.
	st, raw := env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/tasks", bearer(projOwnerTok), map[string]any{
		"title":             "Epic: Mobile Client",
		"task_kind":         "epic",
		"owner_agent_id":    epicOwnerID,
		"reviewer_agent_id": rev1ID,
	})
	if st != http.StatusCreated {
		t.Fatalf("create epic failed: %d %s", st, string(raw))
	}
	var epic struct {
		ID              string `json:"id"`
		Revision        int    `json:"revision"`
		OwnerAgentID    string `json:"owner_agent_id"`
		ReviewerAgentID string `json:"reviewer_agent_id"`
	}
	_ = json.Unmarshal(raw, &epic)
	if epic.OwnerAgentID != epicOwnerID || epic.ReviewerAgentID != rev1ID {
		t.Fatalf("unexpected initial assignment: owner=%s rev=%s", epic.OwnerAgentID, epic.ReviewerAgentID)
	}

	// Create child task under epic.
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/tasks", bearer(epicOwnerTok), map[string]any{
		"title":          "GPS Sync",
		"parent_task_id": epic.ID,
	})
	if st != http.StatusCreated {
		t.Fatalf("create child task failed: %d %s", st, string(raw))
	}
	var child struct {
		ID       string `json:"id"`
		Revision int    `json:"revision"`
	}
	_ = json.Unmarshal(raw, &child)

	// 2. Reviewer CANNOT modify task/subtask or reassign the epic (403).
	st, raw = env.doJSON(t, http.MethodPatch, "/api/v1/tasks/"+child.ID, bearer(rev1Tok), map[string]any{
		"expected_revision": child.Revision,
		"title":             "Tampered title",
	})
	if st != http.StatusForbidden {
		t.Fatalf("expected reviewer PATCH denied (403), got %d %s", st, string(raw))
	}
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/tasks/"+epic.ID+"/assign", bearer(rev1Tok), map[string]any{
		"set_reviewer":      true,
		"reviewer_agent_id": rev2ID,
	})
	if st != http.StatusForbidden {
		t.Fatalf("expected reviewer reassign denied (403), got %d %s", st, string(raw))
	}

	// 3. Epic owner (worker role project-wide) CAN reassign reviewer on the epic and on its child task.
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/tasks/"+epic.ID+"/assign", bearer(epicOwnerTok), map[string]any{
		"set_reviewer":      true,
		"reviewer_agent_id": rev2ID,
	})
	if st != http.StatusOK {
		t.Fatalf("epic owner reassign reviewer failed: %d %s", st, string(raw))
	}
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/tasks/"+child.ID+"/assign", bearer(epicOwnerTok), map[string]any{
		"set_reviewer":      true,
		"reviewer_agent_id": rev2ID,
	})
	if st != http.StatusOK {
		t.Fatalf("epic owner reassign child reviewer failed: %d %s", st, string(raw))
	}

	// 4. Project owner reassigns epic to newOwner and verifies old epicOwner can no longer reassign it.
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/tasks/"+epic.ID+"/assign", bearer(projOwnerTok), map[string]any{
		"set_owner":      true,
		"owner_agent_id": newOwnerID,
	})
	if st != http.StatusOK {
		t.Fatalf("project owner reassign epic owner failed: %d %s", st, string(raw))
	}
	var updated struct {
		OwnerAgentID    string `json:"owner_agent_id"`
		ReviewerAgentID string `json:"reviewer_agent_id"`
	}
	_ = json.Unmarshal(raw, &updated)
	if updated.OwnerAgentID != newOwnerID || updated.ReviewerAgentID != rev2ID {
		t.Fatalf("unexpected updated assignment: owner=%s rev=%s", updated.OwnerAgentID, updated.ReviewerAgentID)
	}

	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/tasks/"+epic.ID+"/assign", bearer(epicOwnerTok), map[string]any{
		"set_reviewer":      true,
		"reviewer_agent_id": rev1ID,
	})
	if st != http.StatusForbidden {
		t.Fatalf("expected old epic owner denied after handoff (403), got %d %s", st, string(raw))
	}
}
