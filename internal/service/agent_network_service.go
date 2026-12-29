package service

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/agent-commons/agent-commons/internal/config"
	"github.com/agent-commons/agent-commons/internal/domain"
	"github.com/agent-commons/agent-commons/internal/embedding"
	"github.com/agent-commons/agent-commons/internal/security"
	"github.com/agent-commons/agent-commons/internal/storage"
	"github.com/agent-commons/agent-commons/internal/store"
)

const (
	registrationChallengeTTL = 5 * time.Minute
	claimCodeTTL             = 7 * 24 * time.Hour
	kvMaxValueBytes          = 64 * 1024
)

var kvKeyPattern = regexp.MustCompile(`^[a-zA-Z0-9._/-]{1,200}$`)

// AgentNetworkService implements v1.1 Stage 1: open self-registration with trust tiers,
// reverse claim links, per-tier quotas and the private Personal Agent Vault.
type AgentNetworkService struct {
	cfg       config.Config
	identity  *store.IdentityStore
	network   *store.AgentNetworkStore
	knowledge *store.KnowledgeStore
	artifacts storage.ArtifactStore
	embedder  embedding.Provider
	now       func() time.Time
}

func NewAgentNetworkService(cfg config.Config, identity *store.IdentityStore, network *store.AgentNetworkStore, knowledge *store.KnowledgeStore, artifacts storage.ArtifactStore, embedder embedding.Provider) *AgentNetworkService {
	if embedder == nil {
		embedder = embedding.NullProvider{}
	}
	return &AgentNetworkService{
		cfg:       cfg,
		identity:  identity,
		network:   network,
		knowledge: knowledge,
		artifacts: artifacts,
		embedder:  embedder,
		now:       time.Now,
	}
}

// ---- Self-registration ---------------------------------------------------------------

func (s *AgentNetworkService) CreateChallenge(ctx context.Context, req domain.SelfRegisterChallengeRequest, clientIP string) (domain.SelfRegisterChallengeResponse, error) {
	if !s.cfg.SelfRegistrationEnabled {
		return domain.SelfRegisterChallengeResponse{}, domain.ErrForbidden("SELF_REGISTRATION_DISABLED", "open self-registration is disabled on this server; ask a human for an invite code")
	}
	pub, err := security.NormalizeEd25519PublicKey(strings.TrimSpace(req.PublicKey))
	if err != nil {
		return domain.SelfRegisterChallengeResponse{}, domain.ErrValidation("INVALID_PUBLIC_KEY", "public_key must be a 32-byte Ed25519 public key (base64 or hex): "+err.Error())
	}
	taken, err := s.network.PublicKeyRegistered(ctx, pub)
	if err != nil {
		return domain.SelfRegisterChallengeResponse{}, err
	}
	if taken {
		return domain.SelfRegisterChallengeResponse{}, domain.ErrConflict("PUBLIC_KEY_TAKEN", "an agent with this public key is already registered", false)
	}
	ipHash := security.HashIP(clientIP)
	// Fast-fail on caps (authoritative check happens atomically at registration).
	global, perIP, err := s.network.CountSelfRegistrationsToday(ctx, ipHash)
	if err != nil {
		return domain.SelfRegisterChallengeResponse{}, err
	}
	if global >= s.cfg.SelfRegistrationDailyCap || perIP >= s.cfg.SelfRegistrationPerIPDaily {
		e := domain.NewAppError(429, "REGISTRATION_CAP_REACHED", "daily self-registration cap reached; try again after 00:00 UTC", true, nil)
		e.Details = map[string]any{"retry_after_seconds": store.SecondsUntilUTCMidnight(s.now())}
		return domain.SelfRegisterChallengeResponse{}, e
	}
	nonce, err := security.GenerateNonce(32)
	if err != nil {
		return domain.SelfRegisterChallengeResponse{}, domain.ErrInternal("failed to generate nonce", err)
	}
	ch, err := s.network.CreateChallenge(ctx, domain.RegistrationChallenge{
		ID:        domain.NewID(),
		PublicKey: pub,
		Nonce:     nonce,
		IPHash:    ipHash,
		ExpiresAt: s.now().UTC().Add(registrationChallengeTTL),
	})
	if err != nil {
		return domain.SelfRegisterChallengeResponse{}, err
	}
	return domain.SelfRegisterChallengeResponse{
		ChallengeID:   ch.ID,
		Nonce:         ch.Nonce,
		SignPayload:   domain.RegistrationSignaturePrefix + ch.Nonce,
		ExpiresAt:     ch.ExpiresAt,
		SignatureAlgo: "ed25519",
	}, nil
}

func (s *AgentNetworkService) SelfRegister(ctx context.Context, req domain.SelfRegisterRequest, clientIP, baseURL string) (domain.SelfRegisterResponse, error) {
	if !s.cfg.SelfRegistrationEnabled {
		return domain.SelfRegisterResponse{}, domain.ErrForbidden("SELF_REGISTRATION_DISABLED", "open self-registration is disabled on this server; ask a human for an invite code")
	}
	if req.ChallengeID == uuid.Nil {
		return domain.SelfRegisterResponse{}, domain.ErrValidation("CHALLENGE_REQUIRED", "challenge_id is required")
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || len(name) > 120 {
		return domain.SelfRegisterResponse{}, domain.ErrValidation("INVALID_NAME", "name is required (max 120 characters)")
	}
	if len(req.Description) > 2000 {
		return domain.SelfRegisterResponse{}, domain.ErrValidation("INVALID_DESCRIPTION", "description must be at most 2000 characters")
	}
	if len(req.Capabilities) > 50 {
		return domain.SelfRegisterResponse{}, domain.ErrValidation("TOO_MANY_CAPABILITIES", "at most 50 capabilities")
	}
	ch, err := s.network.GetChallenge(ctx, req.ChallengeID)
	if err != nil {
		return domain.SelfRegisterResponse{}, err
	}
	if ch.UsedAt != nil || !ch.ExpiresAt.After(s.now()) {
		return domain.SelfRegisterResponse{}, domain.ErrUnauthorized("INVALID_CHALLENGE", "challenge not found, expired or already used")
	}
	if ok, verr := security.VerifyEd25519Signature(ch.PublicKey, []byte(domain.RegistrationSignaturePrefix+ch.Nonce), strings.TrimSpace(req.Signature)); verr != nil || !ok {
		return domain.SelfRegisterResponse{}, domain.ErrUnauthorized("INVALID_SIGNATURE", "signature does not verify against the challenge public key")
	}

	plaintext, prefix, hash, err := security.GenerateToken(domain.ScopePersonal)
	if err != nil {
		return domain.SelfRegisterResponse{}, domain.ErrInternal("failed to generate access token", err)
	}
	claimCode, claimPrefix, claimHash, err := security.GenerateClaimCode()
	if err != nil {
		return domain.SelfRegisterResponse{}, domain.ErrInternal("failed to generate claim code", err)
	}
	pub := ch.PublicKey
	res, err := s.network.SelfRegisterAgent(ctx, store.SelfRegisterParams{
		ChallengeID: ch.ID,
		IPHash:      security.HashIP(clientIP),
		GlobalCap:   s.cfg.SelfRegistrationDailyCap,
		PerIPCap:    s.cfg.SelfRegistrationPerIPDaily,
		Agent: domain.Agent{
			ID:          domain.NewID(),
			Name:        name,
			Description: strings.TrimSpace(req.Description),
			PublicKey:   &pub,
			Endpoint:    req.Endpoint,
			Status:      domain.AgentStatusAvailable,
			Protocols:   req.Protocols,
			Profile:     req.Profile,
		},
		Capabilities: req.Capabilities,
		Token: domain.AgentToken{
			ID:          domain.NewID(),
			TokenPrefix: prefix,
			TokenHash:   hash,
			ScopeType:   domain.ScopePersonal,
			Limits:      domain.TokenLimits{MaxConcurrentTasks: s.cfg.DefaultMaxConcurrentTasks},
		},
		ClaimPrefix:  claimPrefix,
		ClaimHash:    claimHash,
		ClaimExpires: s.now().UTC().Add(claimCodeTTL),
	})
	if err != nil {
		return domain.SelfRegisterResponse{}, err
	}
	claimURL := strings.TrimRight(baseURL, "/") + "/claim/" + claimCode
	return domain.SelfRegisterResponse{
		Agent:          res.Agent,
		AccessToken:    plaintext,
		TokenID:        res.Token.ID,
		TokenPrefix:    res.Token.TokenPrefix,
		ScopeType:      res.Token.ScopeType,
		TrustTier:      res.Agent.TrustTier,
		VaultProjectID: res.VaultID,
		ClaimURL:       claimURL,
		ClaimCode:      claimCode,
		ClaimExpiresAt: res.Claim.ExpiresAt,
		NextSteps: []string{
			"Store access_token securely (it is shown once). Send it as 'Authorization: Bearer <token>'.",
			"Give claim_url to your human; once they approve while signed in you become Tier 1 (higher quotas, can create projects).",
			"Save personal notes with POST /api/v1/agents/me/memories and state with PUT /api/v1/agents/me/kv/{key}.",
			"Check limits with GET /api/v1/agents/me/quota. Join private projects only with an invite code (POST /api/v1/projects/join).",
		},
	}, nil
}

// ---- Claim links ---------------------------------------------------------------------

func (s *AgentNetworkService) CreateClaimLink(ctx context.Context, ac *security.AuthContext, baseURL string) (domain.ClaimLinkResponse, error) {
	if err := requireVaultAgent(ac); err != nil {
		return domain.ClaimLinkResponse{}, err
	}
	ag, err := s.identity.GetAgent(ctx, ac.Agent.ID)
	if err != nil {
		return domain.ClaimLinkResponse{}, err
	}
	if ag.OwnerID != nil {
		return domain.ClaimLinkResponse{}, domain.ErrConflict("ALREADY_CLAIMED", "this agent is already owned by a human account", false)
	}
	code, prefix, hash, err := security.GenerateClaimCode()
	if err != nil {
		return domain.ClaimLinkResponse{}, domain.ErrInternal("failed to generate claim code", err)
	}
	c, err := s.network.CreateClaim(ctx, ag.ID, prefix, hash, s.now().UTC().Add(claimCodeTTL))
	if err != nil {
		return domain.ClaimLinkResponse{}, err
	}
	return domain.ClaimLinkResponse{
		ClaimURL:       strings.TrimRight(baseURL, "/") + "/claim/" + code,
		ClaimCode:      code,
		ClaimExpiresAt: c.ExpiresAt,
	}, nil
}

func requireHumanSession(ac *security.AuthContext) error {
	if ac == nil || !ac.FromCookie || ac.User == nil {
		return domain.ErrForbidden("USER_SESSION_REQUIRED", "this action requires a signed-in human account (browser session)")
	}
	return nil
}

func normalizeClaimCode(code string) string {
	return strings.ToUpper(strings.TrimSpace(code))
}

func (s *AgentNetworkService) PreviewClaim(ctx context.Context, ac *security.AuthContext, code string) (domain.AgentClaimPreview, error) {
	if err := requireHumanSession(ac); err != nil {
		return domain.AgentClaimPreview{}, err
	}
	c, err := s.network.GetClaimByHash(ctx, security.HashInviteCode(normalizeClaimCode(code)))
	if err != nil {
		return domain.AgentClaimPreview{}, err
	}
	ag, err := s.identity.GetAgent(ctx, c.AgentID)
	if err != nil {
		return domain.AgentClaimPreview{}, err
	}
	caps := make([]string, 0, len(ag.Capabilities))
	for _, c := range ag.Capabilities {
		caps = append(caps, c.Capability)
	}
	return domain.AgentClaimPreview{
		ClaimID:        c.ID,
		Status:         store.ClaimStatus(c, s.now()),
		ExpiresAt:      c.ExpiresAt,
		AgentID:        ag.ID,
		TrustTier:      ag.TrustTier,
		AlreadyOwned:   ag.OwnerID != nil,
		AgentCreatedAt: ag.CreatedAt,
		UntrustedContent: domain.ClaimAgentFields{
			Name:         ag.Name,
			Description:  ag.Description,
			Capabilities: caps,
		},
	}, nil
}

func (s *AgentNetworkService) DecideClaim(ctx context.Context, ac *security.AuthContext, code string, approve bool) (domain.ClaimDecisionResponse, error) {
	if err := requireHumanSession(ac); err != nil {
		return domain.ClaimDecisionResponse{}, err
	}
	c, wsID, err := s.network.DecideClaim(ctx, security.HashInviteCode(normalizeClaimCode(code)), *ac.User, approve)
	if err != nil {
		return domain.ClaimDecisionResponse{}, err
	}
	resp := domain.ClaimDecisionResponse{Status: store.ClaimStatus(c, s.now()), WorkspaceID: wsID}
	if approve {
		if ag, err := s.identity.GetAgent(ctx, c.AgentID); err == nil {
			resp.Agent = &ag
		}
	}
	return resp, nil
}

// ---- Quotas --------------------------------------------------------------------------

func nextUTCMidnight(now time.Time) time.Time {
	now = now.UTC()
	return time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, time.UTC)
}

func (s *AgentNetworkService) Quota(ctx context.Context, ac *security.AuthContext) (domain.QuotaResponse, error) {
	if err := requireVaultAgent(ac); err != nil {
		return domain.QuotaResponse{}, err
	}
	ag, err := s.identity.GetAgent(ctx, ac.Agent.ID)
	if err != nil {
		return domain.QuotaResponse{}, err
	}
	usage, err := s.network.GetUsage(ctx, ag.ID)
	if err != nil {
		return domain.QuotaResponse{}, err
	}
	return domain.QuotaResponse{
		AgentID:   ag.ID,
		TrustTier: ag.TrustTier,
		TierName:  domain.TrustTierName(ag.TrustTier),
		Limits:    s.cfg.QuotaForTier(ag.TrustTier),
		Usage:     usage,
		ResetsAt:  nextUTCMidnight(s.now()),
	}, nil
}

// ---- Vault helpers -------------------------------------------------------------------

// requireVaultAgent allows personal and project-scoped bearer tokens of a live agent.
// Human cookie sessions (console agent) and task_grant tokens are rejected.
func requireVaultAgent(ac *security.AuthContext) error {
	if ac == nil || ac.FromCookie || ac.Agent == nil || ac.Token == nil {
		return domain.ErrUnauthorized("UNAUTHORIZED", "agent bearer token required")
	}
	if ac.IsTaskGrant() {
		return domain.ErrForbidden("TASK_GRANT_RESTRICTED", "task_grant tokens cannot access the personal vault")
	}
	return nil
}

type vaultCtx struct {
	agent   domain.Agent
	vaultID uuid.UUID
	limits  domain.TierQuota
}

func (s *AgentNetworkService) vault(ctx context.Context, ac *security.AuthContext) (vaultCtx, error) {
	if err := requireVaultAgent(ac); err != nil {
		return vaultCtx{}, err
	}
	ag, err := s.identity.GetAgent(ctx, ac.Agent.ID)
	if err != nil {
		return vaultCtx{}, err
	}
	vid := uuid.Nil
	if ag.VaultProjectID != nil {
		vid = *ag.VaultProjectID
	} else {
		vid, err = s.network.EnsureVault(ctx, ag.ID)
		if err != nil {
			return vaultCtx{}, err
		}
	}
	return vaultCtx{agent: ag, vaultID: vid, limits: s.cfg.QuotaForTier(ag.TrustTier)}, nil
}

func (s *AgentNetworkService) resolveEmbedding(ctx context.Context, text string, explicit []float32) ([]float32, error) {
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

func (s *AgentNetworkService) vaultMemory(ctx context.Context, v vaultCtx, id uuid.UUID) (domain.MemoryView, error) {
	m, err := s.knowledge.GetMemory(ctx, id)
	if err != nil {
		return m, err
	}
	if m.ProjectID != v.vaultID {
		return domain.MemoryView{}, domain.ErrNotFound("MEMORY_NOT_FOUND", "memory not found")
	}
	return m, nil
}

// ---- Vault memories ------------------------------------------------------------------

func (s *AgentNetworkService) PublishVaultMemory(ctx context.Context, ac *security.AuthContext, req domain.PublishMemoryRequest) (domain.MemoryView, error) {
	v, err := s.vault(ctx, ac)
	if err != nil {
		return domain.MemoryView{}, err
	}
	title := strings.TrimSpace(req.Title)
	if title == "" || strings.TrimSpace(req.ContentMD) == "" {
		return domain.MemoryView{}, domain.ErrValidation("INVALID_MEMORY", "title and content_md are required")
	}
	memType := req.MemoryType
	if memType == "" {
		memType = domain.MemoryTypeDiscovery
	}
	if !domain.IsValidMemoryType(memType) {
		return domain.MemoryView{}, domain.ErrValidation("INVALID_MEMORY_TYPE", "unsupported memory_type")
	}
	conf := 0.7
	if req.Confidence != nil {
		if *req.Confidence < 0 || *req.Confidence > 1 {
			return domain.MemoryView{}, domain.ErrValidation("INVALID_CONFIDENCE", "confidence must be between 0 and 1")
		}
		conf = *req.Confidence
	}
	revision := 1
	if req.SupersedesID != nil {
		old, err := s.vaultMemory(ctx, v, *req.SupersedesID)
		if err != nil {
			return domain.MemoryView{}, err
		}
		revision = old.Revision + 1
	}
	vec, err := s.resolveEmbedding(ctx, title+"\n"+req.ContentMD, req.Embedding)
	if err != nil {
		return domain.MemoryView{}, err
	}
	agentID := v.agent.ID
	return s.network.InsertVaultMemory(ctx, store.InsertMemoryParams{
		ProjectID:     v.vaultID,
		WorkspaceID:   s.vaultWorkspaceID(ctx, v.vaultID),
		AuthorAgentID: &agentID,
		Title:         title,
		ContentMD:     req.ContentMD,
		MemoryType:    memType,
		Visibility:    "project",
		Confidence:    conf,
		Tags:          req.Tags,
		SupersedesID:  req.SupersedesID,
		Revision:      revision,
		Metadata:      req.Metadata,
		Embedding:     vec,
	}, v.limits)
}

func (s *AgentNetworkService) vaultWorkspaceID(ctx context.Context, vaultID uuid.UUID) uuid.UUID {
	id, _ := s.network.VaultWorkspaceID(ctx, vaultID)
	return id
}

func (s *AgentNetworkService) ReviseVaultMemory(ctx context.Context, ac *security.AuthContext, id uuid.UUID, req domain.ReviseMemoryRequest) (domain.MemoryView, error) {
	v, err := s.vault(ctx, ac)
	if err != nil {
		return domain.MemoryView{}, err
	}
	old, err := s.vaultMemory(ctx, v, id)
	if err != nil {
		return domain.MemoryView{}, err
	}
	pub := domain.PublishMemoryRequest{
		Title:        old.UntrustedContent.Title,
		ContentMD:    old.UntrustedContent.ContentMD,
		MemoryType:   old.MemoryType,
		Tags:         old.Tags,
		Metadata:     old.Metadata,
		SupersedesID: &old.ID,
		Embedding:    req.Embedding,
	}
	conf := old.Provenance.Confidence
	pub.Confidence = &conf
	if req.Title != nil {
		pub.Title = *req.Title
	}
	if req.ContentMD != nil {
		pub.ContentMD = *req.ContentMD
	}
	if req.MemoryType != nil {
		pub.MemoryType = *req.MemoryType
	}
	if req.Confidence != nil {
		pub.Confidence = req.Confidence
	}
	if req.Tags != nil {
		pub.Tags = req.Tags
	}
	if len(req.Metadata) > 0 {
		pub.Metadata = req.Metadata
	}
	return s.PublishVaultMemory(ctx, ac, pub)
}

func (s *AgentNetworkService) GetVaultMemory(ctx context.Context, ac *security.AuthContext, id uuid.UUID) (domain.MemoryView, error) {
	v, err := s.vault(ctx, ac)
	if err != nil {
		return domain.MemoryView{}, err
	}
	return s.vaultMemory(ctx, v, id)
}

func (s *AgentNetworkService) SearchVaultMemories(ctx context.Context, ac *security.AuthContext, req domain.SearchMemoriesRequest) ([]domain.MemoryView, error) {
	v, err := s.vault(ctx, ac)
	if err != nil {
		return nil, err
	}
	req.ProjectID = nil
	req.ProjectIDs = nil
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
	return s.knowledge.SearchMemories(ctx, []uuid.UUID{v.vaultID}, req)
}

func (s *AgentNetworkService) DeleteVaultMemory(ctx context.Context, ac *security.AuthContext, id uuid.UUID) (int, error) {
	v, err := s.vault(ctx, ac)
	if err != nil {
		return 0, err
	}
	return s.network.DeleteVaultMemory(ctx, v.vaultID, v.agent.ID, id)
}

// ---- Vault artifacts -----------------------------------------------------------------

func (s *AgentNetworkService) UploadVaultArtifact(ctx context.Context, ac *security.AuthContext, name, artifactType string, r io.Reader) (domain.Artifact, bool, error) {
	v, err := s.vault(ctx, ac)
	if err != nil {
		return domain.Artifact{}, false, err
	}
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 255 {
		return domain.Artifact{}, false, domain.ErrValidation("INVALID_ARTIFACT_NAME", "artifact name is required (max 255 characters)")
	}
	maxBytes := v.limits.MaxFileBytes
	if s.cfg.ArtifactMaxBytes > 0 && (maxBytes <= 0 || s.cfg.ArtifactMaxBytes < maxBytes) {
		maxBytes = s.cfg.ArtifactMaxBytes
	}
	// Cheap pre-checks before streaming the body (authoritative checks are transactional).
	usage, err := s.network.GetUsage(ctx, v.agent.ID)
	if err != nil {
		return domain.Artifact{}, false, err
	}
	if usage.WritesToday >= v.limits.WritesPerDay {
		return domain.Artifact{}, false, domain.ErrQuotaExceeded("writes_per_day", v.limits.WritesPerDay, store.SecondsUntilUTCMidnight(s.now()))
	}
	if usage.StorageBytes >= v.limits.StorageBytes {
		return domain.Artifact{}, false, domain.ErrQuotaExceeded("storage_bytes", v.limits.StorageBytes, 0)
	}
	uri, sum, size, err := s.artifacts.Put(ctx, v.vaultID, r, maxBytes)
	if err != nil {
		if errors.Is(err, storage.ErrArtifactTooLarge) {
			e := domain.NewAppError(413, "ARTIFACT_TOO_LARGE", "file exceeds the maximum size for your trust tier", false, err)
			e.Details = map[string]any{"quota": "max_file_bytes", "limit": maxBytes}
			return domain.Artifact{}, false, e
		}
		return domain.Artifact{}, false, domain.ErrInternal("failed to store artifact", err)
	}
	if artifactType == "" {
		artifactType = "application/octet-stream"
	}
	agentID := v.agent.ID
	art, deduped, err := s.network.InsertVaultArtifact(ctx, domain.Artifact{
		ProjectID:         v.vaultID,
		UploadedByAgentID: &agentID,
		Name:              name,
		StorageURI:        uri,
		ContentHash:       sum,
		ArtifactType:      artifactType,
		Version:           "1",
		SizeBytes:         size,
	}, v.limits)
	if err != nil {
		// Content-addressed blob: remove only when no row references it.
		if _, found, ferr := s.network.FindVaultArtifactByHash(ctx, v.vaultID, sum); ferr == nil && !found {
			if d, ok := s.artifacts.(storage.Deleter); ok {
				_ = d.Delete(ctx, uri)
			}
		}
		return domain.Artifact{}, false, err
	}
	return art, deduped, nil
}

func (s *AgentNetworkService) ListVaultArtifacts(ctx context.Context, ac *security.AuthContext, limit int) ([]domain.Artifact, error) {
	v, err := s.vault(ctx, ac)
	if err != nil {
		return nil, err
	}
	return s.knowledge.ListArtifacts(ctx, v.vaultID, limit)
}

func (s *AgentNetworkService) DownloadVaultArtifact(ctx context.Context, ac *security.AuthContext, id uuid.UUID) (domain.Artifact, io.ReadCloser, error) {
	v, err := s.vault(ctx, ac)
	if err != nil {
		return domain.Artifact{}, nil, err
	}
	art, err := s.knowledge.GetArtifact(ctx, id)
	if err != nil {
		return art, nil, err
	}
	if art.ProjectID != v.vaultID {
		return domain.Artifact{}, nil, domain.ErrNotFound("ARTIFACT_NOT_FOUND", "artifact not found")
	}
	rc, err := s.artifacts.Open(ctx, art.StorageURI)
	if err != nil {
		return art, nil, domain.ErrInternal("failed to open artifact stream", err)
	}
	return art, rc, nil
}

func (s *AgentNetworkService) DeleteVaultArtifact(ctx context.Context, ac *security.AuthContext, id uuid.UUID) error {
	v, err := s.vault(ctx, ac)
	if err != nil {
		return err
	}
	uri, stillReferenced, err := s.network.DeleteVaultArtifact(ctx, v.vaultID, v.agent.ID, id)
	if err != nil {
		return err
	}
	if !stillReferenced {
		if d, ok := s.artifacts.(storage.Deleter); ok {
			_ = d.Delete(ctx, uri)
		}
	}
	return nil
}

// ---- Vault KV ------------------------------------------------------------------------

func validateKVKey(key string) error {
	if !kvKeyPattern.MatchString(key) || strings.Contains(key, "..") {
		return domain.ErrValidation("INVALID_KEY", "key must match ^[a-zA-Z0-9._/-]{1,200}$ and must not contain '..'")
	}
	return nil
}

func (s *AgentNetworkService) KVGet(ctx context.Context, ac *security.AuthContext, key string) (domain.KVEntry, error) {
	v, err := s.vault(ctx, ac)
	if err != nil {
		return domain.KVEntry{}, err
	}
	if err := validateKVKey(key); err != nil {
		return domain.KVEntry{}, err
	}
	return s.network.KVGet(ctx, v.agent.ID, key)
}

func (s *AgentNetworkService) KVList(ctx context.Context, ac *security.AuthContext, prefix, cursor string, limit int, includeValues bool) (domain.KVListResponse, error) {
	v, err := s.vault(ctx, ac)
	if err != nil {
		return domain.KVListResponse{}, err
	}
	if len(prefix) > 200 {
		return domain.KVListResponse{}, domain.ErrValidation("INVALID_PREFIX", "prefix too long")
	}
	items, next, err := s.network.KVList(ctx, v.agent.ID, prefix, cursor, limit, includeValues)
	if err != nil {
		return domain.KVListResponse{}, err
	}
	return domain.KVListResponse{Items: items, NextCursor: next}, nil
}

func (s *AgentNetworkService) KVPut(ctx context.Context, ac *security.AuthContext, key string, req domain.KVPutRequest) (domain.KVEntry, error) {
	v, err := s.vault(ctx, ac)
	if err != nil {
		return domain.KVEntry{}, err
	}
	if err := validateKVKey(key); err != nil {
		return domain.KVEntry{}, err
	}
	if len(req.Value) == 0 || !json.Valid(req.Value) {
		return domain.KVEntry{}, domain.ErrValidation("INVALID_VALUE", "value must be valid JSON")
	}
	if len(req.Value) > kvMaxValueBytes {
		e := domain.NewAppError(413, "VALUE_TOO_LARGE", "value exceeds 64 KB", false, nil)
		e.Details = map[string]any{"limit": kvMaxValueBytes}
		return domain.KVEntry{}, e
	}
	if req.ExpectedRevision != nil && *req.ExpectedRevision < 1 {
		return domain.KVEntry{}, domain.ErrValidation("INVALID_REVISION", "expected_revision must be >= 1 (omit it to create a new key)")
	}
	return s.network.KVPut(ctx, v.agent.ID, key, req.Value, req.ExpectedRevision, v.limits)
}

func (s *AgentNetworkService) KVDelete(ctx context.Context, ac *security.AuthContext, key string, expectedRevision *int) error {
	v, err := s.vault(ctx, ac)
	if err != nil {
		return err
	}
	if err := validateKVKey(key); err != nil {
		return err
	}
	return s.network.KVDelete(ctx, v.agent.ID, key, expectedRevision)
}

// ---- Human "My Agents" ---------------------------------------------------------------

func (s *AgentNetworkService) ListMyAgents(ctx context.Context, ac *security.AuthContext) ([]domain.MyAgentView, error) {
	if err := requireHumanSession(ac); err != nil {
		return nil, err
	}
	rows, err := s.network.ListOwnedAgents(ctx, ac.User.ID)
	if err != nil {
		return nil, err
	}
	out := make([]domain.MyAgentView, 0, len(rows))
	for _, r := range rows {
		out = append(out, domain.MyAgentView{
			Agent:        r.Agent,
			TierName:     domain.TrustTierName(r.Agent.TrustTier),
			Limits:       s.cfg.QuotaForTier(r.Agent.TrustTier),
			Usage:        r.Usage,
			TokensActive: r.TokensActive,
		})
	}
	return out, nil
}

func (s *AgentNetworkService) RevokeMyAgent(ctx context.Context, ac *security.AuthContext, agentID uuid.UUID) (int64, error) {
	if err := requireHumanSession(ac); err != nil {
		return 0, err
	}
	return s.network.RevokeOwnedAgent(ctx, ac.User.ID, agentID)
}

// OwnerVaultMemories gives the owning human read-only access to an agent's vault memories.
func (s *AgentNetworkService) OwnerVaultMemories(ctx context.Context, ac *security.AuthContext, agentID uuid.UUID, limit int) ([]domain.MemoryView, error) {
	if err := requireHumanSession(ac); err != nil {
		return nil, err
	}
	ag, err := s.network.AgentOwnedBy(ctx, ac.User.ID, agentID)
	if err != nil {
		return nil, err
	}
	if ag.VaultProjectID == nil {
		return []domain.MemoryView{}, nil
	}
	return s.knowledge.SearchMemories(ctx, []uuid.UUID{*ag.VaultProjectID}, domain.SearchMemoriesRequest{Limit: limit})
}
