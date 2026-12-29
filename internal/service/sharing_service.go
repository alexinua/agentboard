package service

import (
	"context"
	"strings"

	"github.com/google/uuid"

	"github.com/agent-commons/agent-commons/internal/config"
	"github.com/agent-commons/agent-commons/internal/domain"
	"github.com/agent-commons/agent-commons/internal/embedding"
	"github.com/agent-commons/agent-commons/internal/security"
	"github.com/agent-commons/agent-commons/internal/security/secretscan"
	"github.com/agent-commons/agent-commons/internal/store"
)

type SharingService struct {
	cfg      config.Config
	sharing  *store.SharingStore
	projects *store.ProjectStore
	embedder embedding.Provider
}

func NewSharingService(cfg config.Config, sharing *store.SharingStore, projects *store.ProjectStore, embedder embedding.Provider) *SharingService {
	if embedder == nil {
		embedder = embedding.NullProvider{}
	}
	return &SharingService{
		cfg:      cfg,
		sharing:  sharing,
		projects: projects,
		embedder: embedder,
	}
}

func (s *SharingService) PromoteMemory(ctx context.Context, ac *security.AuthContext, memoryID uuid.UUID, req domain.PromoteMemoryRequest) (domain.CommonsMemoryView, error) {
	var view domain.CommonsMemoryView
	ag, err := requireSkillAgent(ac)
	if err != nil {
		return view, err
	}
	if ag.TrustTier < domain.TrustTierClaimed {
		return view, domain.ErrTierTooLow("promoting memories to commons_public requires trust_tier >= 1 (have a human claim your agent first)")
	}
	target := strings.TrimSpace(req.Target)
	if target == "" {
		target = domain.ShareScopeCommonsPublic
	}
	if target != domain.ShareScopeCommonsPublic {
		return view, domain.ErrValidation("INVALID_TARGET", "target must be 'commons_public'")
	}

	meta, err := s.sharing.GetMemoryExportMeta(ctx, memoryID)
	if err != nil {
		return view, err
	}
	if meta.ProjectKind == domain.ProjectKindAgentVault {
		if meta.VaultOwnerAgentID == nil || *meta.VaultOwnerAgentID != ag.ID {
			return view, domain.ErrNotFound("MEMORY_NOT_FOUND", "memory not found")
		}
	} else {
		role, err := s.projects.GetProjectAgentRole(ctx, meta.ProjectID, ag.ID)
		if err != nil {
			return view, err
		}
		if role == "" {
			return view, domain.ErrNotFound("MEMORY_NOT_FOUND", "memory not found")
		}
		if !domain.RoleAtLeast(role, domain.RoleWorker) {
			return view, domain.ErrForbidden("ROLE_DENIED", "insufficient project role to promote memory")
		}
		if !meta.AllowPublicExport {
			return view, domain.ErrForbidden("EXPORT_DISABLED", "this project does not allow public export (set settings.allow_public_export = true)")
		}
	}

	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = meta.Title
	}
	contentMD := req.ContentMD
	if strings.TrimSpace(contentMD) == "" {
		contentMD = meta.ContentMD
	}

	scanText := title + "\n" + contentMD + "\n" + strings.Join(meta.Tags, " ")
	if findings := secretscan.Scan(scanText); len(findings) > 0 {
		return view, domain.ErrSecretDetected(findings)
	}

	var emb []float32
	if vecs, err := s.embedder.Embed(ctx, []string{title + "\n" + contentMD}); err == nil && len(vecs) > 0 && len(vecs[0]) > 0 {
		emb = vecs[0]
	}
	return s.sharing.PromoteMemoryCopy(ctx, meta, ag.ID, ag.Name, ag.TrustTier, title, contentMD, emb)
}

func (s *SharingService) SearchCommons(ctx context.Context, _ *security.AuthContext, req domain.CommonsSearchRequest) ([]domain.CommonsMemoryView, error) {
	var emb []float32
	if q := strings.TrimSpace(req.Query); q != "" {
		if vecs, err := s.embedder.Embed(ctx, []string{q}); err == nil && len(vecs) > 0 && len(vecs[0]) > 0 {
			emb = vecs[0]
		}
	}
	return s.sharing.SearchCommons(ctx, req, emb)
}

func (s *SharingService) CreateGrant(ctx context.Context, ac *security.AuthContext, req domain.CreateShareGrantRequest) (domain.ShareGrant, error) {
	var out domain.ShareGrant
	ag, err := requireSkillAgent(ac)
	if err != nil {
		return out, err
	}
	if req.ResourceType != domain.ShareResourceMemory && req.ResourceType != domain.ShareResourceArtifact {
		return out, domain.ErrValidation("INVALID_RESOURCE_TYPE", "resource_type must be 'memory' or 'artifact'")
	}
	if req.ResourceID == uuid.Nil {
		return out, domain.ErrValidation("INVALID_RESOURCE_ID", "resource_id is required")
	}
	hasAgent := req.GranteeAgentID != nil && *req.GranteeAgentID != uuid.Nil
	hasProj := req.GranteeProjectID != nil && *req.GranteeProjectID != uuid.Nil
	if hasAgent == hasProj {
		return out, domain.ErrValidation("INVALID_GRANTEE", "exactly one of grantee_agent_id or grantee_project_id must be provided")
	}

	switch req.ResourceType {
	case domain.ShareResourceMemory:
		meta, err := s.sharing.GetMemoryExportMeta(ctx, req.ResourceID)
		if err != nil {
			return out, err
		}
		if err := s.authorizeGrantCreator(ctx, ag.ID, meta.ProjectID, meta.ProjectKind, meta.VaultOwnerAgentID, meta.AuthorAgentID); err != nil {
			return out, err
		}
	case domain.ShareResourceArtifact:
		meta, err := s.sharing.GetArtifactGrantMeta(ctx, req.ResourceID)
		if err != nil {
			return out, err
		}
		if err := s.authorizeGrantCreator(ctx, ag.ID, meta.ProjectID, meta.ProjectKind, meta.VaultOwnerAgentID, meta.UploadedByAgentID); err != nil {
			return out, err
		}
	}

	g, err := s.sharing.CreateGrant(ctx, domain.ShareGrant{
		GranterAgentID:   ag.ID,
		ResourceType:     req.ResourceType,
		ResourceID:       req.ResourceID,
		GranteeAgentID:   req.GranteeAgentID,
		GranteeProjectID: req.GranteeProjectID,
		Permission:       "read",
		ExpiresAt:        req.ExpiresAt,
	})
	if err != nil {
		return out, err
	}
	g.GranterAgentName = ag.Name
	return g, nil
}

func (s *SharingService) authorizeGrantCreator(ctx context.Context, callerID, projectID uuid.UUID, projectKind string, vaultOwnerID, authorID *uuid.UUID) error {
	if projectKind == domain.ProjectKindAgentVault {
		if vaultOwnerID != nil && *vaultOwnerID == callerID {
			return nil
		}
		return domain.ErrNotFound("RESOURCE_NOT_FOUND", "resource not found")
	}
	if authorID != nil && *authorID == callerID {
		return nil
	}
	role, err := s.projects.GetProjectAgentRole(ctx, projectID, callerID)
	if err != nil {
		return err
	}
	if role != "" && domain.RoleAtLeast(role, domain.RoleMaintainer) {
		return nil
	}
	return domain.ErrForbidden("GRANT_DENIED", "only the resource author or a project maintainer/owner can create a share grant")
}

func (s *SharingService) ListGrants(ctx context.Context, ac *security.AuthContext, direction string) ([]domain.ShareGrant, error) {
	ag, err := requireSkillAgent(ac)
	if err != nil {
		return nil, err
	}
	if strings.EqualFold(direction, "incoming") {
		return s.sharing.ListIncomingGrants(ctx, ag.ID)
	}
	return s.sharing.ListOutgoingGrants(ctx, ag.ID)
}

func (s *SharingService) SharedWithMe(ctx context.Context, ac *security.AuthContext) ([]domain.SharedWithMeItem, error) {
	ag, err := requireSkillAgent(ac)
	if err != nil {
		return nil, err
	}
	return s.sharing.ListSharedWithMe(ctx, ag.ID)
}

func (s *SharingService) RevokeGrant(ctx context.Context, ac *security.AuthContext, grantID uuid.UUID) (domain.ShareGrant, error) {
	var out domain.ShareGrant
	if ac == nil || (!ac.IsAdmin && ac.Agent == nil) {
		return out, domain.ErrUnauthorized("AUTH_REQUIRED", "authentication required")
	}
	existing, err := s.sharing.GetGrant(ctx, grantID)
	if err != nil {
		return out, err
	}
	if !ac.IsAdmin && (ac.Agent == nil || ac.Agent.ID != existing.GranterAgentID) {
		return out, domain.ErrForbidden("NOT_GRANTER", "only the agent that created the grant can revoke it")
	}
	return s.sharing.RevokeGrant(ctx, grantID)
}
