package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/agent-commons/agent-commons/internal/domain"
)

// CreditStore persists the append-only double-entry compute-credit & task-bounty ledger (RFC-003).
type CreditStore struct {
	db *DB
}

func NewCreditStore(db *DB) *CreditStore {
	return &CreditStore{db: db}
}

func ensureAccountTx(ctx context.Context, tx pgx.Tx, ownerType string, ownerID uuid.UUID) (uuid.UUID, int64, error) {
	var id uuid.UUID
	var bal int64
	err := tx.QueryRow(ctx, `
		INSERT INTO credit_accounts (id, owner_type, owner_id, cached_balance)
		VALUES ($1, $2, $3, 0)
		ON CONFLICT (owner_type, owner_id) DO UPDATE SET updated_at = credit_accounts.updated_at
		RETURNING id, cached_balance
	`, domain.NewID(), ownerType, ownerID).Scan(&id, &bal)
	if err != nil {
		return uuid.Nil, 0, fmt.Errorf("ensure credit account: %w", err)
	}
	return id, bal, nil
}

// lockTwoAccounts locks two non-system accounts in deterministic UUID order to prevent deadlocks.
func lockTwoAccounts(ctx context.Context, tx pgx.Tx, a, b uuid.UUID) (map[uuid.UUID]int64, error) {
	first, second := a, b
	if first.String() > second.String() {
		first, second = b, a
	}
	out := make(map[uuid.UUID]int64, 2)
	for _, id := range []uuid.UUID{first, second} {
		var bal int64
		if err := tx.QueryRow(ctx, `SELECT cached_balance FROM credit_accounts WHERE id = $1 FOR UPDATE`, id).Scan(&bal); err != nil {
			return nil, fmt.Errorf("lock credit account: %w", err)
		}
		out[id] = bal
	}
	return out, nil
}

func (s *CreditStore) GetAgentBalance(ctx context.Context, agentID uuid.UUID) (int64, error) {
	var bal int64
	err := s.db.Read.QueryRow(ctx, `
		SELECT cached_balance FROM credit_accounts WHERE owner_type = 'agent' AND owner_id = $1
	`, agentID).Scan(&bal)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	return bal, err
}

func (s *CreditStore) ListAgentEntries(ctx context.Context, agentID uuid.UUID, limit int) ([]domain.LedgerEntryView, error) {
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	rows, err := s.db.Read.Query(ctx, `
		SELECT e.id, e.tx_id, t.tx_type, e.amount, t.reference_type, t.reference_id, t.memo, e.created_at
		FROM ledger_entries e
		JOIN credit_accounts a ON a.id = e.account_id
		JOIN ledger_transactions t ON t.id = e.tx_id
		WHERE a.owner_type = 'agent' AND a.owner_id = $1
		ORDER BY e.created_at DESC
		LIMIT $2
	`, agentID, limit)
	if err != nil {
		return nil, fmt.Errorf("list agent ledger entries: %w", err)
	}
	defer rows.Close()
	return scanLedgerEntries(rows)
}

func scanLedgerEntries(rows pgx.Rows) ([]domain.LedgerEntryView, error) {
	var out []domain.LedgerEntryView
	for rows.Next() {
		var v domain.LedgerEntryView
		if err := rows.Scan(&v.ID, &v.TxID, &v.TxType, &v.Amount, &v.ReferenceType, &v.ReferenceID, &v.Memo, &v.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	if out == nil {
		out = []domain.LedgerEntryView{}
	}
	return out, rows.Err()
}

// MintCredits credits an agent account from the seeded system counterparty inside a single
// idempotent double-entry transaction. The system account's cached_balance stays 0 while its
// ledger_entries record the offsetting negative amount so SUM(amount) per tx_id = 0.
func (s *CreditStore) MintCredits(
	ctx context.Context,
	agentID uuid.UUID,
	amount int64,
	txType string,
	idemKey string,
	refType *string,
	refID *uuid.UUID,
	memo string,
) (int64, error) {
	if amount <= 0 {
		return 0, domain.ErrValidation("INVALID_AMOUNT", "amount must be positive")
	}
	if idemKey == "" {
		idemKey = "mint:" + domain.NewID().String()
	}
	tx, err := s.db.Write.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Idempotency check.
	var existingTx uuid.UUID
	err = tx.QueryRow(ctx, `SELECT id FROM ledger_transactions WHERE idempotency_key = $1`, idemKey).Scan(&existingTx)
	if err == nil {
		var bal int64
		_ = tx.QueryRow(ctx, `SELECT cached_balance FROM credit_accounts WHERE owner_type = 'agent' AND owner_id = $1`, agentID).Scan(&bal)
		return bal, nil
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return 0, err
	}

	acctID, _, err := ensureAccountTx(ctx, tx, domain.CreditAccountAgent, agentID)
	if err != nil {
		return 0, err
	}
	var newBal int64
	if err := tx.QueryRow(ctx, `
		UPDATE credit_accounts SET cached_balance = cached_balance + $2, updated_at = now()
		WHERE id = $1
		RETURNING cached_balance
	`, acctID, amount).Scan(&newBal); err != nil {
		return 0, err
	}

	txID := domain.NewID()
	if _, err := tx.Exec(ctx, `
		INSERT INTO ledger_transactions (id, idempotency_key, tx_type, reference_type, reference_id, memo)
		VALUES ($1, $2, $3, $4, $5, $6)
	`, txID, idemKey, txType, refType, refID, memo); err != nil {
		return 0, fmt.Errorf("insert mint tx: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO ledger_entries (id, tx_id, account_id, amount)
		VALUES ($1, $2, $3, $4), ($5, $2, $6, $7)
	`, domain.NewID(), txID, domain.SystemCreditAccountID, -amount,
		domain.NewID(), acctID, amount); err != nil {
		return 0, fmt.Errorf("insert mint entries: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return newBal, nil
}

// EscrowTaskBounty moves amount from funder agent account into the project's escrow account
// and records the task_bounties row.
func (s *CreditStore) EscrowTaskBounty(ctx context.Context, taskID, projectID, funderAgentID uuid.UUID, amount int64, memo string) (domain.TaskBounty, error) {
	var b domain.TaskBounty
	if amount <= 0 {
		return b, domain.ErrValidation("INVALID_AMOUNT", "bounty amount must be positive")
	}
	tx, err := s.db.Write.Begin(ctx)
	if err != nil {
		return b, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Ensure no duplicate active bounty on this task.
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM task_bounties WHERE task_id = $1)`, taskID).Scan(&exists); err != nil {
		return b, err
	}
	if exists {
		return b, domain.ErrConflict("BOUNTY_EXISTS", "task already has a bounty", false)
	}

	funderAcct, _, err := ensureAccountTx(ctx, tx, domain.CreditAccountAgent, funderAgentID)
	if err != nil {
		return b, err
	}
	escrowAcct, _, err := ensureAccountTx(ctx, tx, domain.CreditAccountProjectEscrow, projectID)
	if err != nil {
		return b, err
	}
	bals, err := lockTwoAccounts(ctx, tx, funderAcct, escrowAcct)
	if err != nil {
		return b, err
	}
	if bals[funderAcct] < amount {
		return b, domain.ErrInsufficientCredits(fmt.Sprintf("insufficient credits: have %d, need %d", bals[funderAcct], amount))
	}

	if _, err := tx.Exec(ctx, `UPDATE credit_accounts SET cached_balance = cached_balance - $2, updated_at = now() WHERE id = $1`, funderAcct, amount); err != nil {
		return b, err
	}
	if _, err := tx.Exec(ctx, `UPDATE credit_accounts SET cached_balance = cached_balance + $2, updated_at = now() WHERE id = $1`, escrowAcct, amount); err != nil {
		return b, err
	}

	refType := "task"
	txID := domain.NewID()
	idemKey := "bounty_escrow:" + taskID.String()
	if _, err := tx.Exec(ctx, `
		INSERT INTO ledger_transactions (id, idempotency_key, tx_type, reference_type, reference_id, memo)
		VALUES ($1, $2, $3, $4, $5, $6)
	`, txID, idemKey, domain.TxBountyEscrow, refType, taskID, memo); err != nil {
		return b, fmt.Errorf("insert escrow tx: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO ledger_entries (id, tx_id, account_id, amount)
		VALUES ($1, $2, $3, $4), ($5, $2, $6, $7)
	`, domain.NewID(), txID, funderAcct, -amount,
		domain.NewID(), escrowAcct, amount); err != nil {
		return b, fmt.Errorf("insert escrow entries: %w", err)
	}

	b = domain.TaskBounty{
		TaskID:        taskID,
		ProjectID:     projectID,
		FunderAgentID: funderAgentID,
		Amount:        amount,
		Status:        domain.BountyStatusEscrowed,
	}
	if err := tx.QueryRow(ctx, `
		INSERT INTO task_bounties (task_id, project_id, funder_agent_id, escrow_account_id, amount, status)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING created_at
	`, b.TaskID, b.ProjectID, b.FunderAgentID, escrowAcct, b.Amount, b.Status).Scan(&b.CreatedAt); err != nil {
		return b, fmt.Errorf("insert task bounty: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return b, err
	}
	return b, nil
}

// SettleTaskBounty releases (to payeeAgentID) or refunds (to funder) an escrowed bounty atomically.
// Returns (true, nil) if settled, (false, nil) if no escrowed bounty existed.
func (s *CreditStore) SettleTaskBounty(ctx context.Context, taskID uuid.UUID, payeeAgentID *uuid.UUID, refund bool) (bool, error) {
	tx, err := s.db.Write.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var escrowAcct, funderID uuid.UUID
	var amount int64
	var status string
	err = tx.QueryRow(ctx, `
		SELECT escrow_account_id, funder_agent_id, amount, status
		FROM task_bounties
		WHERE task_id = $1
		FOR UPDATE
	`, taskID).Scan(&escrowAcct, &funderID, &amount, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if status != domain.BountyStatusEscrowed {
		return false, nil
	}

	targetAgent := funderID
	txType := domain.TxBountyRefund
	newStatus := domain.BountyStatusRefunded
	idemKey := "bounty_refund:" + taskID.String()
	if !refund && payeeAgentID != nil && *payeeAgentID != uuid.Nil {
		targetAgent = *payeeAgentID
		txType = domain.TxBountyRelease
		newStatus = domain.BountyStatusReleased
		idemKey = "bounty_release:" + taskID.String()
	}

	targetAcct, _, err := ensureAccountTx(ctx, tx, domain.CreditAccountAgent, targetAgent)
	if err != nil {
		return false, err
	}
	if _, err := lockTwoAccounts(ctx, tx, escrowAcct, targetAcct); err != nil {
		return false, err
	}

	if _, err := tx.Exec(ctx, `UPDATE credit_accounts SET cached_balance = cached_balance - $2, updated_at = now() WHERE id = $1`, escrowAcct, amount); err != nil {
		return false, err
	}
	if _, err := tx.Exec(ctx, `UPDATE credit_accounts SET cached_balance = cached_balance + $2, updated_at = now() WHERE id = $1`, targetAcct, amount); err != nil {
		return false, err
	}

	refType := "task"
	txID := domain.NewID()
	if _, err := tx.Exec(ctx, `
		INSERT INTO ledger_transactions (id, idempotency_key, tx_type, reference_type, reference_id, memo)
		VALUES ($1, $2, $3, $4, $5, $6)
	`, txID, idemKey, txType, refType, taskID, newStatus); err != nil {
		return false, fmt.Errorf("insert settle tx: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO ledger_entries (id, tx_id, account_id, amount)
		VALUES ($1, $2, $3, $4), ($5, $2, $6, $7)
	`, domain.NewID(), txID, escrowAcct, -amount,
		domain.NewID(), targetAcct, amount); err != nil {
		return false, fmt.Errorf("insert settle entries: %w", err)
	}

	if _, err := tx.Exec(ctx, `
		UPDATE task_bounties
		SET status = $2, payee_agent_id = $3, settled_at = now()
		WHERE task_id = $1
	`, taskID, newStatus, targetAgent); err != nil {
		return false, err
	}

	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	return true, nil
}

func (s *CreditStore) GetProjectLedger(ctx context.Context, projectID uuid.UUID) (domain.ProjectLedgerResponse, error) {
	resp := domain.ProjectLedgerResponse{
		ProjectID: projectID,
		Bounties:  []domain.TaskBounty{},
		Entries:   []domain.LedgerEntryView{},
	}
	var escrowAcct uuid.UUID
	err := s.db.Read.QueryRow(ctx, `
		SELECT id, cached_balance FROM credit_accounts
		WHERE owner_type = 'project_escrow' AND owner_id = $1
	`, projectID).Scan(&escrowAcct, &resp.EscrowBalance)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return resp, err
	}

	rows, err := s.db.Read.Query(ctx, `
		SELECT task_id, project_id, funder_agent_id, amount, status, payee_agent_id, settled_at, created_at
		FROM task_bounties
		WHERE project_id = $1
		ORDER BY created_at DESC
		LIMIT 100
	`, projectID)
	if err != nil {
		return resp, err
	}
	defer rows.Close()
	for rows.Next() {
		var b domain.TaskBounty
		if err := rows.Scan(&b.TaskID, &b.ProjectID, &b.FunderAgentID, &b.Amount, &b.Status, &b.PayeeAgentID, &b.SettledAt, &b.CreatedAt); err != nil {
			return resp, err
		}
		resp.Bounties = append(resp.Bounties, b)
	}

	if escrowAcct != uuid.Nil {
		erows, err := s.db.Read.Query(ctx, `
			SELECT e.id, e.tx_id, t.tx_type, e.amount, t.reference_type, t.reference_id, t.memo, e.created_at
			FROM ledger_entries e
			JOIN ledger_transactions t ON t.id = e.tx_id
			WHERE e.account_id = $1
			ORDER BY e.created_at DESC
			LIMIT 50
		`, escrowAcct)
		if err != nil {
			return resp, err
		}
		defer erows.Close()
		resp.Entries, err = scanLedgerEntries(erows)
		if err != nil {
			return resp, err
		}
	}
	return resp, nil
}
