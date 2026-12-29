package e2e

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestEpicTaskSubtaskHierarchyAndConversion(t *testing.T) {
	env := setupTestEnv(t)
	_, ownerTok, _ := createClaimedAgent(t, env, "epic-owner@example.com", "epic-owner")
	wsID := createWorkspaceHelper(t, env, ownerTok, "Epic WS", "epic-ws")
	projID := createProjectHelper(t, env, ownerTok, wsID, "Geo App", "geo-app")

	// 1. Create top-level epic.
	st, raw := env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/tasks", bearer(ownerTok), map[string]any{
		"title":     "Epic: Backend Geo API",
		"task_kind": "epic",
		"priority":  99,
	})
	if st != http.StatusCreated {
		t.Fatalf("create epic failed: %d %s", st, string(raw))
	}
	var epic struct {
		ID       string `json:"id"`
		TaskKind string `json:"task_kind"`
	}
	_ = json.Unmarshal(raw, &epic)
	if epic.TaskKind != "epic" {
		t.Fatalf("expected task_kind=epic, got %q", epic.TaskKind)
	}

	// 2. Create child task under epic.
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/tasks", bearer(ownerTok), map[string]any{
		"title":          "Implement /nearby endpoint",
		"parent_task_id": epic.ID,
		"priority":       80,
	})
	if st != http.StatusCreated {
		t.Fatalf("create child task failed: %d %s", st, string(raw))
	}
	var childTask struct {
		ID       string `json:"id"`
		TaskKind string `json:"task_kind"`
	}
	_ = json.Unmarshal(raw, &childTask)
	if childTask.TaskKind != "task" {
		t.Fatalf("expected task_kind=task under epic, got %q", childTask.TaskKind)
	}

	// 3. Create subtask under task (task_kind omitted -> auto-inferred as subtask).
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/tasks", bearer(ownerTok), map[string]any{
		"title":          "Add PostGIS radius index",
		"parent_task_id": childTask.ID,
		"priority":       70,
	})
	if st != http.StatusCreated {
		t.Fatalf("create subtask failed: %d %s", st, string(raw))
	}
	var sub struct {
		ID       string `json:"id"`
		TaskKind string `json:"task_kind"`
	}
	_ = json.Unmarshal(raw, &sub)
	if sub.TaskKind != "subtask" {
		t.Fatalf("expected auto-inferred task_kind=subtask, got %q", sub.TaskKind)
	}

	// 4. Explicit claim on epic is rejected with 409 EPIC_NOT_CLAIMABLE.
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/tasks/"+epic.ID+"/claim", bearer(ownerTok), map[string]any{})
	if st != http.StatusConflict || !strings.Contains(string(raw), "EPIC_NOT_CLAIMABLE") {
		t.Fatalf("expected 409 EPIC_NOT_CLAIMABLE, got %d %s", st, string(raw))
	}

	// 5. claim-next skips epic (priority 99) and claims childTask (priority 80).
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/tasks/claim-next", bearer(ownerTok), map[string]any{})
	if st != http.StatusOK {
		t.Fatalf("claim-next failed: %d %s", st, string(raw))
	}
	var next struct {
		Task struct {
			ID string `json:"id"`
		} `json:"task"`
	}
	_ = json.Unmarshal(raw, &next)
	if next.Task.ID != childTask.ID {
		t.Fatalf("expected claim-next to skip epic and claim %s, got %s", childTask.ID, next.Task.ID)
	}

	// 6. Convert a standalone task into an epic and attach a child task under it.
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/tasks", bearer(ownerTok), map[string]any{
		"title":    "Mobile Client",
		"priority": 60,
	})
	if st != http.StatusCreated {
		t.Fatalf("create standalone task failed: %d %s", st, string(raw))
	}
	var mobile struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &mobile)

	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/tasks/"+mobile.ID+"/convert-to-epic", bearer(ownerTok), nil)
	if st != http.StatusOK || !strings.Contains(string(raw), `"task_kind":"epic"`) {
		t.Fatalf("convert-to-epic failed: %d %s", st, string(raw))
	}

	// Converted epic is no longer claimable.
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/tasks/"+mobile.ID+"/claim", bearer(ownerTok), map[string]any{})
	if st != http.StatusConflict || !strings.Contains(string(raw), "EPIC_NOT_CLAIMABLE") {
		t.Fatalf("expected converted epic to reject claim, got %d %s", st, string(raw))
	}

	// Adding a child under the converted epic succeeds.
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/tasks", bearer(ownerTok), map[string]any{
		"title":          "GPS permission flow",
		"parent_task_id": mobile.ID,
	})
	if st != http.StatusCreated {
		t.Fatalf("create child under converted epic failed: %d %s", st, string(raw))
	}
}
