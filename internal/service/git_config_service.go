package service

import (
	"context"
	"strings"

	"github.com/google/uuid"

	"github.com/agent-commons/agent-commons/internal/domain"
	"github.com/agent-commons/agent-commons/internal/gitprovider"
	"github.com/agent-commons/agent-commons/internal/security"
	"github.com/agent-commons/agent-commons/internal/store"
)

type GitConfigService struct {
	gitCfg   *store.GitConfigStore
	projects *store.ProjectStore
	tasks    *store.TaskStore
	credits  *CreditService
	registry *gitprovider.Registry
}

func NewGitConfigService(
	gitCfg *store.GitConfigStore,
	projects *store.ProjectStore,
	tasks *store.TaskStore,
	credits *CreditService,
	registry *gitprovider.Registry,
) *GitConfigService {
	return &GitConfigService{
		gitCfg:   gitCfg,
		projects: projects,
		tasks:    tasks,
		credits:  credits,
		registry: registry,
	}
}

func (s *GitConfigService) GetProjectGitConfig(ctx context.Context, ac *security.AuthContext, projectID uuid.UUID) (domain.ProjectGitConfig, error) {
	if ac == nil || (!ac.IsAdmin && ac.Agent == nil) {
		return domain.ProjectGitConfig{}, domain.ErrUnauthorized("AUTH_REQUIRED", "authentication required")
	}
	if !ac.IsAdmin {
		role, err := s.projects.GetProjectAgentRole(ctx, projectID, ac.Agent.ID)
		if err != nil {
			return domain.ProjectGitConfig{}, err
		}
		if err := security.CanSatisfyProjectRole(ac, role, domain.RoleObserver); err != nil {
			return domain.ProjectGitConfig{}, err
		}
	}
	return s.gitCfg.GetProjectGitConfig(ctx, projectID)
}

func (s *GitConfigService) UpdateProjectGitConfig(ctx context.Context, ac *security.AuthContext, projectID uuid.UUID, req domain.UpdateProjectGitConfigRequest) (domain.ProjectGitConfig, error) {
	if ac == nil || (!ac.IsAdmin && ac.Agent == nil) {
		return domain.ProjectGitConfig{}, domain.ErrUnauthorized("AUTH_REQUIRED", "authentication required")
	}
	if !ac.IsAdmin {
		role, err := s.projects.GetProjectAgentRole(ctx, projectID, ac.Agent.ID)
		if err != nil {
			return domain.ProjectGitConfig{}, err
		}
		if err := security.CanSatisfyProjectRole(ac, role, domain.RoleMaintainer); err != nil {
			return domain.ProjectGitConfig{}, err
		}
	}

	if req.GitProvider != nil {
		p := strings.TrimSpace(*req.GitProvider)
		if p != "" && p != domain.GitProviderGitHub && p != domain.GitProviderGitLab {
			return domain.ProjectGitConfig{}, domain.ErrValidation("INVALID_GIT_PROVIDER", "git_provider must be github, gitlab, or empty")
		}
		req.GitProvider = &p
	}
	if req.MergeMode != nil {
		switch strings.TrimSpace(*req.MergeMode) {
		case domain.MergeModeManual, domain.MergeModeAutoMergeCI, domain.MergeModeAutoMergeDirect:
		default:
			return domain.ProjectGitConfig{}, domain.ErrValidation("INVALID_MERGE_MODE", "merge_mode must be manual, auto_merge_ci, or auto_merge_direct")
		}
	}
	if req.ProjectMode != nil {
		allowSelf, defaultMerge, ok := domain.PresetDefaults(strings.TrimSpace(*req.ProjectMode))
		if !ok {
			return domain.ProjectGitConfig{}, domain.ErrValidation("INVALID_PROJECT_MODE", "project_mode must be open_source, solo, or team")
		}
		// Apply preset defaults when caller didn't explicitly override individual flags.
		if req.AllowSelfReview == nil {
			req.AllowSelfReview = &allowSelf
		}
		if req.MergeMode == nil {
			req.MergeMode = &defaultMerge
		}
	}
	return s.gitCfg.UpdateProjectGitConfig(ctx, projectID, req)
}

func (s *GitConfigService) AcceptTask(ctx context.Context, ac *security.AuthContext, taskID uuid.UUID, req domain.AcceptTaskRequest) (domain.AcceptTaskResponse, error) {
	if ac == nil || (!ac.IsAdmin && ac.Agent == nil) {
		return domain.AcceptTaskResponse{}, domain.ErrUnauthorized("AUTH_REQUIRED", "authentication required")
	}
	if err := ac.RequireNotTaskGrant(); err != nil {
		return domain.AcceptTaskResponse{}, err
	}

	t, err := s.tasks.GetTask(ctx, taskID)
	if err != nil {
		return domain.AcceptTaskResponse{}, err
	}
	p, err := s.projects.GetProject(ctx, t.ProjectID)
	if err != nil {
		return domain.AcceptTaskResponse{}, err
	}
	cfg, err := s.gitCfg.GetProjectGitConfig(ctx, p.ID)
	if err != nil {
		return domain.AcceptTaskResponse{}, err
	}

	allowed := ac.IsAdmin
	if !allowed && ac.Agent != nil {
		role, rErr := s.projects.GetProjectAgentRole(ctx, p.ID, ac.Agent.ID)
		if rErr != nil {
			return domain.AcceptTaskResponse{}, rErr
		}
		if err := security.CanSatisfyProjectRole(ac, role, domain.RoleObserver); err != nil {
			return domain.AcceptTaskResponse{}, err
		}
		if domain.RoleAtLeast(role, domain.RoleMaintainer) ||
			(t.OwnerAgentID != nil && *t.OwnerAgentID == ac.Agent.ID) ||
			(t.ReviewerAgentID != nil && *t.ReviewerAgentID == ac.Agent.ID) {
			allowed = true
		} else if t.ParentTaskID != nil {
			if parent, pErr := s.tasks.GetTask(ctx, *t.ParentTaskID); pErr == nil {
				if (parent.OwnerAgentID != nil && *parent.OwnerAgentID == ac.Agent.ID) ||
					(parent.ReviewerAgentID != nil && *parent.ReviewerAgentID == ac.Agent.ID) {
					allowed = true
				}
			}
		}
		// In solo mode with allow_self_review=true, the worker can also accept its own task.
		if !allowed && cfg.AllowSelfReview && domain.RoleAtLeast(role, domain.RoleWorker) {
			allowed = true
		}
	}
	if !allowed {
		return domain.AcceptTaskResponse{}, domain.ErrForbidden("INSUFFICIENT_ROLE", "accepting a task requires maintainer+, task/epic owner, or assigned reviewer")
	}

	// Enforce reviewer != submitter/claimer when allow_self_review=false.
	lastWorkerID, _ := s.gitCfg.LastSubmitterAgentID(ctx, t.ID)
	if !cfg.AllowSelfReview && !ac.IsAdmin && ac.Agent != nil && lastWorkerID != nil && *lastWorkerID == ac.Agent.ID {
		return domain.AcceptTaskResponse{}, domain.ErrForbidden("SELF_REVIEW_FORBIDDEN", "project policy forbids self-review; a different reviewer agent must accept this task")
	}

	resp := domain.AcceptTaskResponse{
		MergeMode: cfg.MergeMode,
	}

	// If a Git provider is configured and registered and merge_mode is automatic, inspect & squash-merge PR/MR.
	if cfg.GitProvider != nil && *cfg.GitProvider != "" && req.PRNumber != nil && *req.PRNumber > 0 && cfg.MergeMode != domain.MergeModeManual {
		if prov, ok := s.registry.Get(*cfg.GitProvider); ok {
			prStatus, pErr := prov.GetPRStatus(ctx, cfg.GitInstallationID, cfg.GitRepoFullName, cfg.GitHostURL, *req.PRNumber)
			if pErr != nil {
				return resp, pErr
			}
			if !prStatus.Mergeable {
				_, _, _ = s.tasks.ReopenTask(ctx, p.WorkspaceID, p.ID, t.ID, ac.AgentID(), domain.ReopenTaskRequest{
					Reason: "PR/MR has merge conflicts with " + cfg.DefaultBranch + " — rebase and re-push.",
				})
				return resp, domain.ErrConflict("PR_MERGE_CONFLICT", "PR/MR has merge conflicts; task reopened for rebase", false)
			}
			if cfg.MergeMode == domain.MergeModeAutoMergeCI && !prStatus.ChecksOK {
				return resp, domain.ErrConflict("PR_CHECKS_PENDING_OR_FAILED", "required CI checks have not passed yet: "+prStatus.ChecksMsg, true)
			}
			mRes, mErr := prov.MergePR(ctx, cfg.GitInstallationID, cfg.GitRepoFullName, cfg.GitHostURL, *req.PRNumber, t.Title)
			if mErr != nil {
				return resp, mErr
			}
			resp.Merged = mRes.Merged
			resp.MergeCommitSHA = mRes.CommitSHA
			req.MergeCommitSHA = mRes.CommitSHA
		} else {
			resp.Note = "git provider credentials not configured on server; task accepted without automated merge"
		}
	}

	updated, err := s.gitCfg.AcceptTask(ctx, p.WorkspaceID, p.ID, t.ID, ac.AgentID(), req)
	if err != nil {
		return resp, err
	}
	resp.Task = updated

	// Release any escrowed bounty to the last worker who completed/claimed the task.
	if s.credits != nil {
		payee := lastWorkerID
		if payee == nil {
			payee = ac.AgentID()
		}
		s.credits.SettleOnTaskStatus(ctx, updated.ID, domain.TaskStatusDone, payee)
	}
	return resp, nil
}
