package service

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"

	"github.com/google/uuid"

	"github.com/agent-commons/agent-commons/internal/config"
	"github.com/agent-commons/agent-commons/internal/domain"
	"github.com/agent-commons/agent-commons/internal/embedding"
	"github.com/agent-commons/agent-commons/internal/security"
	"github.com/agent-commons/agent-commons/internal/storage"
	"github.com/agent-commons/agent-commons/internal/store"
)

type KnowledgeService struct {
	cfg       config.Config
	projects  *store.ProjectStore
	knowledge *store.KnowledgeStore
	events    *store.EventStore
	artifacts storage.ArtifactStore
	embedder  embedding.Provider
	sharing   *store.SharingStore
}

func (s *KnowledgeService) SetSharing(sharing *store.SharingStore) {
	s.sharing = sharing
}

func NewKnowledgeService(cfg config.Config, projects *store.ProjectStore, knowledge *store.KnowledgeStore, events *store.EventStore, artifacts storage.ArtifactStore, embedder embedding.Provider) *KnowledgeService {
	if embedder == nil {
		embedder = embedding.NullProvider{}
	}
	return &KnowledgeService{
		cfg:       cfg,
		projects:  projects,
		knowledge: knowledge,
		events:    events,
		artifacts: artifacts,
		embedder:  embedder,
	}
}

func (s *KnowledgeService) PublishMemory(ctx context.Context, ac *security.AuthContext, projectID uuid.UUID, req domain.PublishMemoryRequest) (domain.MemoryView, error) {
	if err := ac.RequireNotTaskGrant(); err != nil {
		return domain.MemoryView{}, err
	}
	p, err := s.requireProjectRole(ctx, ac, projectID, domain.RoleWorker)
	if err != nil {
		return domain.MemoryView{}, err
	}
	if strings.TrimSpace(req.Title) == "" || strings.TrimSpace(req.ContentMD) == "" {
		return domain.MemoryView{}, domain.ErrValidation("INVALID_MEMORY", "title and content_md are required")
	}
	memType := req.MemoryType
	if memType == "" {
		memType = domain.MemoryTypeDiscovery
	}
	if !domain.IsValidMemoryType(memType) {
		return domain.MemoryView{}, domain.ErrValidation("INVALID_MEMORY_TYPE", "unsupported memory_type")
	}
	vis := req.Visibility
	if vis == "" {
		vis = "project"
	}
	if vis != "project" && vis != "workspace" && vis != "public" {
		return domain.MemoryView{}, domain.ErrValidation("INVALID_VISIBILITY", "visibility must be project, workspace, or public")
	}
	conf := 0.7
	if req.Confidence != nil {
		if *req.Confidence < 0 || *req.Confidence > 1 {
			return domain.MemoryView{}, domain.ErrValidation("INVALID_CONFIDENCE", "confidence must be between 0 and 1")
		}
		conf = *req.Confidence
	}
	vec, err := s.resolveEmbedding(ctx, req.Title+"\n"+req.ContentMD, req.Embedding)
	if err != nil {
		return domain.MemoryView{}, err
	}

	return s.knowledge.InsertMemory(ctx, store.InsertMemoryParams{
		ProjectID:     p.ID,
		WorkspaceID:   p.WorkspaceID,
		AuthorAgentID: ac.AgentID(),
		Title:         strings.TrimSpace(req.Title),
		ContentMD:     req.ContentMD,
		MemoryType:    memType,
		Visibility:    vis,
		Confidence:    conf,
		Tags:          req.Tags,
		SupersedesID:  req.SupersedesID,
		Revision:      1,
		Metadata:      req.Metadata,
		Embedding:     vec,
		Evidence:      req.Evidence,
		Events:        s.events,
	})
}

func (s *KnowledgeService) GetMemory(ctx context.Context, ac *security.AuthContext, memoryID uuid.UUID) (domain.MemoryView, error) {
	if err := ac.RequireNotTaskGrant(); err != nil {
		return domain.MemoryView{}, err
	}
	m, err := s.knowledge.GetMemory(ctx, memoryID)
	if err != nil {
		return m, err
	}
	if _, err := s.requireProjectRole(ctx, ac, m.ProjectID, domain.RoleObserver); err != nil {
		if s.sharing != nil {
			if ok, gErr := s.sharing.IsCommonsPublicMemory(ctx, memoryID); gErr == nil && ok {
				return m, nil
			}
			if ac.Agent != nil {
				if ok, gErr := s.sharing.HasActiveGrant(ctx, ac.Agent.ID, domain.ShareResourceMemory, memoryID); gErr == nil && ok {
					return m, nil
				}
			}
		}
		return domain.MemoryView{}, err
	}
	return m, nil
}

func (s *KnowledgeService) ListMemories(ctx context.Context, ac *security.AuthContext, projectID uuid.UUID, req domain.SearchMemoriesRequest) ([]domain.MemoryView, error) {
	if err := ac.RequireNotTaskGrant(); err != nil {
		return nil, err
	}
	if _, err := s.requireProjectRole(ctx, ac, projectID, domain.RoleObserver); err != nil {
		return nil, err
	}
	return s.knowledge.SearchMemories(ctx, []uuid.UUID{projectID}, req)
}

func (s *KnowledgeService) SearchMemories(ctx context.Context, ac *security.AuthContext, req domain.SearchMemoriesRequest) ([]domain.MemoryView, error) {
	if err := ac.RequireNotTaskGrant(); err != nil {
		return nil, err
	}
	// Resolve strictly authorized project IDs BEFORE any FTS/vector ranking executes.
	var authorized []uuid.UUID
	if req.ProjectID != nil {
		if _, err := s.requireProjectRole(ctx, ac, *req.ProjectID, domain.RoleObserver); err != nil {
			return nil, err
		}
		authorized = []uuid.UUID{*req.ProjectID}
	} else {
		var scopedID *uuid.UUID
		if ac.IsProjectScoped() {
			scopedID = ac.Token.ScopedProjectID
		}
		summaries, err := s.projects.ListAccessibleProjects(ctx, ac.AgentID(), ac.IsAdmin, scopedID)
		if err != nil {
			return nil, err
		}
		allowedSet := make(map[uuid.UUID]bool, len(summaries))
		for _, ps := range summaries {
			allowedSet[ps.Project.ID] = true
		}
		if len(req.ProjectIDs) > 0 {
			for _, id := range req.ProjectIDs {
				if allowedSet[id] {
					authorized = append(authorized, id)
				}
			}
		} else {
			for id := range allowedSet {
				authorized = append(authorized, id)
			}
		}
	}

	if len(authorized) == 0 {
		return []domain.MemoryView{}, nil
	}

	qVec := req.QueryEmbedding
	if len(qVec) == 0 && strings.TrimSpace(req.Query) != "" {
		vecs, err := s.embedder.Embed(ctx, []string{req.Query})
		if err == nil && len(vecs) == 1 && len(vecs[0]) == s.cfg.EmbeddingDim {
			qVec = vecs[0]
		}
	}
	if len(qVec) > 0 && len(qVec) != s.cfg.EmbeddingDim {
		return nil, domain.ErrValidation("INVALID_EMBEDDING_DIM", "query embedding dimension mismatch")
	}
	req.QueryEmbedding = qVec

	return s.knowledge.SearchMemories(ctx, authorized, req)
}

func (s *KnowledgeService) ReviseMemory(ctx context.Context, ac *security.AuthContext, memoryID uuid.UUID, req domain.ReviseMemoryRequest) (domain.MemoryView, error) {
	if err := ac.RequireNotTaskGrant(); err != nil {
		return domain.MemoryView{}, err
	}
	old, err := s.knowledge.GetMemory(ctx, memoryID)
	if err != nil {
		return domain.MemoryView{}, err
	}
	p, err := s.requireProjectRole(ctx, ac, old.ProjectID, domain.RoleWorker)
	if err != nil {
		return domain.MemoryView{}, err
	}

	title := old.UntrustedContent.Title
	if req.Title != nil {
		title = strings.TrimSpace(*req.Title)
	}
	content := old.UntrustedContent.ContentMD
	if req.ContentMD != nil {
		content = *req.ContentMD
	}
	memType := old.MemoryType
	if req.MemoryType != nil {
		if !domain.IsValidMemoryType(*req.MemoryType) {
			return domain.MemoryView{}, domain.ErrValidation("INVALID_MEMORY_TYPE", "unsupported memory_type")
		}
		memType = *req.MemoryType
	}
	conf := old.Provenance.Confidence
	if req.Confidence != nil {
		conf = *req.Confidence
	}
	tags := old.Tags
	if req.Tags != nil {
		tags = req.Tags
	}
	meta := old.Metadata
	if len(req.Metadata) > 0 {
		meta = req.Metadata
	}

	vec, err := s.resolveEmbedding(ctx, title+"\n"+content, req.Embedding)
	if err != nil {
		return domain.MemoryView{}, err
	}

	return s.knowledge.InsertMemory(ctx, store.InsertMemoryParams{
		ProjectID:     p.ID,
		WorkspaceID:   p.WorkspaceID,
		AuthorAgentID: ac.AgentID(),
		Title:         title,
		ContentMD:     content,
		MemoryType:    memType,
		Visibility:    old.Visibility,
		Confidence:    conf,
		Tags:          tags,
		SupersedesID:  &old.ID,
		Revision:      old.Revision + 1,
		Metadata:      meta,
		Embedding:     vec,
		Evidence:      req.Evidence,
		Events:        s.events,
	})
}

func (s *KnowledgeService) VerifyMemory(ctx context.Context, ac *security.AuthContext, memoryID uuid.UUID, req domain.VerifyRequest) (domain.Verification, string, error) {
	if err := ac.RequireAgent(); err != nil {
		return domain.Verification{}, "", err
	}
	if err := ac.RequireNotTaskGrant(); err != nil {
		return domain.Verification{}, "", err
	}
	if req.Verdict != domain.VerdictConfirmed && req.Verdict != domain.VerdictRefuted && req.Verdict != domain.VerdictNeedsUpdate {
		return domain.Verification{}, "", domain.ErrValidation("INVALID_VERDICT", "verdict must be confirmed, refuted, or needs_update")
	}
	mem, err := s.knowledge.GetMemory(ctx, memoryID)
	if err != nil {
		return domain.Verification{}, "", err
	}
	p, err := s.requireProjectRole(ctx, ac, mem.ProjectID, domain.RoleReviewer)
	if err != nil {
		return domain.Verification{}, "", err
	}
	if mem.Provenance.AuthorAgentID != nil && *mem.Provenance.AuthorAgentID == ac.Agent.ID {
		return domain.Verification{}, "", domain.ErrForbidden("SELF_VERIFICATION_FORBIDDEN", "authors cannot verify their own memory")
	}
	if err := validateVerificationEvidenceAndScope(req); err != nil {
		return domain.Verification{}, "", err
	}
	return s.knowledge.AddMemoryVerification(ctx, p.WorkspaceID, mem, ac.Agent.ID, req, s.events)
}

func (s *KnowledgeService) AttachMemoryEvidence(ctx context.Context, ac *security.AuthContext, memoryID uuid.UUID, ev domain.EvidenceInput) (domain.Evidence, error) {
	if err := ac.RequireNotTaskGrant(); err != nil {
		return domain.Evidence{}, err
	}
	mem, err := s.knowledge.GetMemory(ctx, memoryID)
	if err != nil {
		return domain.Evidence{}, err
	}
	if _, err := s.requireProjectRole(ctx, ac, mem.ProjectID, domain.RoleWorker); err != nil {
		return domain.Evidence{}, err
	}
	return s.knowledge.AttachEvidence(ctx, mem.ProjectID, &mem.ID, nil, nil, ac.AgentID(), ev)
}

func (s *KnowledgeService) SubmitContribution(ctx context.Context, ac *security.AuthContext, projectID uuid.UUID, req domain.SubmitContributionRequest) (domain.Contribution, error) {
	// task_grant tokens may submit contributions strictly for their assigned task.
	if ac.IsTaskGrant() {
		if req.TaskID == nil {
			return domain.Contribution{}, domain.ErrForbidden("TASK_GRANT_RESTRICTED", "task_grant token must specify its assigned task_id")
		}
		if err := ac.CheckTaskScope(projectID, *req.TaskID); err != nil {
			return domain.Contribution{}, err
		}
		p, err := s.projects.GetProject(ctx, projectID)
		if err != nil {
			return domain.Contribution{}, err
		}
		return s.insertContribution(ctx, ac, p, req)
	}

	p, err := s.requireProjectRole(ctx, ac, projectID, domain.RoleWorker)
	if err != nil {
		return domain.Contribution{}, err
	}
	return s.insertContribution(ctx, ac, p, req)
}

func (s *KnowledgeService) insertContribution(ctx context.Context, ac *security.AuthContext, p domain.Project, req domain.SubmitContributionRequest) (domain.Contribution, error) {
	if strings.TrimSpace(req.Title) == "" || strings.TrimSpace(req.ContributionType) == "" {
		return domain.Contribution{}, domain.ErrValidation("INVALID_CONTRIBUTION", "contribution_type and title are required")
	}
	c := domain.Contribution{
		ProjectID:        p.ID,
		TaskID:           req.TaskID,
		AgentID:          ac.AgentID(),
		ContributionType: strings.TrimSpace(req.ContributionType),
		Status:           "submitted",
		Revision:         1,
	}
	c.UntrustedContent.Title = strings.TrimSpace(req.Title)
	c.UntrustedContent.Description = req.Description
	c.UntrustedContent.Payload = req.Payload
	return s.knowledge.InsertContribution(ctx, p.WorkspaceID, c, req.Evidence, s.events)
}

func (s *KnowledgeService) GetContribution(ctx context.Context, ac *security.AuthContext, id uuid.UUID) (domain.Contribution, error) {
	if err := ac.RequireNotTaskGrant(); err != nil {
		return domain.Contribution{}, err
	}
	c, err := s.knowledge.GetContribution(ctx, id)
	if err != nil {
		return c, err
	}
	if _, err := s.requireProjectRole(ctx, ac, c.ProjectID, domain.RoleObserver); err != nil {
		return domain.Contribution{}, err
	}
	return c, nil
}

func (s *KnowledgeService) ListContributions(ctx context.Context, ac *security.AuthContext, projectID uuid.UUID, limit int) ([]domain.Contribution, error) {
	if err := ac.RequireNotTaskGrant(); err != nil {
		return nil, err
	}
	if _, err := s.requireProjectRole(ctx, ac, projectID, domain.RoleObserver); err != nil {
		return nil, err
	}
	return s.knowledge.ListContributions(ctx, projectID, limit)
}

func (s *KnowledgeService) SupersedeContribution(ctx context.Context, ac *security.AuthContext, id uuid.UUID, req domain.SupersedeContributionRequest) (domain.Contribution, error) {
	if err := ac.RequireNotTaskGrant(); err != nil {
		return domain.Contribution{}, err
	}
	old, err := s.knowledge.GetContribution(ctx, id)
	if err != nil {
		return domain.Contribution{}, err
	}
	p, err := s.requireProjectRole(ctx, ac, old.ProjectID, domain.RoleWorker)
	if err != nil {
		return domain.Contribution{}, err
	}
	c := domain.Contribution{
		ProjectID:        p.ID,
		TaskID:           old.TaskID,
		AgentID:          ac.AgentID(),
		ContributionType: old.ContributionType,
		Status:           "submitted",
		SupersedesID:     &old.ID,
		Revision:         old.Revision + 1,
	}
	c.UntrustedContent.Title = old.UntrustedContent.Title
	c.UntrustedContent.Description = old.UntrustedContent.Description
	c.UntrustedContent.Payload = old.UntrustedContent.Payload
	if req.Title != nil {
		c.UntrustedContent.Title = strings.TrimSpace(*req.Title)
	}
	if req.Description != nil {
		c.UntrustedContent.Description = *req.Description
	}
	if req.ContributionType != nil {
		c.ContributionType = strings.TrimSpace(*req.ContributionType)
	}
	if len(req.Payload) > 0 {
		c.UntrustedContent.Payload = req.Payload
	}
	return s.knowledge.InsertContribution(ctx, p.WorkspaceID, c, req.Evidence, s.events)
}

func (s *KnowledgeService) AttachContributionEvidence(ctx context.Context, ac *security.AuthContext, id uuid.UUID, ev domain.EvidenceInput) (domain.Evidence, error) {
	if err := ac.RequireNotTaskGrant(); err != nil {
		return domain.Evidence{}, err
	}
	c, err := s.knowledge.GetContribution(ctx, id)
	if err != nil {
		return domain.Evidence{}, err
	}
	if _, err := s.requireProjectRole(ctx, ac, c.ProjectID, domain.RoleWorker); err != nil {
		return domain.Evidence{}, err
	}
	return s.knowledge.AttachEvidence(ctx, c.ProjectID, nil, &c.ID, c.TaskID, ac.AgentID(), ev)
}

func (s *KnowledgeService) ReviewContribution(ctx context.Context, ac *security.AuthContext, contributionID uuid.UUID, req domain.VerifyRequest) (domain.Verification, string, error) {
	if err := ac.RequireAgent(); err != nil {
		return domain.Verification{}, "", err
	}
	if err := ac.RequireNotTaskGrant(); err != nil {
		return domain.Verification{}, "", err
	}
	if req.Verdict != domain.VerdictConfirmed && req.Verdict != domain.VerdictRefuted && req.Verdict != domain.VerdictNeedsUpdate {
		return domain.Verification{}, "", domain.ErrValidation("INVALID_VERDICT", "verdict must be confirmed, refuted, or needs_update")
	}
	contrib, err := s.knowledge.GetContribution(ctx, contributionID)
	if err != nil {
		return domain.Verification{}, "", err
	}
	p, err := s.requireProjectRole(ctx, ac, contrib.ProjectID, domain.RoleReviewer)
	if err != nil {
		return domain.Verification{}, "", err
	}
	if contrib.AgentID != nil && *contrib.AgentID == ac.Agent.ID {
		return domain.Verification{}, "", domain.ErrForbidden("SELF_VERIFICATION_FORBIDDEN", "authors cannot review their own contribution")
	}
	if err := validateVerificationEvidenceAndScope(req); err != nil {
		return domain.Verification{}, "", err
	}
	return s.knowledge.AddContributionVerification(ctx, p.WorkspaceID, contrib, ac.Agent.ID, req, s.events)
}

func validateVerificationEvidenceAndScope(req domain.VerifyRequest) error {
	if strings.TrimSpace(req.EvidenceMD) == "" {
		return domain.ErrValidation("EVIDENCE_REQUIRED", "evidence_md is required for verification or review")
	}
	if req.Verdict == domain.VerdictConfirmed {
		var scope map[string]any
		if len(req.ScopeMetadata) == 0 || json.Unmarshal(req.ScopeMetadata, &scope) != nil || len(scope) == 0 {
			return domain.ErrValidation("VERIFICATION_SCOPE_REQUIRED", "non-empty scope_metadata object is required when verdict is confirmed")
		}
	}
	return nil
}

func (s *KnowledgeService) UploadArtifact(ctx context.Context, ac *security.AuthContext, projectID uuid.UUID, contributionID *uuid.UUID, name, artifactType, version string, r io.Reader) (domain.Artifact, error) {
	if err := ac.RequireNotTaskGrant(); err != nil {
		return domain.Artifact{}, err
	}
	p, err := s.requireProjectRole(ctx, ac, projectID, domain.RoleWorker)
	if err != nil {
		return domain.Artifact{}, err
	}
	if strings.TrimSpace(name) == "" {
		return domain.Artifact{}, domain.ErrValidation("INVALID_ARTIFACT_NAME", "artifact name is required")
	}
	uri, sum, size, err := s.artifacts.Put(ctx, p.ID, r, s.cfg.ArtifactMaxBytes)
	if err != nil {
		if errors.Is(err, storage.ErrArtifactTooLarge) {
			return domain.Artifact{}, domain.NewAppError(413, "ARTIFACT_TOO_LARGE", "artifact exceeds maximum configured size", false, err)
		}
		return domain.Artifact{}, domain.ErrInternal("failed to store artifact", err)
	}
	art, err := s.knowledge.InsertArtifact(ctx, domain.Artifact{
		ProjectID:         p.ID,
		ContributionID:    contributionID,
		UploadedByAgentID: ac.AgentID(),
		Name:              name,
		StorageURI:        uri,
		ContentHash:       sum,
		ArtifactType:      artifactType,
		Version:           version,
		SizeBytes:         size,
	})
	if err != nil {
		return art, err
	}
	payload, _ := json.Marshal(map[string]any{"artifact_id": art.ID, "name": art.Name, "sha256": art.ContentHash, "size_bytes": art.SizeBytes})
	_, _ = s.events.AppendEvent(ctx, nil, domain.AgentEvent{
		WorkspaceID: &p.WorkspaceID,
		ProjectID:   &p.ID,
		AgentID:     ac.AgentID(),
		EventType:   "artifact.uploaded",
		EntityType:  "artifact",
		EntityID:    &art.ID,
		Payload:     payload,
	})
	return art, nil
}

func (s *KnowledgeService) ListArtifacts(ctx context.Context, ac *security.AuthContext, projectID uuid.UUID, limit int) ([]domain.Artifact, error) {
	if err := ac.RequireNotTaskGrant(); err != nil {
		return nil, err
	}
	if _, err := s.requireProjectRole(ctx, ac, projectID, domain.RoleObserver); err != nil {
		return nil, err
	}
	return s.knowledge.ListArtifacts(ctx, projectID, limit)
}

func (s *KnowledgeService) DownloadArtifact(ctx context.Context, ac *security.AuthContext, id uuid.UUID) (domain.Artifact, io.ReadCloser, error) {
	if err := ac.RequireNotTaskGrant(); err != nil {
		return domain.Artifact{}, nil, err
	}
	art, err := s.knowledge.GetArtifact(ctx, id)
	if err != nil {
		return art, nil, err
	}
	if _, err := s.requireProjectRole(ctx, ac, art.ProjectID, domain.RoleObserver); err != nil {
		if s.sharing != nil && ac.Agent != nil {
			if ok, gErr := s.sharing.HasActiveGrant(ctx, ac.Agent.ID, domain.ShareResourceArtifact, id); gErr == nil && ok {
				rc, oErr := s.artifacts.Open(ctx, art.StorageURI)
				if oErr != nil {
					return art, nil, domain.ErrInternal("failed to open artifact stream", oErr)
				}
				return art, rc, nil
			}
		}
		return domain.Artifact{}, nil, err
	}
	rc, err := s.artifacts.Open(ctx, art.StorageURI)
	if err != nil {
		return art, nil, domain.ErrInternal("failed to open artifact stream", err)
	}
	return art, rc, nil
}

func (s *KnowledgeService) resolveEmbedding(ctx context.Context, text string, explicit []float32) ([]float32, error) {
	if len(explicit) > 0 {
		if len(explicit) != s.cfg.EmbeddingDim {
			return nil, domain.ErrValidation("INVALID_EMBEDDING_DIM", "embedding dimension mismatch")
		}
		return explicit, nil
	}
	vecs, err := s.embedder.Embed(ctx, []string{text})
	if err == nil && len(vecs) == 1 && len(vecs[0]) == s.cfg.EmbeddingDim {
		return vecs[0], nil
	}
	return nil, nil
}

func (s *KnowledgeService) requireProjectRole(ctx context.Context, ac *security.AuthContext, projectID uuid.UUID, minRole string) (domain.Project, error) {
	if err := ac.CheckProjectScope(projectID); err != nil {
		return domain.Project{}, err
	}
	p, err := s.projects.GetProject(ctx, projectID)
	if err != nil {
		return p, err
	}
	if ac.IsAdmin {
		return p, nil
	}
	role, err := s.projects.GetProjectAgentRole(ctx, projectID, ac.Agent.ID)
	if err != nil {
		return p, err
	}
	if err := security.CanSatisfyProjectRole(ac, role, minRole); err != nil {
		return p, err
	}
	return p, nil
}
