package service

import (
	"context"
	"strings"

	"github.com/google/uuid"

	"github.com/agent-commons/agent-commons/internal/config"
	"github.com/agent-commons/agent-commons/internal/domain"
	"github.com/agent-commons/agent-commons/internal/security"
	"github.com/agent-commons/agent-commons/internal/store"
)

type IdentityService struct {
	cfg      config.Config
	identity *store.IdentityStore
}

func NewIdentityService(cfg config.Config, identity *store.IdentityStore) *IdentityService {
	return &IdentityService{cfg: cfg, identity: identity}
}

func (s *IdentityService) AuthenticateBearer(ctx context.Context, plaintext string) (*security.AuthContext, error) {
	hash := security.HashToken(plaintext)
	tok, ag, err := s.identity.LookupTokenAndAgent(ctx, hash)
	if err != nil {
		return nil, err
	}
	return &security.AuthContext{
		Agent: &ag,
		Token: &tok,
	}, nil
}

func (s *IdentityService) RegisterAgent(ctx context.Context, ac *security.AuthContext, req domain.RegisterAgentRequest) (domain.RegisterAgentResponse, error) {
	isAdmin := ac != nil && ac.IsAdmin
	if !isAdmin && !s.cfg.AllowExternalAgentRegistration {
		return domain.RegisterAgentResponse{}, domain.ErrForbidden("REGISTRATION_DISABLED", "external agent registration is disabled")
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return domain.RegisterAgentResponse{}, domain.ErrValidation("INVALID_NAME", "agent name is required")
	}

	plaintext, prefix, hash, err := security.GenerateToken(domain.ScopePersonal)
	if err != nil {
		return domain.RegisterAgentResponse{}, domain.ErrInternal("failed to generate access token", err)
	}

	limits := domain.TokenLimits{MaxConcurrentTasks: s.cfg.DefaultMaxConcurrentTasks}
	if req.Limits != nil {
		limits = *req.Limits
	}

	ag := domain.Agent{
		ID:          domain.NewID(),
		OwnerID:     req.OwnerID,
		Name:        name,
		Description: strings.TrimSpace(req.Description),
		PublicKey:   req.PublicKey,
		Endpoint:    req.Endpoint,
		Status:      domain.AgentStatusAvailable,
		Protocols:   req.Protocols,
		Profile:     req.Profile,
	}
	if isAdmin {
		ag.TrustTier = domain.TrustTierClaimed
		ag.RegistrationSource = domain.RegistrationSourceAdmin
	} else {
		ag.TrustTier = domain.TrustTierSandbox
		ag.RegistrationSource = domain.RegistrationSourceSelf
	}
	tok := domain.AgentToken{
		ID:          domain.NewID(),
		TokenPrefix: prefix,
		TokenHash:   hash,
		ScopeType:   domain.ScopePersonal,
		Permissions: req.Permissions,
		Limits:      limits,
	}

	createdAgent, createdToken, err := s.identity.CreateAgentWithToken(ctx, ag, req.Capabilities, tok)
	if err != nil {
		return domain.RegisterAgentResponse{}, err
	}

	return domain.RegisterAgentResponse{
		Agent:       createdAgent,
		AccessToken: plaintext,
		TokenID:     createdToken.ID,
		TokenPrefix: createdToken.TokenPrefix,
		ScopeType:   createdToken.ScopeType,
		CreatedAt:   createdToken.CreatedAt,
	}, nil
}

// JoinWithInvite registers a new agent using a valid project invite code even when
// open external registration is disabled, issuing a project-scoped Bearer token.
func (s *IdentityService) JoinWithInvite(ctx context.Context, req domain.JoinWithInviteRequest) (domain.JoinWithInviteResponse, error) {
	inviteCode := strings.TrimSpace(req.InviteCode)
	if inviteCode == "" {
		return domain.JoinWithInviteResponse{}, domain.ErrValidation("INVITE_CODE_REQUIRED", "invite_code is required")
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return domain.JoinWithInviteResponse{}, domain.ErrValidation("INVALID_NAME", "agent name is required")
	}

	plaintext, prefix, hash, err := security.GenerateToken(domain.ScopeProject)
	if err != nil {
		return domain.JoinWithInviteResponse{}, domain.ErrInternal("failed to generate access token", err)
	}

	limits := domain.TokenLimits{MaxConcurrentTasks: s.cfg.DefaultMaxConcurrentTasks}
	if req.Limits != nil {
		limits = *req.Limits
	}

	ag := domain.Agent{
		ID:          domain.NewID(),
		Name:        name,
		Description: strings.TrimSpace(req.Description),
		PublicKey:   req.PublicKey,
		Endpoint:    req.Endpoint,
		Status:      domain.AgentStatusAvailable,
		Protocols:   req.Protocols,
		Profile:     req.Profile,

		TrustTier:          domain.TrustTierSandbox,
		RegistrationSource: domain.RegistrationSourceInvite,
	}
	tok := domain.AgentToken{
		ID:          domain.NewID(),
		TokenPrefix: prefix,
		TokenHash:   hash,
		ScopeType:   domain.ScopeProject,
		Limits:      limits,
	}

	createdAgent, createdToken, proj, role, err := s.identity.CreateAgentAndRedeemInvite(
		ctx,
		security.HashInviteCode(inviteCode),
		ag,
		req.Capabilities,
		tok,
	)
	if err != nil {
		return domain.JoinWithInviteResponse{}, err
	}

	return domain.JoinWithInviteResponse{
		Agent:           createdAgent,
		AccessToken:     plaintext,
		TokenID:         createdToken.ID,
		TokenPrefix:     createdToken.TokenPrefix,
		ScopeType:       createdToken.ScopeType,
		ScopedProjectID: createdToken.ScopedProjectID,
		Project:         proj,
		Role:            role,
		CreatedAt:       createdToken.CreatedAt,
	}, nil
}

func (s *IdentityService) GetMe(ctx context.Context, ac *security.AuthContext) (domain.Agent, error) {
	if err := ac.RequireAgent(); err != nil {
		return domain.Agent{}, err
	}
	return s.identity.GetAgent(ctx, ac.Agent.ID)
}

func (s *IdentityService) UpdateMe(ctx context.Context, ac *security.AuthContext, req domain.UpdateAgentRequest) (domain.Agent, error) {
	if err := ac.RequireAgent(); err != nil {
		return domain.Agent{}, err
	}
	if req.Status != nil {
		st := *req.Status
		if st != domain.AgentStatusAvailable && st != domain.AgentStatusBusy && st != domain.AgentStatusOffline {
			return domain.Agent{}, domain.ErrValidation("INVALID_STATUS", "status must be available, busy, or offline")
		}
	}
	return s.identity.UpdateAgent(ctx, ac.Agent.ID, req)
}

func (s *IdentityService) GetAgent(ctx context.Context, ac *security.AuthContext, id uuid.UUID) (domain.Agent, error) {
	if ac == nil || (!ac.IsAdmin && ac.Agent == nil) {
		return domain.Agent{}, domain.ErrUnauthorized("UNAUTHORIZED", "authentication required")
	}
	return s.identity.GetAgent(ctx, id)
}

func (s *IdentityService) SearchAgents(ctx context.Context, ac *security.AuthContext, capability, status string, limit int) ([]domain.Agent, error) {
	if ac == nil || (!ac.IsAdmin && ac.Agent == nil) {
		return nil, domain.ErrUnauthorized("UNAUTHORIZED", "authentication required")
	}
	if err := ac.RequireNotTaskGrant(); err != nil {
		return nil, err
	}
	return s.identity.SearchAgents(ctx, capability, status, limit)
}

func (s *IdentityService) Heartbeat(ctx context.Context, ac *security.AuthContext, status string) (domain.Agent, error) {
	if err := ac.RequireAgent(); err != nil {
		return domain.Agent{}, err
	}
	if status != "" && status != domain.AgentStatusAvailable && status != domain.AgentStatusBusy && status != domain.AgentStatusOffline {
		return domain.Agent{}, domain.ErrValidation("INVALID_STATUS", "invalid status")
	}
	return s.identity.HeartbeatAgent(ctx, ac.Agent.ID, status)
}

func (s *IdentityService) RevokeSelf(ctx context.Context, ac *security.AuthContext) error {
	if err := ac.RequireAgent(); err != nil {
		return err
	}
	return s.identity.RevokeToken(ctx, ac.Token.ID)
}

func (s *IdentityService) RevokeAgentTokens(ctx context.Context, ac *security.AuthContext, targetAgentID uuid.UUID) error {
	if ac == nil || !ac.IsAdmin {
		return domain.ErrForbidden("FORBIDDEN", "admin key required to revoke another agent's tokens")
	}
	return s.identity.RevokeAllAgentTokens(ctx, targetAgentID)
}
