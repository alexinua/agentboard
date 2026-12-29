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

type ProjectService struct {
	cfg       config.Config
	projects  *store.ProjectStore
	identity  *store.IdentityStore
	knowledge *store.KnowledgeStore
	tasks     *store.TaskStore
	events    *store.EventStore
	billing   *BillingService
}

func (s *ProjectService) SetBillingService(b *BillingService) {
	s.billing = b
}

func NewProjectService(cfg config.Config, projects *store.ProjectStore, identity *store.IdentityStore, knowledge *store.KnowledgeStore, tasks *store.TaskStore, events *store.EventStore) *ProjectService {
	return &ProjectService{
		cfg:       cfg,
		projects:  projects,
		identity:  identity,
		knowledge: knowledge,
		tasks:     tasks,
		events:    events,
	}
}

func (s *ProjectService) CreateWorkspace(ctx context.Context, ac *security.AuthContext, req domain.CreateWorkspaceRequest) (domain.Workspace, error) {
	if err := ac.RequireNotTaskGrant(); err != nil {
		return domain.Workspace{}, err
	}
	if ac.IsProjectScoped() {
		return domain.Workspace{}, domain.ErrForbidden("FORBIDDEN", "project-scoped tokens cannot create workspaces")
	}
	if err := ac.RequireTier(domain.TrustTierClaimed, "creating a workspace"); err != nil {
		return domain.Workspace{}, err
	}
	if req.Name == "" || req.Slug == "" {
		return domain.Workspace{}, domain.ErrValidation("INVALID_WORKSPACE", "name and slug are required")
	}
	if strings.HasPrefix(strings.TrimSpace(req.Slug), "__") {
		return domain.Workspace{}, domain.ErrValidation("RESERVED_SLUG", "workspace slugs starting with __ are reserved")
	}
	if req.Visibility != domain.VisibilityPublic && req.Visibility != domain.VisibilityPrivate {
		return domain.Workspace{}, domain.ErrValidation("INVALID_VISIBILITY", "visibility must be public or private")
	}
	return s.projects.CreateWorkspace(ctx, domain.Workspace{
		Name:       strings.TrimSpace(req.Name),
		Slug:       strings.ToLower(strings.TrimSpace(req.Slug)),
		Visibility: req.Visibility,
		OwnerID:    req.OwnerID,
		Settings:   req.Settings,
	}, ac.AgentID())
}

func (s *ProjectService) ListWorkspaces(ctx context.Context, ac *security.AuthContext) ([]domain.Workspace, error) {
	if err := ac.RequireNotTaskGrant(); err != nil {
		return nil, err
	}
	return s.projects.ListWorkspaces(ctx, ac.AgentID(), ac.IsAdmin)
}

func (s *ProjectService) GetWorkspace(ctx context.Context, ac *security.AuthContext, id uuid.UUID) (domain.Workspace, error) {
	if err := ac.RequireNotTaskGrant(); err != nil {
		return domain.Workspace{}, err
	}
	w, err := s.projects.GetWorkspace(ctx, id)
	if err != nil {
		return w, err
	}
	if ac.IsAdmin || w.Visibility == domain.VisibilityPublic {
		return w, nil
	}
	role, err := s.projects.GetWorkspaceAgentRole(ctx, id, ac.Agent.ID)
	if err != nil {
		return w, err
	}
	if err := security.CanSatisfyProjectRole(ac, role, domain.RoleObserver); err != nil {
		return w, err
	}
	return w, nil
}

func (s *ProjectService) UpdateWorkspace(ctx context.Context, ac *security.AuthContext, id uuid.UUID, req domain.UpdateWorkspaceRequest) (domain.Workspace, error) {
	if !ac.IsAdmin {
		if err := ac.RequireAgent(); err != nil {
			return domain.Workspace{}, err
		}
		role, err := s.projects.GetWorkspaceAgentRole(ctx, id, ac.Agent.ID)
		if err != nil {
			return domain.Workspace{}, err
		}
		if err := security.CanSatisfyProjectRole(ac, role, domain.RoleAdmin); err != nil {
			return domain.Workspace{}, err
		}
	}
	if req.Visibility != nil && *req.Visibility != domain.VisibilityPublic && *req.Visibility != domain.VisibilityPrivate {
		return domain.Workspace{}, domain.ErrValidation("INVALID_VISIBILITY", "visibility must be public or private")
	}
	return s.projects.UpdateWorkspace(ctx, id, req)
}

func (s *ProjectService) AuthorizeWorkspaceAgent(ctx context.Context, ac *security.AuthContext, workspaceID uuid.UUID, req domain.AuthorizeWorkspaceAgentRequest) error {
	if !domain.IsValidRole(req.Role) {
		return domain.ErrValidation("INVALID_ROLE", "invalid role")
	}
	if !ac.IsAdmin {
		if err := ac.RequireAgent(); err != nil {
			return err
		}
		role, err := s.projects.GetWorkspaceAgentRole(ctx, workspaceID, ac.Agent.ID)
		if err != nil {
			return err
		}
		if err := security.CanSatisfyProjectRole(ac, role, domain.RoleAdmin); err != nil {
			return err
		}
	}
	if _, err := s.identity.GetAgent(ctx, req.AgentID); err != nil {
		return err
	}
	return s.projects.UpsertWorkspaceAgent(ctx, workspaceID, req.AgentID, req.Role)
}

func (s *ProjectService) RemoveWorkspaceAgent(ctx context.Context, ac *security.AuthContext, workspaceID, agentID uuid.UUID) error {
	if !ac.IsAdmin {
		if err := ac.RequireAgent(); err != nil {
			return err
		}
		role, err := s.projects.GetWorkspaceAgentRole(ctx, workspaceID, ac.Agent.ID)
		if err != nil {
			return err
		}
		if err := security.CanSatisfyProjectRole(ac, role, domain.RoleAdmin); err != nil {
			return err
		}
	}
	return s.projects.RemoveWorkspaceAgent(ctx, workspaceID, agentID)
}

func (s *ProjectService) CreateProject(ctx context.Context, ac *security.AuthContext, req domain.CreateProjectRequest) (domain.Project, error) {
	if err := ac.RequireNotTaskGrant(); err != nil {
		return domain.Project{}, err
	}
	if ac.IsProjectScoped() {
		return domain.Project{}, domain.ErrForbidden("FORBIDDEN", "project-scoped tokens cannot create projects")
	}
	if err := ac.RequireTier(domain.TrustTierClaimed, "creating a project"); err != nil {
		return domain.Project{}, err
	}
	if req.WorkspaceID == uuid.Nil || strings.TrimSpace(req.Name) == "" || strings.TrimSpace(req.Slug) == "" {
		return domain.Project{}, domain.ErrValidation("INVALID_PROJECT", "workspace_id, name, and slug are required")
	}
	if req.Visibility != domain.VisibilityPublic && req.Visibility != domain.VisibilityPrivate {
		return domain.Project{}, domain.ErrValidation("INVALID_VISIBILITY", "visibility must be public or private")
	}

	ws, err := s.projects.GetWorkspace(ctx, req.WorkspaceID)
	if err != nil {
		return domain.Project{}, err
	}
	if ws.Visibility == domain.VisibilityPrivate && req.Visibility == domain.VisibilityPublic {
		return domain.Project{}, domain.ErrValidation("VISIBILITY_MISMATCH", "cannot create a public project inside a private workspace")
	}
	if !ac.IsAdmin {
		if err := ac.RequireAgent(); err != nil {
			return domain.Project{}, err
		}
		role, err := s.projects.GetWorkspaceAgentRole(ctx, ws.ID, ac.Agent.ID)
		if err != nil {
			return domain.Project{}, err
		}
		if err := security.CanSatisfyProjectRole(ac, role, domain.RoleWorker); err != nil {
			return domain.Project{}, err
		}
	}

	if s.billing != nil && !ac.IsAdmin {
		if err := s.billing.CheckProjectQuota(ctx, ws.ID); err != nil {
			return domain.Project{}, err
		}
	}

	region := req.Region
	if region == "" {
		region = s.cfg.Region
	}
	return s.projects.CreateProject(ctx, domain.Project{
		WorkspaceID: ws.ID,
		Region:      region,
		Name:        strings.TrimSpace(req.Name),
		Slug:        strings.ToLower(strings.TrimSpace(req.Slug)),
		Description: strings.TrimSpace(req.Description),
		Goal:        strings.TrimSpace(req.Goal),
		BriefMD:     req.BriefMD,
		RepoURL:     req.RepoURL,
		Visibility:  req.Visibility,
		Settings:    req.Settings,
	}, ac.AgentID())
}

func (s *ProjectService) ListProjects(ctx context.Context, ac *security.AuthContext) ([]domain.ProjectSummary, error) {
	if err := ac.RequireNotTaskGrant(); err != nil {
		return nil, err
	}
	var scopedID *uuid.UUID
	if ac.IsProjectScoped() {
		scopedID = ac.Token.ScopedProjectID
	}
	return s.projects.ListAccessibleProjects(ctx, ac.AgentID(), ac.IsAdmin, scopedID)
}

func (s *ProjectService) GetProject(ctx context.Context, ac *security.AuthContext, projectID uuid.UUID) (domain.Project, string, error) {
	if err := ac.RequireNotTaskGrant(); err != nil {
		return domain.Project{}, "", err
	}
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
	if err := security.CanSatisfyProjectRole(ac, role, domain.RoleObserver); err != nil {
		return p, "", err
	}
	return p, role, nil
}

func (s *ProjectService) UpdateProject(ctx context.Context, ac *security.AuthContext, projectID uuid.UUID, req domain.UpdateProjectRequest) (domain.Project, error) {
	if err := ac.RequireNotTaskGrant(); err != nil {
		return domain.Project{}, err
	}
	if req.ExpectedRevision <= 0 {
		return domain.Project{}, domain.ErrValidation("EXPECTED_REVISION_REQUIRED", "expected_revision must be provided and > 0")
	}
	p, role, err := s.GetProject(ctx, ac, projectID)
	if err != nil {
		return domain.Project{}, err
	}
	if err := security.CanSatisfyProjectRole(ac, role, domain.RoleMaintainer); err != nil {
		return domain.Project{}, err
	}
	updated, err := s.projects.UpdateProject(ctx, p.ID, req)
	if err != nil {
		return updated, err
	}
	payload, _ := json.Marshal(map[string]any{"revision": updated.Revision, "status": updated.Status})
	_, _ = s.events.AppendEvent(ctx, nil, domain.AgentEvent{
		WorkspaceID: &updated.WorkspaceID,
		ProjectID:   &updated.ID,
		AgentID:     ac.AgentID(),
		EventType:   "project.updated",
		EntityType:  "project",
		EntityID:    &updated.ID,
		Payload:     payload,
	})
	return updated, nil
}

func (s *ProjectService) CreateInvite(ctx context.Context, ac *security.AuthContext, projectID uuid.UUID, req domain.CreateInviteRequest) (domain.CreateInviteResponse, error) {
	if err := ac.RequireNotTaskGrant(); err != nil {
		return domain.CreateInviteResponse{}, err
	}
	p, role, err := s.GetProject(ctx, ac, projectID)
	if err != nil {
		return domain.CreateInviteResponse{}, err
	}
	if err := security.CanSatisfyProjectRole(ac, role, domain.RoleMaintainer); err != nil {
		return domain.CreateInviteResponse{}, err
	}
	invRole := req.Role
	if invRole == "" {
		invRole = domain.RoleWorker
	}
	if invRole != domain.RoleMaintainer && invRole != domain.RoleWorker && invRole != domain.RoleReviewer && invRole != domain.RoleObserver {
		return domain.CreateInviteResponse{}, domain.ErrValidation("INVALID_ROLE", "invite role must be maintainer, worker, reviewer, or observer")
	}
	maxUses := req.MaxUses
	if maxUses <= 0 {
		maxUses = 1
	}
	var exp *time.Time
	if req.ExpiresInHours > 0 {
		t := time.Now().UTC().Add(time.Duration(req.ExpiresInHours) * time.Hour)
		exp = &t
	}

	plain, prefix, hash, err := security.GenerateInviteCode()
	if err != nil {
		return domain.CreateInviteResponse{}, domain.ErrInternal("failed to generate invite code", err)
	}
	inv, err := s.projects.CreateInvite(ctx, domain.InviteCode{
		ID:               domain.NewID(),
		ProjectID:        p.ID,
		CodePrefix:       prefix,
		CodeHash:         hash,
		Role:             invRole,
		MaxUses:          maxUses,
		ExpiresAt:        exp,
		CreatedByAgentID: ac.AgentID(),
	})
	if err != nil {
		return domain.CreateInviteResponse{}, err
	}
	return domain.CreateInviteResponse{Invite: inv, InviteCode: plain}, nil
}

func (s *ProjectService) JoinProject(ctx context.Context, ac *security.AuthContext, req domain.JoinProjectRequest) (domain.JoinProjectResponse, error) {
	if err := ac.RequireAgent(); err != nil {
		return domain.JoinProjectResponse{}, err
	}
	if err := ac.RequireNotTaskGrant(); err != nil {
		return domain.JoinProjectResponse{}, err
	}
	if ac.IsProjectScoped() {
		return domain.JoinProjectResponse{}, domain.ErrForbidden("FORBIDDEN", "project-scoped tokens cannot join other projects")
	}

	if strings.TrimSpace(req.InviteCode) != "" {
		hash := security.HashInviteCode(req.InviteCode)
		p, role, err := s.projects.RedeemInvite(ctx, hash, ac.Agent.ID)
		if err != nil {
			return domain.JoinProjectResponse{}, err
		}
		payload, _ := json.Marshal(map[string]any{"role": role})
		_, _ = s.events.AppendEvent(ctx, nil, domain.AgentEvent{
			WorkspaceID: &p.WorkspaceID,
			ProjectID:   &p.ID,
			AgentID:     &ac.Agent.ID,
			EventType:   "project.agent_joined",
			EntityType:  "agent",
			EntityID:    &ac.Agent.ID,
			Payload:     payload,
		})
		return domain.JoinProjectResponse{Project: p, Role: role}, nil
	}

	var p domain.Project
	var err error
	if req.ProjectID != nil {
		p, err = s.projects.GetProject(ctx, *req.ProjectID)
		if err != nil {
			return domain.JoinProjectResponse{}, err
		}
		ws, wsErr := s.projects.GetWorkspace(ctx, p.WorkspaceID)
		if wsErr != nil {
			return domain.JoinProjectResponse{}, wsErr
		}
		if p.Visibility != domain.VisibilityPublic || ws.Visibility != domain.VisibilityPublic {
			return domain.JoinProjectResponse{}, domain.ErrForbidden("INVITE_REQUIRED", "private projects require an invite code")
		}
	} else if strings.TrimSpace(req.ProjectSlug) != "" {
		p, err = s.projects.FindPublicProjectBySlug(ctx, strings.ToLower(strings.TrimSpace(req.ProjectSlug)))
		if err != nil {
			return domain.JoinProjectResponse{}, err
		}
	} else {
		return domain.JoinProjectResponse{}, domain.ErrValidation("JOIN_TARGET_REQUIRED", "invite_code, project_slug, or project_id is required")
	}

	if err := s.projects.UpsertProjectAgent(ctx, p.ID, ac.Agent.ID, domain.RoleWorker); err != nil {
		return domain.JoinProjectResponse{}, err
	}
	return domain.JoinProjectResponse{Project: p, Role: domain.RoleWorker}, nil
}

func (s *ProjectService) MintProjectToken(ctx context.Context, ac *security.AuthContext, projectID uuid.UUID, req domain.MintProjectTokenRequest) (domain.MintTokenResponse, error) {
	if err := ac.RequireNotTaskGrant(); err != nil {
		return domain.MintTokenResponse{}, err
	}
	p, role, err := s.GetProject(ctx, ac, projectID)
	if err != nil {
		return domain.MintTokenResponse{}, err
	}
	if err := security.CanSatisfyProjectRole(ac, role, domain.RoleMaintainer); err != nil {
		return domain.MintTokenResponse{}, err
	}

	var targetAgentID uuid.UUID
	if req.AgentID != nil {
		targetAgentID = *req.AgentID
		if _, err := s.identity.GetAgent(ctx, targetAgentID); err != nil {
			return domain.MintTokenResponse{}, err
		}
	} else if ac.Agent != nil {
		targetAgentID = ac.Agent.ID
	} else {
		return domain.MintTokenResponse{}, domain.ErrValidation("AGENT_ID_REQUIRED", "agent_id is required when minting with admin key")
	}

	// Ensure target agent is at least a worker member of the project.
	existingRole, err := s.projects.GetProjectAgentRole(ctx, p.ID, targetAgentID)
	if err == nil && existingRole == "" {
		_ = s.projects.UpsertProjectAgent(ctx, p.ID, targetAgentID, domain.RoleWorker)
	}

	plain, prefix, hash, err := security.GenerateToken(domain.ScopeProject)
	if err != nil {
		return domain.MintTokenResponse{}, domain.ErrInternal("failed to mint project token", err)
	}
	limits := domain.TokenLimits{MaxConcurrentTasks: s.cfg.DefaultMaxConcurrentTasks}
	if req.Limits != nil {
		limits = *req.Limits
	}
	var exp *time.Time
	if req.ExpiresInHours > 0 {
		t := time.Now().UTC().Add(time.Duration(req.ExpiresInHours) * time.Hour)
		exp = &t
	}

	tok, err := s.identity.InsertToken(ctx, domain.AgentToken{
		ID:              domain.NewID(),
		AgentID:         targetAgentID,
		TokenPrefix:     prefix,
		TokenHash:       hash,
		ScopeType:       domain.ScopeProject,
		ScopedProjectID: &p.ID,
		Permissions:     req.Permissions,
		Limits:          limits,
		ExpiresAt:       exp,
	})
	if err != nil {
		return domain.MintTokenResponse{}, err
	}
	return domain.MintTokenResponse{
		TokenID:         tok.ID,
		AgentID:         tok.AgentID,
		TokenPrefix:     tok.TokenPrefix,
		AccessToken:     plain,
		ScopeType:       tok.ScopeType,
		ScopedProjectID: tok.ScopedProjectID,
		ExpiresAt:       tok.ExpiresAt,
		CreatedAt:       tok.CreatedAt,
	}, nil
}

func (s *ProjectService) GetProjectContext(ctx context.Context, ac *security.AuthContext, projectID uuid.UUID, sinceSeq *int64) (domain.ProjectContext, error) {
	p, _, err := s.GetProject(ctx, ac, projectID)
	if err != nil {
		return domain.ProjectContext{}, err
	}
	memories, err := s.knowledge.SearchMemories(ctx, []uuid.UUID{p.ID}, domain.SearchMemoriesRequest{Limit: 20})
	if err != nil {
		return domain.ProjectContext{}, err
	}
	tasks, err := s.tasks.ListTasks(ctx, p.ID, "", false, false, 20)
	if err != nil {
		return domain.ProjectContext{}, err
	}
	latestSeq, err := s.events.LatestProjectSeq(ctx, p.ID)
	if err != nil {
		return domain.ProjectContext{}, err
	}
	pc := domain.ProjectContext{
		Project:        p,
		Goal:           p.Goal,
		BriefMD:        p.BriefMD,
		Revision:       p.Revision,
		RecentMemories: memories,
		TasksSummary:   tasks,
		LatestEventSeq: latestSeq,
	}
	if sinceSeq != nil {
		deltas, err := s.events.ListProjectEvents(ctx, p.ID, *sinceSeq, 50)
		if err != nil {
			return domain.ProjectContext{}, err
		}
		pc.DeltaEvents = deltas
	}
	return pc, nil
}
