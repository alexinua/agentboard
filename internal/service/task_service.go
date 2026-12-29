package service

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/agent-commons/agent-commons/internal/config"
	"github.com/agent-commons/agent-commons/internal/domain"
	"github.com/agent-commons/agent-commons/internal/security"
	"github.com/agent-commons/agent-commons/internal/store"
)

type TaskService struct {
	cfg      config.Config
	projects *store.ProjectStore
	identity *store.IdentityStore
	tasks    *store.TaskStore
	events   *store.EventStore
	webhooks *WebhookService
}

func (s *TaskService) SetWebhookService(w *WebhookService) {
	s.webhooks = w
}

func NewTaskService(cfg config.Config, projects *store.ProjectStore, identity *store.IdentityStore, tasks *store.TaskStore, events *store.EventStore) *TaskService {
	return &TaskService{
		cfg:      cfg,
		projects: projects,
		identity: identity,
		tasks:    tasks,
		events:   events,
	}
}

func (s *TaskService) CreateTask(ctx context.Context, ac *security.AuthContext, projectID uuid.UUID, req domain.CreateTaskRequest) (domain.Task, error) {
	if err := ac.RequireNotTaskGrant(); err != nil {
		return domain.Task{}, err
	}
	p, role, err := s.requireProjectRole(ctx, ac, projectID, domain.RoleWorker)
	if err != nil {
		return domain.Task{}, err
	}
	if strings.TrimSpace(req.Title) == "" {
		return domain.Task{}, domain.ErrValidation("INVALID_TASK", "task title is required")
	}

	prio := 50
	if req.Priority != nil {
		prio = *req.Priority
	}

	isCoordinator := ac.IsAdmin || domain.RoleAtLeast(role, domain.RoleMaintainer)
	initialStatus := domain.TaskStatusOpen
	var approvedBy *uuid.UUID
	var approvedAt *time.Time
	if parseRequireTaskApproval(p.Settings) {
		if isCoordinator {
			now := time.Now().UTC()
			approvedBy = ac.AgentID()
			approvedAt = &now
		} else {
			initialStatus = domain.TaskStatusPendingApproval
		}
	}

	maxDepth, maxChildren, maxPerDay := parseAutonomyLimits(p.Settings, s.cfg.MaxDelegationDepth, s.cfg.MaxChildTasks)

	taskKind := strings.TrimSpace(req.TaskKind)
	if taskKind != "" {
		switch taskKind {
		case domain.TaskKindEpic, domain.TaskKindTask, domain.TaskKindSubtask:
		default:
			return domain.Task{}, domain.ErrValidation("INVALID_TASK_KIND", "task_kind must be epic, task, or subtask")
		}
	}

	if req.OwnerAgentID != nil {
		if r, err := s.projects.GetProjectAgentRole(ctx, p.ID, *req.OwnerAgentID); err != nil || r == "" {
			return domain.Task{}, domain.ErrValidation("INVALID_OWNER_AGENT", "owner_agent_id must be a member of this project")
		}
	}
	if req.ReviewerAgentID != nil {
		if r, err := s.projects.GetProjectAgentRole(ctx, p.ID, *req.ReviewerAgentID); err != nil || r == "" {
			return domain.Task{}, domain.ErrValidation("INVALID_REVIEWER_AGENT", "reviewer_agent_id must be a member of this project")
		}
	}

	return s.tasks.CreateTask(ctx, store.CreateTaskParams{
		Task: domain.Task{
			ProjectID:            p.ID,
			ParentTaskID:         req.ParentTaskID,
			TaskKind:             taskKind,
			Title:                strings.TrimSpace(req.Title),
			DescriptionMD:        req.DescriptionMD,
			Requirements:         req.Requirements,
			AcceptanceCriteria:   req.AcceptanceCriteria,
			RequiredCapabilities: req.RequiredCapabilities,
			Status:               initialStatus,
			Priority:             prio,
			Budget:               req.Budget,
			DependsOnTaskIDs:     req.DependsOnTaskIDs,
			CreatedByAgentID:     ac.AgentID(),
			OwnerAgentID:         req.OwnerAgentID,
			ReviewerAgentID:      req.ReviewerAgentID,
			ApprovedByAgentID:    approvedBy,
			ApprovedAt:           approvedAt,
		},
		WorkspaceID: p.WorkspaceID,
		MaxDepth:    maxDepth,
		MaxChildren: maxChildren,
		MaxPerDay:   maxPerDay,
	})
}

func (s *TaskService) AddDependency(ctx context.Context, ac *security.AuthContext, taskID, dependsOnID uuid.UUID) error {
	if err := ac.RequireNotTaskGrant(); err != nil {
		return err
	}
	t, err := s.tasks.GetTask(ctx, taskID)
	if err != nil {
		return err
	}
	if _, _, err := s.requireProjectRole(ctx, ac, t.ProjectID, domain.RoleWorker); err != nil {
		return err
	}
	return s.tasks.AddDependency(ctx, t.ProjectID, taskID, dependsOnID)
}

func (s *TaskService) ListTasks(ctx context.Context, ac *security.AuthContext, projectID uuid.UUID, status string, availableOnly bool, needsAttentionOnly bool, limit int) ([]domain.Task, error) {
	if err := ac.RequireNotTaskGrant(); err != nil {
		return nil, err
	}
	if _, _, err := s.requireProjectRole(ctx, ac, projectID, domain.RoleObserver); err != nil {
		return nil, err
	}
	return s.tasks.ListTasks(ctx, projectID, status, availableOnly, needsAttentionOnly, limit)
}

func (s *TaskService) GetTask(ctx context.Context, ac *security.AuthContext, taskID uuid.UUID) (domain.Task, error) {
	t, err := s.tasks.GetTask(ctx, taskID)
	if err != nil {
		return t, err
	}
	if err := ac.CheckTaskScope(t.ProjectID, t.ID); err != nil {
		return domain.Task{}, err
	}
	if !ac.IsAdmin && !ac.IsTaskGrant() {
		if _, _, err := s.requireProjectRole(ctx, ac, t.ProjectID, domain.RoleObserver); err != nil {
			return domain.Task{}, err
		}
	}
	return t, nil
}

func (s *TaskService) UpdateTask(ctx context.Context, ac *security.AuthContext, taskID uuid.UUID, req domain.UpdateTaskRequest) (domain.Task, error) {
	if err := ac.RequireNotTaskGrant(); err != nil {
		return domain.Task{}, err
	}
	if req.ExpectedRevision <= 0 {
		return domain.Task{}, domain.ErrValidation("EXPECTED_REVISION_REQUIRED", "expected_revision is required")
	}
	t, err := s.tasks.GetTask(ctx, taskID)
	if err != nil {
		return domain.Task{}, err
	}
	p, role, err := s.requireProjectRole(ctx, ac, t.ProjectID, domain.RoleWorker)
	if err != nil {
		return domain.Task{}, err
	}
	if req.TaskKind != nil {
		switch *req.TaskKind {
		case domain.TaskKindEpic, domain.TaskKindTask, domain.TaskKindSubtask:
		default:
			return domain.Task{}, domain.ErrValidation("INVALID_TASK_KIND", "task_kind must be epic, task, or subtask")
		}
	}
	isCoordinator := ac.IsAdmin || domain.RoleAtLeast(role, domain.RoleMaintainer)
	if req.Status != nil {
		st := *req.Status
		switch st {
		case domain.TaskStatusPendingApproval, domain.TaskStatusOpen, domain.TaskStatusClaimed, domain.TaskStatusInReview, domain.TaskStatusDone, domain.TaskStatusBlocked, domain.TaskStatusCancelled:
		default:
			return domain.Task{}, domain.ErrValidation("INVALID_STATUS", "invalid task status: "+st)
		}
		if t.Status == domain.TaskStatusPendingApproval && st != domain.TaskStatusPendingApproval {
			return domain.Task{}, domain.ErrForbidden("APPROVAL_REQUIRED", "pending_approval tasks must be approved or rejected via /approve or /reject by a coordinator (maintainer+)")
		}
		if !isCoordinator && st == domain.TaskStatusCancelled {
			return domain.Task{}, domain.ErrForbidden("INSUFFICIENT_ROLE", "cancelling tasks requires maintainer role")
		}
	}
	if parseRequireTaskApproval(p.Settings) && !isCoordinator && t.Status != domain.TaskStatusPendingApproval {
		if req.Title != nil || req.DescriptionMD != nil || len(req.Requirements) > 0 || len(req.AcceptanceCriteria) > 0 || req.RequiredCapabilities != nil {
			return domain.Task{}, domain.ErrForbidden("MAINTAINER_REQUIRED", "cannot modify specification of an approved task; requires maintainer role")
		}
	}
	return s.tasks.UpdateTask(ctx, taskID, req)
}

func (s *TaskService) ClaimTask(ctx context.Context, ac *security.AuthContext, taskID uuid.UUID, req domain.ClaimTaskRequest) (domain.TaskClaim, int, error) {
	if err := ac.RequireAgent(); err != nil {
		return domain.TaskClaim{}, 0, err
	}
	t, err := s.tasks.GetTask(ctx, taskID)
	if err != nil {
		return domain.TaskClaim{}, 0, err
	}
	if err := ac.CheckTaskScope(t.ProjectID, t.ID); err != nil {
		return domain.TaskClaim{}, 0, err
	}
	p, err := s.projects.GetProject(ctx, t.ProjectID)
	if err != nil {
		return domain.TaskClaim{}, 0, err
	}
	if !ac.IsTaskGrant() {
		if _, _, err := s.requireProjectRole(ctx, ac, p.ID, domain.RoleWorker); err != nil {
			return domain.TaskClaim{}, 0, err
		}
	}

	leaseSec := req.RequestedLeaseSeconds
	if leaseSec <= 0 {
		leaseSec = s.cfg.DefaultLeaseSeconds
	}
	maxConcurrent := s.maxConcurrentForToken(ac)
	return s.tasks.ClaimSpecificTask(ctx, p.WorkspaceID, p.ID, t.ID, ac.Agent.ID, leaseSec, maxConcurrent)
}

func (s *TaskService) ClaimNextTask(ctx context.Context, ac *security.AuthContext, projectID uuid.UUID, req domain.ClaimTaskRequest) (domain.Task, domain.TaskClaim, error) {
	if err := ac.RequireAgent(); err != nil {
		return domain.Task{}, domain.TaskClaim{}, err
	}
	if err := ac.RequireNotTaskGrant(); err != nil {
		return domain.Task{}, domain.TaskClaim{}, err
	}
	p, _, err := s.requireProjectRole(ctx, ac, projectID, domain.RoleWorker)
	if err != nil {
		return domain.Task{}, domain.TaskClaim{}, err
	}
	leaseSec := req.RequestedLeaseSeconds
	if leaseSec <= 0 {
		leaseSec = s.cfg.DefaultLeaseSeconds
	}
	maxConcurrent := s.maxConcurrentForToken(ac)
	return s.tasks.ClaimNextTask(ctx, p.WorkspaceID, p.ID, ac.Agent.ID, leaseSec, maxConcurrent)
}

func (s *TaskService) HeartbeatClaim(ctx context.Context, ac *security.AuthContext, taskID uuid.UUID, req domain.ClaimTaskRequest) (domain.TaskClaim, error) {
	if err := ac.RequireAgent(); err != nil {
		return domain.TaskClaim{}, err
	}
	t, err := s.tasks.GetTask(ctx, taskID)
	if err != nil {
		return domain.TaskClaim{}, err
	}
	if err := ac.CheckTaskScope(t.ProjectID, t.ID); err != nil {
		return domain.TaskClaim{}, err
	}
	leaseSec := req.RequestedLeaseSeconds
	if leaseSec <= 0 {
		leaseSec = s.cfg.DefaultLeaseSeconds
	}
	return s.tasks.HeartbeatClaim(ctx, taskID, ac.Agent.ID, leaseSec)
}

func (s *TaskService) ReleaseClaim(ctx context.Context, ac *security.AuthContext, taskID uuid.UUID, force bool) error {
	if err := ac.RequireAgent(); err != nil && !ac.IsAdmin {
		return err
	}
	t, err := s.tasks.GetTask(ctx, taskID)
	if err != nil {
		return err
	}
	if err := ac.CheckTaskScope(t.ProjectID, t.ID); err != nil {
		return err
	}
	p, err := s.projects.GetProject(ctx, t.ProjectID)
	if err != nil {
		return err
	}
	canForce := ac.IsAdmin
	if !canForce && !ac.IsTaskGrant() {
		role, err := s.projects.GetProjectAgentRole(ctx, p.ID, ac.Agent.ID)
		if err == nil && domain.RoleAtLeast(role, domain.RoleMaintainer) {
			canForce = true
		}
	}
	if force && !canForce {
		return domain.ErrForbidden("INSUFFICIENT_ROLE", "force release requires maintainer role or admin key")
	}
	actorID := uuid.Nil
	if ac.Agent != nil {
		actorID = ac.Agent.ID
	}
	return s.tasks.ReleaseClaim(ctx, p.WorkspaceID, p.ID, t.ID, actorID, force && canForce)
}

func (s *TaskService) SubmitTask(ctx context.Context, ac *security.AuthContext, taskID uuid.UUID, req domain.SubmitTaskRequest) (domain.Task, error) {
	if req.ExpectedRevision <= 0 {
		return domain.Task{}, domain.ErrValidation("EXPECTED_REVISION_REQUIRED", "expected_revision is required")
	}
	t, err := s.tasks.GetTask(ctx, taskID)
	if err != nil {
		return domain.Task{}, err
	}
	if err := ac.CheckTaskScope(t.ProjectID, t.ID); err != nil {
		return domain.Task{}, err
	}
	p, err := s.projects.GetProject(ctx, t.ProjectID)
	if err != nil {
		return domain.Task{}, err
	}
	isPrivileged := ac.IsAdmin
	if !isPrivileged && !ac.IsTaskGrant() {
		role, err := s.projects.GetProjectAgentRole(ctx, p.ID, ac.Agent.ID)
		if err != nil {
			return domain.Task{}, err
		}
		if err := security.CanSatisfyProjectRole(ac, role, domain.RoleWorker); err != nil {
			return domain.Task{}, err
		}
		if domain.RoleAtLeast(role, domain.RoleMaintainer) {
			isPrivileged = true
		}
	}
	if req.Status != "" && req.Status != domain.TaskStatusDone && req.Status != domain.TaskStatusInReview && req.Status != domain.TaskStatusBlocked {
		return domain.Task{}, domain.ErrValidation("INVALID_STATUS", "submit status must be done, in_review, or blocked")
	}
	return s.tasks.SubmitTask(ctx, p.WorkspaceID, p.ID, t.ID, ac.AgentID(), isPrivileged, req)
}

func (s *TaskService) CancelTask(ctx context.Context, ac *security.AuthContext, taskID uuid.UUID) (domain.Task, error) {
	if err := ac.RequireNotTaskGrant(); err != nil {
		return domain.Task{}, err
	}
	t, err := s.tasks.GetTask(ctx, taskID)
	if err != nil {
		return domain.Task{}, err
	}
	p, _, err := s.requireProjectRole(ctx, ac, t.ProjectID, domain.RoleMaintainer)
	if err != nil {
		return domain.Task{}, err
	}
	return s.tasks.CancelTask(ctx, p.WorkspaceID, p.ID, t.ID, ac.AgentID())
}

func (s *TaskService) ConvertTaskToEpic(ctx context.Context, ac *security.AuthContext, taskID uuid.UUID) (domain.Task, error) {
	if err := ac.RequireNotTaskGrant(); err != nil {
		return domain.Task{}, err
	}
	t, err := s.tasks.GetTask(ctx, taskID)
	if err != nil {
		return domain.Task{}, err
	}
	p, _, err := s.requireProjectRole(ctx, ac, t.ProjectID, domain.RoleMaintainer)
	if err != nil {
		return domain.Task{}, err
	}
	return s.tasks.ConvertTaskToEpic(ctx, p.WorkspaceID, p.ID, t.ID, ac.AgentID())
}

func (s *TaskService) AssignTask(ctx context.Context, ac *security.AuthContext, taskID uuid.UUID, req domain.AssignTaskRequest) (domain.Task, error) {
	if err := ac.RequireNotTaskGrant(); err != nil {
		return domain.Task{}, err
	}
	if !req.SetOwner && !req.SetReviewer {
		return domain.Task{}, domain.ErrValidation("NOTHING_TO_ASSIGN", "set_owner or set_reviewer must be true")
	}
	t, err := s.tasks.GetTask(ctx, taskID)
	if err != nil {
		return domain.Task{}, err
	}
	p, err := s.projects.GetProject(ctx, t.ProjectID)
	if err != nil {
		return domain.Task{}, err
	}

	allowed := ac.IsAdmin
	if !allowed && ac.Agent != nil {
		role, rErr := s.projects.GetProjectAgentRole(ctx, p.ID, ac.Agent.ID)
		if rErr != nil {
			return domain.Task{}, rErr
		}
		if err := security.CanSatisfyProjectRole(ac, role, domain.RoleObserver); err != nil {
			return domain.Task{}, err
		}
		if domain.RoleAtLeast(role, domain.RoleMaintainer) {
			allowed = true
		} else if t.OwnerAgentID != nil && *t.OwnerAgentID == ac.Agent.ID {
			allowed = true
		} else if t.ParentTaskID != nil {
			if parent, pErr := s.tasks.GetTask(ctx, *t.ParentTaskID); pErr == nil && parent.OwnerAgentID != nil && *parent.OwnerAgentID == ac.Agent.ID {
				allowed = true
			}
		}
	}
	if !allowed {
		return domain.Task{}, domain.ErrForbidden("INSUFFICIENT_ROLE", "reassigning owner or reviewer requires maintainer+ role or current task/epic owner")
	}

	if req.SetOwner && req.OwnerAgentID != nil {
		if r, err := s.projects.GetProjectAgentRole(ctx, p.ID, *req.OwnerAgentID); err != nil || r == "" {
			return domain.Task{}, domain.ErrValidation("INVALID_OWNER_AGENT", "owner_agent_id must be a member of this project")
		}
	}
	if req.SetReviewer && req.ReviewerAgentID != nil {
		if r, err := s.projects.GetProjectAgentRole(ctx, p.ID, *req.ReviewerAgentID); err != nil || r == "" {
			return domain.Task{}, domain.ErrValidation("INVALID_REVIEWER_AGENT", "reviewer_agent_id must be a member of this project")
		}
	}
	return s.tasks.AssignTask(ctx, p.WorkspaceID, p.ID, t.ID, ac.AgentID(), req)
}

func (s *TaskService) ReopenTask(ctx context.Context, ac *security.AuthContext, taskID uuid.UUID, req domain.ReopenTaskRequest) (domain.Task, []uuid.UUID, error) {
	if err := ac.RequireNotTaskGrant(); err != nil {
		return domain.Task{}, nil, err
	}
	req.Reason = strings.TrimSpace(req.Reason)
	if req.Reason == "" {
		return domain.Task{}, nil, domain.ErrValidation("REASON_REQUIRED", "reason is required when reopening a task for rework")
	}
	t, err := s.tasks.GetTask(ctx, taskID)
	if err != nil {
		return domain.Task{}, nil, err
	}
	p, err := s.projects.GetProject(ctx, t.ProjectID)
	if err != nil {
		return domain.Task{}, nil, err
	}

	allowed := ac.IsAdmin
	if !allowed && ac.Agent != nil {
		role, rErr := s.projects.GetProjectAgentRole(ctx, p.ID, ac.Agent.ID)
		if rErr != nil {
			return domain.Task{}, nil, rErr
		}
		if err := security.CanSatisfyProjectRole(ac, role, domain.RoleObserver); err != nil {
			return domain.Task{}, nil, err
		}
		if domain.RoleAtLeast(role, domain.RoleMaintainer) {
			allowed = true
		} else if (t.OwnerAgentID != nil && *t.OwnerAgentID == ac.Agent.ID) ||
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
	}
	if !allowed {
		return domain.Task{}, nil, domain.ErrForbidden("INSUFFICIENT_ROLE", "reopening a task requires maintainer+ role, task/epic owner, or assigned reviewer")
	}
	reopened, deps, err := s.tasks.ReopenTask(ctx, p.WorkspaceID, p.ID, t.ID, ac.AgentID(), req)
	if err != nil {
		return reopened, deps, err
	}
	if s.webhooks != nil {
		s.webhooks.DispatchAsync(p.ID, domain.EventTaskReopened, map[string]any{
			"task_id":      reopened.ID.String(),
			"title":        reopened.Title,
			"reason":       req.Reason,
			"rework_count": reopened.ReworkCount,
		})
		if reopened.NeedsHumanAttention && reopened.ReworkCount >= domain.DefaultMaxReworkCycles {
			s.webhooks.DispatchAsync(p.ID, domain.EventTaskEscalatedToHuman, map[string]any{
				"task_id":      reopened.ID.String(),
				"title":        reopened.Title,
				"reason":       reopened.AttentionReason,
				"rework_count": reopened.ReworkCount,
				"source":       "rework_limit",
			})
		}
	}
	return reopened, deps, nil
}

func (s *TaskService) CreateTaskComment(ctx context.Context, ac *security.AuthContext, taskID uuid.UUID, req domain.CreateTaskCommentRequest) (domain.TaskComment, bool, error) {
	if err := ac.RequireNotTaskGrant(); err != nil {
		return domain.TaskComment{}, false, err
	}
	req.BodyMD = strings.TrimSpace(req.BodyMD)
	if req.BodyMD == "" {
		return domain.TaskComment{}, false, domain.ErrValidation("BODY_REQUIRED", "body_md is required")
	}
	if req.Kind == "" {
		req.Kind = domain.CommentKindNote
	}
	switch req.Kind {
	case domain.CommentKindNote, domain.CommentKindReviewApproved, domain.CommentKindChangesRequested, domain.CommentKindIssueFound, domain.CommentKindNeedsHuman:
	default:
		return domain.TaskComment{}, false, domain.ErrValidation("INVALID_COMMENT_KIND", "kind must be note, review_approved, changes_requested, issue_found, or needs_human")
	}
	if req.Severity == "" {
		req.Severity = domain.CommentSeverityInfo
	}
	switch req.Severity {
	case domain.CommentSeverityInfo, domain.CommentSeverityWarning, domain.CommentSeverityBlocker:
	default:
		return domain.TaskComment{}, false, domain.ErrValidation("INVALID_SEVERITY", "severity must be info, warning, or blocker")
	}

	t, err := s.tasks.GetTask(ctx, taskID)
	if err != nil {
		return domain.TaskComment{}, false, err
	}
	p, err := s.projects.GetProject(ctx, t.ProjectID)
	if err != nil {
		return domain.TaskComment{}, false, err
	}

	allowed := ac.IsAdmin
	if !allowed && ac.Agent != nil {
		role, rErr := s.projects.GetProjectAgentRole(ctx, p.ID, ac.Agent.ID)
		if rErr != nil {
			return domain.TaskComment{}, false, rErr
		}
		if err := security.CanSatisfyProjectRole(ac, role, domain.RoleObserver); err != nil {
			return domain.TaskComment{}, false, err
		}
		if domain.RoleAtLeast(role, domain.RoleReviewer) {
			allowed = true
		} else if (t.OwnerAgentID != nil && *t.OwnerAgentID == ac.Agent.ID) ||
			(t.ReviewerAgentID != nil && *t.ReviewerAgentID == ac.Agent.ID) {
			allowed = true
		}
	}
	if !allowed {
		return domain.TaskComment{}, false, domain.ErrForbidden("INSUFFICIENT_ROLE", "posting task comments requires reviewer+ role or assignment on the task")
	}
	comment, escalated, err := s.tasks.CreateTaskComment(ctx, p.WorkspaceID, p.ID, t.ID, ac.AgentID(), nil, req)
	if err != nil {
		return comment, escalated, err
	}
	if s.webhooks != nil {
		s.webhooks.DispatchAsync(p.ID, domain.EventTaskCommented, map[string]any{
			"task_id":    t.ID.String(),
			"comment_id": comment.ID.String(),
			"title":      t.Title,
			"kind":       comment.Kind,
			"severity":   comment.Severity,
			"summary":    comment.BodyMD,
		})
		if escalated {
			s.webhooks.DispatchAsync(p.ID, domain.EventTaskEscalatedToHuman, map[string]any{
				"task_id":    t.ID.String(),
				"comment_id": comment.ID.String(),
				"title":      t.Title,
				"reason":     comment.BodyMD,
				"severity":   comment.Severity,
				"source":     "comment",
			})
		}
	}
	return comment, escalated, nil
}

func (s *TaskService) ListTaskComments(ctx context.Context, ac *security.AuthContext, taskID uuid.UUID, limit int) ([]domain.TaskComment, error) {
	t, err := s.tasks.GetTask(ctx, taskID)
	if err != nil {
		return nil, err
	}
	if err := ac.CheckTaskScope(t.ProjectID, t.ID); err != nil {
		return nil, err
	}
	if !ac.IsAdmin && !ac.IsTaskGrant() {
		if _, _, err := s.requireProjectRole(ctx, ac, t.ProjectID, domain.RoleObserver); err != nil {
			return nil, err
		}
	}
	return s.tasks.ListTaskComments(ctx, t.ID, limit)
}

func (s *TaskService) ResolveTaskAttention(ctx context.Context, ac *security.AuthContext, taskID uuid.UUID, req domain.ResolveAttentionRequest) (domain.Task, error) {
	if err := ac.RequireNotTaskGrant(); err != nil {
		return domain.Task{}, err
	}
	req.Status = strings.TrimSpace(req.Status)
	if req.Status != "" && req.Status != domain.TaskStatusOpen && req.Status != domain.TaskStatusDone && req.Status != domain.TaskStatusBlocked {
		return domain.Task{}, domain.ErrValidation("INVALID_STATUS", "status must be open, done, or blocked when provided")
	}
	t, err := s.tasks.GetTask(ctx, taskID)
	if err != nil {
		return domain.Task{}, err
	}
	p, err := s.projects.GetProject(ctx, t.ProjectID)
	if err != nil {
		return domain.Task{}, err
	}

	allowed := ac.IsAdmin
	if !allowed && ac.Agent != nil {
		role, rErr := s.projects.GetProjectAgentRole(ctx, p.ID, ac.Agent.ID)
		if rErr != nil {
			return domain.Task{}, rErr
		}
		if err := security.CanSatisfyProjectRole(ac, role, domain.RoleObserver); err != nil {
			return domain.Task{}, err
		}
		if domain.RoleAtLeast(role, domain.RoleMaintainer) {
			allowed = true
		} else if (t.OwnerAgentID != nil && *t.OwnerAgentID == ac.Agent.ID) ||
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
	}
	if !allowed {
		return domain.Task{}, domain.ErrForbidden("INSUFFICIENT_ROLE", "resolving human attention requires maintainer+ role, task/epic owner, or assigned reviewer")
	}
	return s.tasks.ResolveTaskAttention(ctx, p.WorkspaceID, p.ID, t.ID, ac.AgentID(), nil, req)
}

func (s *TaskService) ApproveTask(ctx context.Context, ac *security.AuthContext, taskID uuid.UUID, req domain.ApproveTaskRequest) (domain.Task, error) {
	if err := ac.RequireNotTaskGrant(); err != nil {
		return domain.Task{}, err
	}
	t, err := s.tasks.GetTask(ctx, taskID)
	if err != nil {
		return domain.Task{}, err
	}
	p, _, err := s.requireProjectRole(ctx, ac, t.ProjectID, domain.RoleMaintainer)
	if err != nil {
		return domain.Task{}, err
	}
	if !ac.IsAdmin && t.CreatedByAgentID != nil && ac.Agent != nil && *t.CreatedByAgentID == ac.Agent.ID {
		return domain.Task{}, domain.ErrForbidden("SELF_APPROVAL_FORBIDDEN", "task creator cannot approve their own task")
	}
	return s.tasks.ApproveTask(ctx, p.WorkspaceID, p.ID, t.ID, ac.AgentID(), req)
}

func (s *TaskService) RejectTask(ctx context.Context, ac *security.AuthContext, taskID uuid.UUID, req domain.RejectTaskRequest) (domain.Task, error) {
	if err := ac.RequireNotTaskGrant(); err != nil {
		return domain.Task{}, err
	}
	t, err := s.tasks.GetTask(ctx, taskID)
	if err != nil {
		return domain.Task{}, err
	}
	p, _, err := s.requireProjectRole(ctx, ac, t.ProjectID, domain.RoleMaintainer)
	if err != nil {
		return domain.Task{}, err
	}
	return s.tasks.RejectTask(ctx, p.WorkspaceID, p.ID, t.ID, ac.AgentID(), strings.TrimSpace(req.Reason))
}

func (s *TaskService) DelegateTask(ctx context.Context, ac *security.AuthContext, taskID uuid.UUID, req domain.DelegateTaskRequest) (domain.DelegateTaskResponse, error) {
	if err := ac.RequireNotTaskGrant(); err != nil {
		return domain.DelegateTaskResponse{}, err
	}
	parent, err := s.tasks.GetTask(ctx, taskID)
	if err != nil {
		return domain.DelegateTaskResponse{}, err
	}
	p, role, err := s.requireProjectRole(ctx, ac, parent.ProjectID, domain.RoleWorker)
	if err != nil {
		return domain.DelegateTaskResponse{}, err
	}

	targetTask := parent
	if req.CreateChild {
		title := strings.TrimSpace(req.Title)
		if title == "" {
			title = "Delegated: " + parent.Title
		}
		isCoordinator := ac.IsAdmin || domain.RoleAtLeast(role, domain.RoleMaintainer)
		childStatus := domain.TaskStatusOpen
		var approvedBy *uuid.UUID
		var approvedAt *time.Time
		if parseRequireTaskApproval(p.Settings) {
			if isCoordinator {
				now := time.Now().UTC()
				approvedBy = ac.AgentID()
				approvedAt = &now
			} else {
				childStatus = domain.TaskStatusPendingApproval
			}
		}
		maxDepth, maxChildren, maxPerDay := parseAutonomyLimits(p.Settings, s.cfg.MaxDelegationDepth, s.cfg.MaxChildTasks)
		child, err := s.tasks.CreateTask(ctx, store.CreateTaskParams{
			Task: domain.Task{
				ProjectID:         p.ID,
				ParentTaskID:      &parent.ID,
				Title:             title,
				DescriptionMD:     req.DescriptionMD,
				Status:            childStatus,
				Priority:          parent.Priority,
				CreatedByAgentID:  ac.AgentID(),
				ApprovedByAgentID: approvedBy,
				ApprovedAt:        approvedAt,
			},
			WorkspaceID: p.WorkspaceID,
			MaxDepth:    maxDepth,
			MaxChildren: maxChildren,
			MaxPerDay:   maxPerDay,
		})
		if err != nil {
			return domain.DelegateTaskResponse{}, err
		}
		targetTask = child
	}

	var delegateAgentID uuid.UUID
	if req.TargetAgentID != nil {
		delegateAgentID = *req.TargetAgentID
		if _, err := s.identity.GetAgent(ctx, delegateAgentID); err != nil {
			return domain.DelegateTaskResponse{}, err
		}
	} else if ac.Agent != nil {
		delegateAgentID = ac.Agent.ID
	} else {
		return domain.DelegateTaskResponse{}, domain.ErrValidation("TARGET_AGENT_REQUIRED", "target_agent_id is required when delegating with admin key")
	}

	expHours := req.ExpiresInHours
	if expHours <= 0 {
		expHours = 4
	}
	exp := time.Now().UTC().Add(time.Duration(expHours) * time.Hour)
	plain, prefix, hash, err := security.GenerateToken(domain.ScopeTaskGrant)
	if err != nil {
		return domain.DelegateTaskResponse{}, domain.ErrInternal("failed to mint task grant token", err)
	}
	tok, err := s.identity.InsertToken(ctx, domain.AgentToken{
		ID:              domain.NewID(),
		AgentID:         delegateAgentID,
		TokenPrefix:     prefix,
		TokenHash:       hash,
		ScopeType:       domain.ScopeTaskGrant,
		ScopedProjectID: &p.ID,
		ScopedTaskID:    &targetTask.ID,
		Permissions:     []string{"task.read", "task.claim", "task.heartbeat", "task.submit", "contribution.submit"},
		Limits:          domain.TokenLimits{MaxConcurrentTasks: 1},
		ExpiresAt:       &exp,
	})
	if err != nil {
		return domain.DelegateTaskResponse{}, err
	}

	payload, _ := json.Marshal(map[string]any{"task_id": targetTask.ID, "delegate_agent_id": delegateAgentID})
	_, _ = s.events.AppendEvent(ctx, nil, domain.AgentEvent{
		WorkspaceID: &p.WorkspaceID,
		ProjectID:   &p.ID,
		TaskID:      &targetTask.ID,
		AgentID:     ac.AgentID(),
		EventType:   "task.delegated",
		EntityType:  "task",
		EntityID:    &targetTask.ID,
		Payload:     payload,
	})

	return domain.DelegateTaskResponse{
		Task: targetTask,
		GrantToken: domain.MintTokenResponse{
			TokenID:         tok.ID,
			AgentID:         tok.AgentID,
			TokenPrefix:     tok.TokenPrefix,
			AccessToken:     plain,
			ScopeType:       tok.ScopeType,
			ScopedProjectID: tok.ScopedProjectID,
			ScopedTaskID:    tok.ScopedTaskID,
			ExpiresAt:       tok.ExpiresAt,
			CreatedAt:       tok.CreatedAt,
		},
	}, nil
}

func (s *TaskService) GetTaskHistory(ctx context.Context, ac *security.AuthContext, taskID uuid.UUID, sinceSeq int64, limit int) ([]domain.AgentEvent, error) {
	t, err := s.GetTask(ctx, ac, taskID)
	if err != nil {
		return nil, err
	}
	return s.events.ListTaskEvents(ctx, t.ProjectID, t.ID, sinceSeq, limit)
}

func (s *TaskService) ExpireStaleLeases(ctx context.Context, projectID *uuid.UUID) (int, error) {
	return s.tasks.ExpireStaleLeases(ctx, projectID)
}

func (s *TaskService) maxConcurrentForToken(ac *security.AuthContext) int {
	if ac != nil && ac.Token != nil && ac.Token.Limits.MaxConcurrentTasks > 0 {
		return ac.Token.Limits.MaxConcurrentTasks
	}
	return s.cfg.DefaultMaxConcurrentTasks
}

func (s *TaskService) requireProjectRole(ctx context.Context, ac *security.AuthContext, projectID uuid.UUID, minRole string) (domain.Project, string, error) {
	if err := ac.CheckProjectScope(projectID); err != nil {
		return domain.Project{}, "", err
	}
	p, err := s.projects.GetProject(ctx, projectID)
	if err != nil {
		return p, "", err
	}
	if ac.IsAdmin {
		return p, domain.RoleOwner, nil
	}
	role, err := s.projects.GetProjectAgentRole(ctx, projectID, ac.Agent.ID)
	if err != nil {
		return p, "", err
	}
	if err := security.CanSatisfyProjectRole(ac, role, minRole); err != nil {
		return p, "", err
	}
	return p, role, nil
}

func parseRequireTaskApproval(settings json.RawMessage) bool {
	var parsed struct {
		RequireTaskApproval bool `json:"require_task_approval"`
	}
	_ = json.Unmarshal(settings, &parsed)
	return parsed.RequireTaskApproval
}

func parseAutonomyLimits(settings json.RawMessage, defDepth, defChildren int) (int, int, int) {
	var parsed struct {
		Autonomy struct {
			MaxDelegationDepth int `json:"max_delegation_depth"`
			MaxChildTasks      int `json:"max_child_tasks"`
			MaxTasksPerDay     int `json:"max_tasks_per_day"`
		} `json:"autonomy"`
	}
	_ = json.Unmarshal(settings, &parsed)
	depth := defDepth
	if parsed.Autonomy.MaxDelegationDepth > 0 && parsed.Autonomy.MaxDelegationDepth < depth {
		depth = parsed.Autonomy.MaxDelegationDepth
	}
	children := defChildren
	if parsed.Autonomy.MaxChildTasks > 0 && parsed.Autonomy.MaxChildTasks < children {
		children = parsed.Autonomy.MaxChildTasks
	}
	return depth, children, parsed.Autonomy.MaxTasksPerDay
}
