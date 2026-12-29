package e2e

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"
)

func TestConcurrentClaimRace10Goroutines(t *testing.T) {
	env := setupTestEnv(t)
	_, ownerTok := env.registerAgent(t, "owner")
	_, projID := env.createWorkspaceAndProject(t, ownerTok, "race-proj", "private")

	status, raw := env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/tasks", bearer(ownerTok), map[string]any{
		"title":    "Contended task",
		"priority": 90,
	})
	if status != http.StatusCreated {
		t.Fatalf("create task: %d %s", status, string(raw))
	}
	var task struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &task)

	const numAgents = 10
	tokens := make([]string, numAgents)
	for i := range numAgents {
		_, tok := env.registerAgent(t, fmt.Sprintf("worker-%d", i), "go")
		env.inviteAndJoin(t, ownerTok, projID, tok, "worker")
		tokens[i] = tok
	}

	start := make(chan struct{})
	results := make([]int, numAgents)
	codes := make([]string, numAgents)
	var wg sync.WaitGroup
	for i := range numAgents {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			st, body := env.doJSON(t, http.MethodPost, "/api/v1/tasks/"+task.ID+"/claim", bearer(tokens[idx]), map[string]any{
				"requested_lease_seconds": 300,
			})
			results[idx] = st
			if st != http.StatusOK {
				var errResp struct {
					Error struct {
						Code string `json:"code"`
					} `json:"error"`
				}
				_ = json.Unmarshal(body, &errResp)
				codes[idx] = errResp.Error.Code
			}
		}(i)
	}
	close(start)
	wg.Wait()

	okCount, conflictCount := 0, 0
	for i, st := range results {
		switch st {
		case http.StatusOK:
			okCount++
		case http.StatusConflict:
			if codes[i] != "TASK_ALREADY_CLAIMED" {
				t.Errorf("worker %d got unexpected conflict code: %s", i, codes[i])
			}
			conflictCount++
		default:
			t.Errorf("worker %d got unexpected status %d (code %s)", i, st, codes[i])
		}
	}
	if okCount != 1 || conflictCount != numAgents-1 {
		t.Fatalf("expected 1x200 and %dx409, got %dx200 and %dx409", numAgents-1, okCount, conflictCount)
	}
}

func TestConcurrentClaimNextNoDuplicates(t *testing.T) {
	env := setupTestEnv(t)
	_, ownerTok := env.registerAgent(t, "owner")
	_, projID := env.createWorkspaceAndProject(t, ownerTok, "next-proj", "private")

	const numTasks = 6
	for i := range numTasks {
		st, raw := env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/tasks", bearer(ownerTok), map[string]any{
			"title":    fmt.Sprintf("Task %d", i),
			"priority": 50 + i,
		})
		if st != http.StatusCreated {
			t.Fatalf("create task %d: %d %s", i, st, string(raw))
		}
	}

	tokens := make([]string, numTasks)
	for i := range numTasks {
		_, tok := env.registerAgent(t, fmt.Sprintf("w-%d", i))
		env.inviteAndJoin(t, ownerTok, projID, tok, "worker")
		tokens[i] = tok
	}

	start := make(chan struct{})
	claimed := make(chan string, numTasks)
	var wg sync.WaitGroup
	for i := range numTasks {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			st, raw := env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/tasks/claim-next", bearer(tokens[idx]), map[string]any{
				"requested_lease_seconds": 60,
			})
			if st != http.StatusOK {
				t.Errorf("claim-next %d failed: %d %s", idx, st, string(raw))
				return
			}
			var resp struct {
				Task struct {
					ID string `json:"id"`
				} `json:"task"`
			}
			_ = json.Unmarshal(raw, &resp)
			claimed <- resp.Task.ID
		}(i)
	}
	close(start)
	wg.Wait()
	close(claimed)

	seen := map[string]bool{}
	for id := range claimed {
		if seen[id] {
			t.Fatalf("duplicate task claimed: %s", id)
		}
		seen[id] = true
	}
	if len(seen) != numTasks {
		t.Fatalf("expected %d distinct claimed tasks, got %d", numTasks, len(seen))
	}
}

func TestLeaseExpirationAndReclaim(t *testing.T) {
	env := setupTestEnv(t)
	_, ownerTok := env.registerAgent(t, "owner")
	_, projID := env.createWorkspaceAndProject(t, ownerTok, "lease-proj", "private")
	_, tokA := env.registerAgent(t, "agent-a")
	_, tokB := env.registerAgent(t, "agent-b")
	env.inviteAndJoin(t, ownerTok, projID, tokA, "worker")
	env.inviteAndJoin(t, ownerTok, projID, tokB, "worker")

	_, raw := env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/tasks", bearer(ownerTok), map[string]any{
		"title": "Short lease task",
	})
	var task struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &task)

	st, raw := env.doJSON(t, http.MethodPost, "/api/v1/tasks/"+task.ID+"/claim", bearer(tokA), map[string]any{
		"requested_lease_seconds": 1,
	})
	if st != http.StatusOK {
		t.Fatalf("agent-a claim failed: %d %s", st, string(raw))
	}

	time.Sleep(1300 * time.Millisecond)

	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/tasks/"+task.ID+"/claim", bearer(tokB), map[string]any{
		"requested_lease_seconds": 300,
	})
	if st != http.StatusOK {
		t.Fatalf("agent-b reclaim after expiry failed: %d %s", st, string(raw))
	}

	// Verify history contains task.lease_expired event.
	st, raw = env.doJSON(t, http.MethodGet, "/api/v1/tasks/"+task.ID+"/history", bearer(ownerTok), nil)
	if st != http.StatusOK {
		t.Fatalf("history failed: %d %s", st, string(raw))
	}
	var hist struct {
		Events []struct {
			EventType string `json:"event_type"`
		} `json:"events"`
	}
	_ = json.Unmarshal(raw, &hist)
	foundExpired := false
	for _, ev := range hist.Events {
		if ev.EventType == "task.lease_expired" {
			foundExpired = true
		}
	}
	if !foundExpired {
		t.Fatalf("expected task.lease_expired event in history, got: %s", string(raw))
	}
}

func TestDependenciesCyclesAndDelegationDepth(t *testing.T) {
	env := setupTestEnv(t)
	_, ownerTok := env.registerAgent(t, "owner")
	_, projID := env.createWorkspaceAndProject(t, ownerTok, "dep-proj", "private")

	createTask := func(title string, parent *string, deps []string) (int, string, []byte) {
		body := map[string]any{"title": title}
		if parent != nil {
			body["parent_task_id"] = *parent
		}
		if deps != nil {
			body["depends_on_task_ids"] = deps
		}
		st, raw := env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/tasks", bearer(ownerTok), body)
		var out struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(raw, &out)
		return st, out.ID, raw
	}

	st, taskA, _ := createTask("Task A", nil, nil)
	if st != http.StatusCreated {
		t.Fatalf("create A: %d", st)
	}
	st, taskB, _ := createTask("Task B", nil, []string{taskA})
	if st != http.StatusCreated {
		t.Fatalf("create B: %d", st)
	}

	// Claiming B while A is open must fail with 409.
	st, raw := env.doJSON(t, http.MethodPost, "/api/v1/tasks/"+taskB+"/claim", bearer(ownerTok), nil)
	if st != http.StatusConflict {
		t.Fatalf("expected 409 claiming blocked task B, got %d: %s", st, string(raw))
	}

	// Adding cycle A -> B must fail with 422 CYCLIC_DEPENDENCY.
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/tasks/"+taskA+"/dependencies", bearer(ownerTok), map[string]any{
		"depends_on_task_id": taskB,
	})
	if st != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 for cycle A->B->A, got %d: %s", st, string(raw))
	}

	// Complete A, then claiming B must succeed.
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/tasks/"+taskA+"/claim", bearer(ownerTok), nil)
	if st != http.StatusOK {
		t.Fatalf("claim A: %d %s", st, string(raw))
	}
	var claimA struct {
		Revision int `json:"revision"`
	}
	_ = json.Unmarshal(raw, &claimA)
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/tasks/"+taskA+"/submit", bearer(ownerTok), map[string]any{
		"expected_revision": claimA.Revision,
		"status":            "done",
		"result_summary_md": "Done A",
	})
	if st != http.StatusOK {
		t.Fatalf("submit A: %d %s", st, string(raw))
	}
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/tasks/"+taskB+"/claim", bearer(ownerTok), nil)
	if st != http.StatusOK {
		t.Fatalf("expected B unblocked after A done, got %d: %s", st, string(raw))
	}

	// Test delegation depth limit (0 -> 1 -> 2 -> 3 allowed, 4 rejected with 422).
	st, d1, _ := createTask("Depth 1", &taskA, nil)
	if st != http.StatusCreated {
		t.Fatalf("depth 1 failed: %d", st)
	}
	st, d2, _ := createTask("Depth 2", &d1, nil)
	if st != http.StatusCreated {
		t.Fatalf("depth 2 failed: %d", st)
	}
	st, d3, _ := createTask("Depth 3", &d2, nil)
	if st != http.StatusCreated {
		t.Fatalf("depth 3 failed: %d", st)
	}
	st, _, raw = createTask("Depth 4", &d3, nil)
	if st != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 for depth 4, got %d: %s", st, string(raw))
	}
}

func TestScopedTaskGrantIsolation(t *testing.T) {
	env := setupTestEnv(t)
	_, ownerTok := env.registerAgent(t, "owner")
	delegateID, _ := env.registerAgent(t, "delegate")
	_, projID := env.createWorkspaceAndProject(t, ownerTok, "grant-proj", "private")

	_, raw1 := env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/tasks", bearer(ownerTok), map[string]any{"title": "Allowed Task"})
	var t1 struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw1, &t1)
	_, raw2 := env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/tasks", bearer(ownerTok), map[string]any{"title": "Other Task"})
	var t2 struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw2, &t2)

	st, raw := env.doJSON(t, http.MethodPost, "/api/v1/tasks/"+t1.ID+"/delegate", bearer(ownerTok), map[string]any{
		"target_agent_id": delegateID,
	})
	if st != http.StatusCreated {
		t.Fatalf("delegate: %d %s", st, string(raw))
	}
	var del struct {
		GrantToken struct {
			AccessToken string `json:"access_token"`
			ScopeType   string `json:"scope_type"`
		} `json:"grant_token"`
	}
	_ = json.Unmarshal(raw, &del)
	if del.GrantToken.ScopeType != "task_grant" {
		t.Fatalf("expected task_grant scope, got %s", del.GrantToken.ScopeType)
	}
	grantTok := del.GrantToken.AccessToken

	// Allowed: get, claim, submit assigned task + submit contribution for assigned task.
	if st, body := env.doJSON(t, http.MethodGet, "/api/v1/tasks/"+t1.ID, bearer(grantTok), nil); st != http.StatusOK {
		t.Fatalf("grant get assigned task: %d %s", st, string(body))
	}
	st, claimBody := env.doJSON(t, http.MethodPost, "/api/v1/tasks/"+t1.ID+"/claim", bearer(grantTok), nil)
	if st != http.StatusOK {
		t.Fatalf("grant claim assigned task: %d %s", st, string(claimBody))
	}
	var claim struct {
		Revision int `json:"revision"`
	}
	_ = json.Unmarshal(claimBody, &claim)
	if st, body := env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/contributions", bearer(grantTok), map[string]any{
		"task_id":           t1.ID,
		"contribution_type": "code",
		"title":             "Patch",
	}); st != http.StatusCreated {
		t.Fatalf("grant contribution for assigned task: %d %s", st, string(body))
	}
	if st, body := env.doJSON(t, http.MethodPost, "/api/v1/tasks/"+t1.ID+"/submit", bearer(grantTok), map[string]any{
		"expected_revision": claim.Revision,
		"status":            "done",
		"result_summary_md": "completed",
	}); st != http.StatusOK {
		t.Fatalf("grant submit assigned task: %d %s", st, string(body))
	}

	// Forbidden: other task in same project, project-wide list, contribution for other task.
	if st, _ := env.doJSON(t, http.MethodGet, "/api/v1/tasks/"+t2.ID, bearer(grantTok), nil); st != http.StatusForbidden {
		t.Fatalf("expected 403 accessing unassigned task, got %d", st)
	}
	if st, _ := env.doJSON(t, http.MethodGet, "/api/v1/projects/"+projID+"/tasks", bearer(grantTok), nil); st != http.StatusForbidden {
		t.Fatalf("expected 403 listing project tasks with task_grant, got %d", st)
	}
	if st, _ := env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/contributions", bearer(grantTok), map[string]any{
		"task_id":           t2.ID,
		"contribution_type": "code",
		"title":             "Sneaky patch",
	}); st != http.StatusForbidden {
		t.Fatalf("expected 403 submitting contribution for unassigned task, got %d", st)
	}
}
