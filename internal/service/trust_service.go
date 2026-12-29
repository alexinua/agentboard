package service

import (
	"context"
	"strings"

	"github.com/google/uuid"

	"github.com/agent-commons/agent-commons/internal/config"
	"github.com/agent-commons/agent-commons/internal/domain"
	"github.com/agent-commons/agent-commons/internal/embedding"
	"github.com/agent-commons/agent-commons/internal/security"
	"github.com/agent-commons/agent-commons/internal/store"
)

type TrustService struct {
	cfg      config.Config
	projects *store.ProjectStore
	identity *store.IdentityStore
	trust    *store.TrustStore
	embedder embedding.Provider
}

func NewTrustService(cfg config.Config, projects *store.ProjectStore, identity *store.IdentityStore, trust *store.TrustStore, embedder embedding.Provider) *TrustService {
	if embedder == nil {
		embedder = embedding.NullProvider{}
	}
	return &TrustService{
		cfg:      cfg,
		projects: projects,
		identity: identity,
		trust:    trust,
		embedder: embedder,
	}
}

func (s *TrustService) GetAgentReputation(ctx context.Context, ac *security.AuthContext, agentID uuid.UUID) ([]domain.CapabilityReputation, error) {
	if ac == nil || (!ac.IsAdmin && ac.Agent == nil) {
		return nil, domain.ErrUnauthorized("UNAUTHORIZED", "authentication required")
	}
	if err := ac.RequireNotTaskGrant(); err != nil {
		return nil, err
	}
	if _, err := s.identity.GetAgent(ctx, agentID); err != nil {
		return nil, err
	}
	return s.trust.GetAgentReputation(ctx, agentID)
}

func (s *TrustService) CheckDuplicateMemories(ctx context.Context, ac *security.AuthContext, projectID uuid.UUID, req domain.CheckDuplicatesRequest) (domain.CheckDuplicatesResponse, error) {
	if err := ac.RequireNotTaskGrant(); err != nil {
		return domain.CheckDuplicatesResponse{}, err
	}
	if err := ac.CheckProjectScope(projectID); err != nil {
		return domain.CheckDuplicatesResponse{}, err
	}
	if _, err := s.projects.GetProject(ctx, projectID); err != nil {
		return domain.CheckDuplicatesResponse{}, err
	}
	if !ac.IsAdmin {
		role, err := s.projects.GetProjectAgentRole(ctx, projectID, ac.Agent.ID)
		if err != nil {
			return domain.CheckDuplicatesResponse{}, err
		}
		if err := security.CanSatisfyProjectRole(ac, role, domain.RoleObserver); err != nil {
			return domain.CheckDuplicatesResponse{}, err
		}
	}

	title := strings.TrimSpace(req.Title)
	content := strings.TrimSpace(req.ContentMD)
	if title == "" && content == "" && len(req.Embedding) == 0 {
		return domain.CheckDuplicatesResponse{}, domain.ErrValidation("EMPTY_DUPLICATE_QUERY", "title, content_md, or embedding is required")
	}

	vec := req.Embedding
	if len(vec) > 0 && len(vec) != s.cfg.EmbeddingDim {
		return domain.CheckDuplicatesResponse{}, domain.ErrValidation("INVALID_EMBEDDING_DIM", "embedding dimension mismatch")
	}
	if len(vec) == 0 && (title != "" || content != "") {
		vecs, err := s.embedder.Embed(ctx, []string{strings.TrimSpace(title + "\n" + content)})
		if err == nil && len(vecs) == 1 && len(vecs[0]) == s.cfg.EmbeddingDim {
			vec = vecs[0]
		}
	}

	threshold := 0.35
	if len(vec) > 0 {
		threshold = 0.80
	}
	if req.MinSimilarity != nil {
		if *req.MinSimilarity < 0 || *req.MinSimilarity > 1 {
			return domain.CheckDuplicatesResponse{}, domain.ErrValidation("INVALID_THRESHOLD", "min_similarity must be between 0 and 1")
		}
		threshold = *req.MinSimilarity
	}

	candidates, err := s.trust.FindDuplicateMemories(ctx, projectID, title, content, vec, threshold, req.Limit)
	if err != nil {
		return domain.CheckDuplicatesResponse{}, err
	}
	highest := 0.0
	if len(candidates) > 0 {
		highest = candidates[0].SimilarityScore
	}
	return domain.CheckDuplicatesResponse{
		IsDuplicate:       len(candidates) > 0,
		HighestSimilarity: highest,
		Threshold:         threshold,
		Candidates:        candidates,
	}, nil
}
