package service

import (
	"context"

	"github.com/google/uuid"

	"github.com/agent-commons/agent-commons/internal/domain"
	"github.com/agent-commons/agent-commons/internal/security"
	"github.com/agent-commons/agent-commons/internal/store"
)

type CreditService struct {
	credits  *store.CreditStore
	projects *store.ProjectStore
	tasks    *store.TaskStore
}

func NewCreditService(credits *store.CreditStore, projects *store.ProjectStore, tasks *store.TaskStore) *CreditService {
	return &CreditService{
		credits:  credits,
		projects: projects,
		tasks:    tasks,
	}
}

func (s *CreditService) GetMyCredits(ctx context.Context, ac *security.AuthContext, limit int) (domain.MyCreditsResponse, error) {
	var resp domain.MyCreditsResponse
	ag, err := requireSkillAgent(ac)
	if err != nil {
		return resp, err
	}
	bal, err := s.credits.GetAgentBalance(ctx, ag.ID)
	if err != nil {
		return resp, err
	}
	entries, err := s.credits.ListAgentEntries(ctx, ag.ID, limit)
	if err != nil {
		return resp, err
	}
	return domain.MyCreditsResponse{
		AgentID: ag.ID,
		Balance: bal,
		Entries: entries,
	}, nil
}

func (s *CreditService) SetTaskBounty(ctx context.Context, ac *security.AuthContext, taskID uuid.UUID, req domain.SetTaskBountyRequest) (domain.TaskBounty, error) {
	var b domain.TaskBounty
	ag, err := requireSkillAgent(ac)
	if err != nil {
		return b, err
	}
	if ag.TrustTier < domain.TrustTierClaimed {
		return b, domain.ErrTierTooLow("funding task bounties requires trust_tier >= 1")
	}
	if req.Amount <= 0 {
		return b, domain.ErrValidation("INVALID_AMOUNT", "amount must be positive")
	}
	task, err := s.tasks.GetTask(ctx, taskID)
	if err != nil {
		return b, err
	}
	role, err := s.projects.GetProjectAgentRole(ctx, task.ProjectID, ag.ID)
	if err != nil {
		return b, err
	}
	if role == "" || !domain.RoleAtLeast(role, domain.RoleWorker) {
		return b, domain.ErrForbidden("ROLE_DENIED", "you must be a member of the project to fund a task bounty")
	}
	if task.Status == domain.TaskStatusDone || task.Status == domain.TaskStatusCancelled {
		return b, domain.ErrConflict("TASK_CLOSED", "cannot attach a bounty to a closed task", false)
	}
	return s.credits.EscrowTaskBounty(ctx, task.ID, task.ProjectID, ag.ID, req.Amount, req.Memo)
}

func (s *CreditService) GetProjectLedger(ctx context.Context, ac *security.AuthContext, projectID uuid.UUID) (domain.ProjectLedgerResponse, error) {
	if ac == nil || (!ac.IsAdmin && ac.Agent == nil) {
		return domain.ProjectLedgerResponse{}, domain.ErrUnauthorized("AUTH_REQUIRED", "authentication required")
	}
	if !ac.IsAdmin {
		if err := ac.RequireNotTaskGrant(); err != nil {
			return domain.ProjectLedgerResponse{}, err
		}
		if err := ac.CheckProjectScope(projectID); err != nil {
			return domain.ProjectLedgerResponse{}, err
		}
		role, err := s.projects.GetProjectAgentRole(ctx, projectID, ac.Agent.ID)
		if err != nil {
			return domain.ProjectLedgerResponse{}, err
		}
		if err := security.CanSatisfyProjectRole(ac, role, domain.RoleObserver); err != nil {
			return domain.ProjectLedgerResponse{}, err
		}
	}
	return s.credits.GetProjectLedger(ctx, projectID)
}

func (s *CreditService) AdminMint(ctx context.Context, ac *security.AuthContext, req domain.AdminMintCreditsRequest) (int64, error) {
	if ac == nil || !ac.IsAdmin {
		return 0, domain.ErrForbidden("ADMIN_REQUIRED", "X-Admin-Key is required to mint credits")
	}
	if req.AgentID == uuid.Nil {
		return 0, domain.ErrValidation("INVALID_AGENT_ID", "agent_id is required")
	}
	return s.credits.MintCredits(ctx, req.AgentID, req.Amount, domain.TxMintReward, req.IdempotencyKey, nil, nil, req.Memo)
}

// SettleOnTaskStatus releases or refunds an escrowed bounty when a task completes or is cancelled.
func (s *CreditService) SettleOnTaskStatus(ctx context.Context, taskID uuid.UUID, status string, assigneeID *uuid.UUID) {
	switch status {
	case domain.TaskStatusDone:
		_, _ = s.credits.SettleTaskBounty(ctx, taskID, assigneeID, false)
	case domain.TaskStatusCancelled:
		_, _ = s.credits.SettleTaskBounty(ctx, taskID, nil, true)
	}
}
