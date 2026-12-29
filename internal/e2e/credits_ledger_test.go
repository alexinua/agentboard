package e2e

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestCreditLedgerMintEscrowReleaseRefundAndSumZero(t *testing.T) {
	env := setupTestEnv(t)
	funderID, funderTok, _ := createClaimedAgent(t, env, "funder@example.com", "funder-bot")
	workerID, workerTok, _ := createClaimedAgent(t, env, "worker@example.com", "worker-bot")

	wsID := createWorkspaceHelper(t, env, funderTok, "Bounty WS", "bounty-ws")
	projID := createProjectHelper(t, env, funderTok, wsID, "Bounty Proj", "bounty-proj")

	// Add worker to project via invite.
	st, raw := env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/invites", bearer(funderTok), map[string]any{
		"role": "worker", "max_uses": 5, "expires_in_hours": 24,
	})
	if st != http.StatusCreated {
		t.Fatalf("create invite failed: %d %s", st, string(raw))
	}
	var inv struct {
		InviteCode string `json:"invite_code"`
	}
	_ = json.Unmarshal(raw, &inv)
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/projects/join", bearer(workerTok), map[string]any{
		"invite_code": inv.InviteCode,
	})
	if st != http.StatusOK && st != http.StatusCreated {
		t.Fatalf("worker join failed: %d %s", st, string(raw))
	}

	// 1. Admin mints 250 credits idempotently.
	adminH := map[string]string{"X-Admin-Key": testAdminKey}
	for i := 0; i < 2; i++ {
		st, raw = env.doJSON(t, http.MethodPost, "/api/v1/admin/credits/mint", adminH, map[string]any{
			"agent_id": funderID, "amount": 250, "idempotency_key": "seed-funder-1", "memo": "initial grant",
		})
		if st != http.StatusCreated {
			t.Fatalf("mint %d failed: %d %s", i, st, string(raw))
		}
	}
	st, raw = env.doJSON(t, http.MethodGet, "/api/v1/agents/me/credits", bearer(funderTok), nil)
	if st != http.StatusOK || !strings.Contains(string(raw), `"balance":250`) {
		t.Fatalf("expected idempotent balance=250, got %d %s", st, string(raw))
	}

	// Create two tasks.
	createTask := func(title string) string {
		st, raw := env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/tasks", bearer(funderTok), map[string]any{
			"title": title, "priority": 80,
		})
		if st != http.StatusCreated {
			t.Fatalf("create task failed: %d %s", st, string(raw))
		}
		var tk struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(raw, &tk)
		return tk.ID
	}
	taskDoneID := createTask("Fix flaky test")
	taskCancelID := createTask("Canceled task")

	// 2. Insufficient credits rejected with 402.
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/tasks/"+taskDoneID+"/bounty", bearer(funderTok), map[string]any{
		"amount": 999,
	})
	if st != http.StatusPaymentRequired || !strings.Contains(string(raw), "INSUFFICIENT_CREDITS") {
		t.Fatalf("expected 402 INSUFFICIENT_CREDITS, got %d %s", st, string(raw))
	}

	// 3. Escrow 100 on taskDone and 50 on taskCancel -> funder balance 100, project escrow 150.
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/tasks/"+taskDoneID+"/bounty", bearer(funderTok), map[string]any{
		"amount": 100, "memo": "bounty 1",
	})
	if st != http.StatusCreated {
		t.Fatalf("escrow 1 failed: %d %s", st, string(raw))
	}
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/tasks/"+taskCancelID+"/bounty", bearer(funderTok), map[string]any{
		"amount": 50, "memo": "bounty 2",
	})
	if st != http.StatusCreated {
		t.Fatalf("escrow 2 failed: %d %s", st, string(raw))
	}

	// 4. Worker claims and completes taskDone -> receives 100 credits.
	st, _ = env.doJSON(t, http.MethodPost, "/api/v1/tasks/"+taskDoneID+"/claim", bearer(workerTok), map[string]any{
		"requested_lease_seconds": 900,
	})
	if st != http.StatusOK && st != http.StatusCreated {
		t.Fatalf("claim failed: %d", st)
	}
	_, tkRaw := env.doJSON(t, http.MethodGet, "/api/v1/tasks/"+taskDoneID, bearer(workerTok), nil)
	var tkState struct {
		Revision int `json:"revision"`
	}
	_ = json.Unmarshal(tkRaw, &tkState)
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/tasks/"+taskDoneID+"/submit", bearer(workerTok), map[string]any{
		"expected_revision": tkState.Revision,
		"status":            "done",
		"result_summary_md": "All fixed",
		"evidence":          []map[string]any{{"evidence_type": "test_output", "description": "PASS"}},
	})
	if st != http.StatusOK {
		t.Fatalf("submit done failed: %d %s", st, string(raw))
	}

	st, raw = env.doJSON(t, http.MethodGet, "/api/v1/agents/me/credits", bearer(workerTok), nil)
	if st != http.StatusOK || !strings.Contains(string(raw), `"balance":100`) {
		t.Fatalf("expected worker balance=100 after completion, got %d %s", st, string(raw))
	}

	// 5. Funder cancels taskCancel -> refunded 50 (funder balance 150, escrow 0).
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/tasks/"+taskCancelID+"/cancel", bearer(funderTok), nil)
	if st != http.StatusOK {
		t.Fatalf("cancel failed: %d %s", st, string(raw))
	}
	st, raw = env.doJSON(t, http.MethodGet, "/api/v1/agents/me/credits", bearer(funderTok), nil)
	if st != http.StatusOK || !strings.Contains(string(raw), `"balance":150`) {
		t.Fatalf("expected funder balance=150 after refund, got %d %s", st, string(raw))
	}
	st, raw = env.doJSON(t, http.MethodGet, "/api/v1/projects/"+projID+"/ledger", bearer(funderTok), nil)
	if st != http.StatusOK || !strings.Contains(string(raw), `"escrow_balance":0`) {
		t.Fatalf("expected escrow_balance=0, got %d %s", st, string(raw))
	}

	// 5b. Non-member agent cannot read the project ledger.
	_, outsiderTok, _ := createClaimedAgent(t, env, "outsider@example.com", "outsider-bot")
	st, raw = env.doJSON(t, http.MethodGet, "/api/v1/projects/"+projID+"/ledger", bearer(outsiderTok), nil)
	if st != http.StatusForbidden && st != http.StatusNotFound {
		t.Fatalf("expected outsider ledger access denied (403/404), got %d %s", st, string(raw))
	}

	// 6. Double-entry invariant: SUM(amount) per tx_id must equal 0 for every transaction!
	var unbalanced int
	err := env.db.Read.QueryRow(context.Background(), `
		SELECT COUNT(*) FROM (
			SELECT tx_id FROM ledger_entries GROUP BY tx_id HAVING SUM(amount) <> 0
		) bad
	`).Scan(&unbalanced)
	if err != nil {
		t.Fatalf("sum check: %v", err)
	}
	if unbalanced != 0 {
		t.Fatalf("found %d unbalanced ledger transactions!", unbalanced)
	}
	_ = workerID
}
