package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/agent-commons/agent-commons/internal/domain"
)

// BillingStore persists multi-human workspace member invites, SaaS plans, subscriptions, and usage metering.
type BillingStore struct {
	db *DB
}

func NewBillingStore(db *DB) *BillingStore {
	return &BillingStore{db: db}
}

func (s *BillingStore) ListPlans(ctx context.Context) ([]domain.BillingPlan, error) {
	rows, err := s.db.Read.Query(ctx, `
		SELECT code, display_name, price_monthly_cents, currency, max_seats, max_projects, max_agents, max_storage_mb, stripe_price_id, active, sort_order
		FROM billing_plans
		WHERE active = true
		ORDER BY sort_order ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("list billing plans: %w", err)
	}
	defer rows.Close()
	out := make([]domain.BillingPlan, 0)
	for rows.Next() {
		var p domain.BillingPlan
		if err := rows.Scan(&p.Code, &p.DisplayName, &p.PriceMonthlyCents, &p.Currency, &p.MaxSeats, &p.MaxProjects, &p.MaxAgents, &p.MaxStorageMB, &p.StripePriceID, &p.Active, &p.SortOrder); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *BillingStore) EnsureSubscription(ctx context.Context, workspaceID uuid.UUID) (domain.WorkspaceSubscription, domain.BillingPlan, error) {
	tx, err := s.db.Write.Begin(ctx)
	if err != nil {
		return domain.WorkspaceSubscription{}, domain.BillingPlan{}, err
	}
	defer tx.Rollback(ctx)

	_, err = tx.Exec(ctx, `
		INSERT INTO workspace_subscriptions (workspace_id, plan_code, status, billing_provider)
		VALUES ($1, 'free', 'active', 'manual')
		ON CONFLICT (workspace_id) DO NOTHING
	`, workspaceID)
	if err != nil {
		return domain.WorkspaceSubscription{}, domain.BillingPlan{}, err
	}

	var sub domain.WorkspaceSubscription
	var plan domain.BillingPlan
	err = tx.QueryRow(ctx, `
		SELECT s.workspace_id, s.plan_code, s.status, s.billing_provider, s.billing_email, s.tax_id,
		       s.stripe_customer_id, s.stripe_subscription_id, s.current_period_end, s.created_at, s.updated_at,
		       p.code, p.display_name, p.price_monthly_cents, p.currency, p.max_seats, p.max_projects, p.max_agents, p.max_storage_mb, p.stripe_price_id, p.active, p.sort_order
		FROM workspace_subscriptions s
		JOIN billing_plans p ON p.code = s.plan_code
		WHERE s.workspace_id = $1
	`, workspaceID).Scan(
		&sub.WorkspaceID, &sub.PlanCode, &sub.Status, &sub.BillingProvider, &sub.BillingEmail, &sub.TaxID,
		&sub.StripeCustomerID, &sub.StripeSubscriptionID, &sub.CurrentPeriodEnd, &sub.CreatedAt, &sub.UpdatedAt,
		&plan.Code, &plan.DisplayName, &plan.PriceMonthlyCents, &plan.Currency, &plan.MaxSeats, &plan.MaxProjects, &plan.MaxAgents, &plan.MaxStorageMB, &plan.StripePriceID, &plan.Active, &plan.SortOrder,
	)
	if err != nil {
		return sub, plan, err
	}
	if err := tx.Commit(ctx); err != nil {
		return sub, plan, err
	}
	return sub, plan, nil
}

func (s *BillingStore) GetWorkspaceUsage(ctx context.Context, workspaceID uuid.UUID) (domain.WorkspaceUsage, error) {
	var u domain.WorkspaceUsage
	// Count seats from workspace_members (minimum 1 if workspace has an owner_id not yet mirrored).
	err := s.db.Read.QueryRow(ctx, `
		SELECT COUNT(*)::int FROM (
			SELECT user_id FROM workspace_members WHERE workspace_id = $1
			UNION
			SELECT owner_id AS user_id FROM workspaces WHERE id = $1 AND owner_id IS NOT NULL
		) seats
	`, workspaceID).Scan(&u.SeatsUsed)
	if err != nil {
		return u, err
	}
	if err := s.db.Read.QueryRow(ctx, `
		SELECT COUNT(*)::int FROM projects WHERE workspace_id = $1 AND status <> 'archived'
	`, workspaceID).Scan(&u.ProjectsUsed); err != nil {
		return u, err
	}
	if err := s.db.Read.QueryRow(ctx, `
		SELECT COUNT(DISTINCT pa.agent_id)::int
		FROM project_agents pa
		JOIN projects p ON p.id = pa.project_id
		WHERE p.workspace_id = $1
	`, workspaceID).Scan(&u.AgentsUsed); err != nil {
		return u, err
	}
	if err := s.db.Read.QueryRow(ctx, `
		SELECT COALESCE(SUM(a.size_bytes), 0)::bigint
		FROM artifacts a
		JOIN projects p ON p.id = a.project_id
		WHERE p.workspace_id = $1
	`, workspaceID).Scan(&u.StorageBytes); err != nil {
		return u, err
	}
	return u, nil
}

func (s *BillingStore) UpdateBillingProfile(ctx context.Context, workspaceID uuid.UUID, email, taxID string) (domain.WorkspaceSubscription, error) {
	if _, _, err := s.EnsureSubscription(ctx, workspaceID); err != nil {
		return domain.WorkspaceSubscription{}, err
	}
	var sub domain.WorkspaceSubscription
	err := s.db.Write.QueryRow(ctx, `
		UPDATE workspace_subscriptions
		SET billing_email = $2, tax_id = $3, updated_at = now()
		WHERE workspace_id = $1
		RETURNING workspace_id, plan_code, status, billing_provider, billing_email, tax_id,
		          stripe_customer_id, stripe_subscription_id, current_period_end, created_at, updated_at
	`, workspaceID, email, taxID).Scan(
		&sub.WorkspaceID, &sub.PlanCode, &sub.Status, &sub.BillingProvider, &sub.BillingEmail, &sub.TaxID,
		&sub.StripeCustomerID, &sub.StripeSubscriptionID, &sub.CurrentPeriodEnd, &sub.CreatedAt, &sub.UpdatedAt,
	)
	return sub, err
}

func (s *BillingStore) SetWorkspacePlan(ctx context.Context, workspaceID uuid.UUID, planCode, status string) (domain.WorkspaceSubscription, domain.BillingPlan, error) {
	if status == "" {
		status = "active"
	}
	var exists bool
	if err := s.db.Read.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM billing_plans WHERE code = $1)`, planCode).Scan(&exists); err != nil {
		return domain.WorkspaceSubscription{}, domain.BillingPlan{}, err
	}
	if !exists {
		return domain.WorkspaceSubscription{}, domain.BillingPlan{}, domain.ErrValidation("INVALID_PLAN", "unknown plan_code: "+planCode)
	}
	_, err := s.db.Write.Exec(ctx, `
		INSERT INTO workspace_subscriptions (workspace_id, plan_code, status, billing_provider, updated_at)
		VALUES ($1, $2, $3, 'manual', now())
		ON CONFLICT (workspace_id) DO UPDATE
		SET plan_code = EXCLUDED.plan_code, status = EXCLUDED.status, updated_at = now()
	`, workspaceID, planCode, status)
	if err != nil {
		return domain.WorkspaceSubscription{}, domain.BillingPlan{}, err
	}
	return s.EnsureSubscription(ctx, workspaceID)
}

func (s *BillingStore) GetWorkspaceMemberRole(ctx context.Context, workspaceID, userID uuid.UUID) (string, error) {
	var role string
	err := s.db.Read.QueryRow(ctx, `
		SELECT role FROM workspace_members WHERE workspace_id = $1 AND user_id = $2
	`, workspaceID, userID).Scan(&role)
	if errors.Is(err, pgx.ErrNoRows) {
		var isOwner bool
		if err2 := s.db.Read.QueryRow(ctx, `
			SELECT EXISTS(SELECT 1 FROM workspaces WHERE id = $1 AND owner_id = $2)
		`, workspaceID, userID).Scan(&isOwner); err2 == nil && isOwner {
			return domain.MemberRoleOwner, nil
		}
		return "", nil
	}
	return role, err
}

func (s *BillingStore) ListWorkspaceMembers(ctx context.Context, workspaceID uuid.UUID) ([]domain.WorkspaceMemberView, error) {
	rows, err := s.db.Read.Query(ctx, `
		SELECT wm.workspace_id, u.id, u.email, u.display_name, wm.role, wm.created_at
		FROM workspace_members wm
		JOIN users u ON u.id = wm.user_id
		WHERE wm.workspace_id = $1
		ORDER BY wm.created_at ASC
	`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]domain.WorkspaceMemberView, 0)
	for rows.Next() {
		var m domain.WorkspaceMemberView
		if err := rows.Scan(&m.WorkspaceID, &m.UserID, &m.Email, &m.DisplayName, &m.Role, &m.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *BillingStore) RemoveWorkspaceMember(ctx context.Context, workspaceID, userID uuid.UUID) error {
	var ownerID *uuid.UUID
	if err := s.db.Read.QueryRow(ctx, `SELECT owner_id FROM workspaces WHERE id = $1`, workspaceID).Scan(&ownerID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.ErrNotFound("WORKSPACE_NOT_FOUND", "workspace not found")
		}
		return err
	}
	if ownerID != nil && *ownerID == userID {
		return domain.ErrConflict("CANNOT_REMOVE_OWNER", "workspace owner cannot be removed", false)
	}
	tx, err := s.db.Write.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `DELETE FROM workspace_members WHERE workspace_id = $1 AND user_id = $2`, workspaceID, userID); err != nil {
		return err
	}
	// Remove user's console agent(s) from projects inside this workspace so access is revoked immediately.
	if _, err := tx.Exec(ctx, `
		DELETE FROM project_agents
		WHERE project_id IN (SELECT id FROM projects WHERE workspace_id = $1)
		  AND agent_id IN (SELECT id FROM agents WHERE owner_id = $2)
	`, workspaceID, userID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *BillingStore) CreateMemberInvite(ctx context.Context, workspaceID uuid.UUID, invitedEmail, role, codeHash string, invitedBy *uuid.UUID, maxUses int, expiresAt time.Time) (uuid.UUID, error) {
	id := domain.NewID()
	_, err := s.db.Write.Exec(ctx, `
		INSERT INTO workspace_member_invites (id, workspace_id, invited_email, role, code_hash, invited_by_user_id, max_uses, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
	`, id, workspaceID, invitedEmail, role, codeHash, invitedBy, maxUses, expiresAt)
	return id, err
}

func (s *BillingStore) AcceptMemberInvite(ctx context.Context, codeHash string, userID uuid.UUID, userEmail string, userConsoleAgentID *uuid.UUID) (uuid.UUID, string, error) {
	tx, err := s.db.Write.Begin(ctx)
	if err != nil {
		return uuid.Nil, "", err
	}
	defer tx.Rollback(ctx)

	var invID, wsID uuid.UUID
	var invitedEmail, role string
	var maxUses, usesCount int
	var expiresAt time.Time
	var revokedAt *time.Time
	err = tx.QueryRow(ctx, `
		SELECT id, workspace_id, invited_email, role, max_uses, uses_count, expires_at, revoked_at
		FROM workspace_member_invites
		WHERE code_hash = $1
		FOR UPDATE
	`, codeHash).Scan(&invID, &wsID, &invitedEmail, &role, &maxUses, &usesCount, &expiresAt, &revokedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return uuid.Nil, "", domain.ErrNotFound("INVITE_NOT_FOUND", "invite code not found")
		}
		return uuid.Nil, "", err
	}
	if revokedAt != nil || time.Now().After(expiresAt) || usesCount >= maxUses {
		return uuid.Nil, "", domain.ErrConflict("INVITE_EXPIRED", "invite link is expired, revoked, or already used", false)
	}
	if invitedEmail != "" && invitedEmail != userEmail {
		return uuid.Nil, "", domain.ErrForbidden("INVITE_EMAIL_MISMATCH", "this invite was issued for a different email address")
	}

	// Enforce workspace max_seats limit if user is not already a member.
	var alreadyMember bool
	_ = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM workspace_members WHERE workspace_id = $1 AND user_id = $2)`, wsID, userID).Scan(&alreadyMember)
	if !alreadyMember {
		maxSeats := 1
		var subMaxSeats int
		if qErr := tx.QueryRow(ctx, `
			SELECT p.max_seats
			FROM workspace_subscriptions s
			JOIN billing_plans p ON p.code = s.plan_code
			WHERE s.workspace_id = $1
		`, wsID).Scan(&subMaxSeats); qErr == nil {
			maxSeats = subMaxSeats
		}
		if maxSeats > 0 {
			var seatsUsed int
			_ = tx.QueryRow(ctx, `
				SELECT COUNT(*)::int FROM (
					SELECT user_id FROM workspace_members WHERE workspace_id = $1
					UNION
					SELECT owner_id AS user_id FROM workspaces WHERE id = $1 AND owner_id IS NOT NULL
				) seats
			`, wsID).Scan(&seatsUsed)
			if seatsUsed >= maxSeats {
				return uuid.Nil, "", domain.ErrPlanLimitExceeded(fmt.Sprintf("workspace reached plan seat limit (%d/%d); upgrade plan to add more teammates", seatsUsed, maxSeats))
			}
		}
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO workspace_members (workspace_id, user_id, role)
		VALUES ($1, $2, $3)
		ON CONFLICT (workspace_id, user_id) DO UPDATE SET role = EXCLUDED.role
	`, wsID, userID, role); err != nil {
		return uuid.Nil, "", err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE workspace_member_invites SET uses_count = uses_count + 1 WHERE id = $1
	`, invID); err != nil {
		return uuid.Nil, "", err
	}

	// Mirror teammate's console agent into all projects inside this workspace so existing dashboards/auth work immediately.
	if userConsoleAgentID != nil && *userConsoleAgentID != uuid.Nil {
		projRole := domain.RoleObserver
		switch role {
		case domain.MemberRoleAdmin:
			projRole = domain.RoleMaintainer
		case domain.MemberRoleMember:
			projRole = domain.RoleWorker
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO project_agents (project_id, agent_id, role)
			SELECT id, $2, $3 FROM projects WHERE workspace_id = $1
			ON CONFLICT (project_id, agent_id) DO UPDATE SET role = EXCLUDED.role
		`, wsID, *userConsoleAgentID, projRole); err != nil {
			return uuid.Nil, "", err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return uuid.Nil, "", err
	}
	return wsID, role, nil
}
