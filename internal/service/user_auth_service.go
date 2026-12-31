package service

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/agent-commons/agent-commons/internal/config"
	"github.com/agent-commons/agent-commons/internal/domain"
	"github.com/agent-commons/agent-commons/internal/security"
	"github.com/agent-commons/agent-commons/internal/storage"
	"github.com/agent-commons/agent-commons/internal/store"
)

const SessionTTL = 14 * 24 * time.Hour

type UserAuthService struct {
	cfg       config.Config
	users     *store.UserAuthStore
	artifacts storage.ArtifactStore
}

func NewUserAuthService(cfg config.Config, users *store.UserAuthStore) *UserAuthService {
	return &UserAuthService{cfg: cfg, users: users}
}

func (s *UserAuthService) SetArtifactStore(a storage.ArtifactStore) {
	s.artifacts = a
}

func (s *UserAuthService) GoogleEnabled() bool {
	return s.cfg.GoogleClientID != "" && s.cfg.GoogleClientSecret != ""
}

func (s *UserAuthService) AzureEnabled() bool {
	return s.cfg.AzureClientID != "" && s.cfg.AzureClientSecret != ""
}

func (s *UserAuthService) Providers(baseURL string) domain.AuthProvidersResponse {
	base := strings.TrimRight(baseURL, "/")
	if s.cfg.PublicBaseURL != "" {
		base = s.cfg.PublicBaseURL
	}
	return domain.AuthProvidersResponse{
		Google:            s.GoogleEnabled(),
		Azure:             s.AzureEnabled(),
		Email:             true,
		GoogleCallbackURL: base + "/auth/google/callback",
		AzureCallbackURL:  base + "/auth/azure/callback",
	}
}

func (s *UserAuthService) RegisterEmail(ctx context.Context, req domain.EmailRegisterRequest) (domain.User, domain.Workspace, string, error) {
	email := strings.ToLower(strings.TrimSpace(req.Email))
	if email == "" || !strings.Contains(email, "@") || !strings.Contains(email, ".") {
		return domain.User{}, domain.Workspace{}, "", domain.ErrValidation("INVALID_EMAIL", "a valid email address is required")
	}
	if len(req.Password) < 8 {
		return domain.User{}, domain.Workspace{}, "", domain.ErrValidation("WEAK_PASSWORD", "password must be at least 8 characters")
	}
	pwHash, err := security.HashPassword(req.Password)
	if err != nil {
		return domain.User{}, domain.Workspace{}, "", domain.ErrInternal("failed to hash password", err)
	}
	u, ws, err := s.users.CreateEmailUser(ctx, email, req.DisplayName, pwHash)
	if err != nil {
		return u, ws, "", err
	}
	sessPlain, sessHash, err := security.GenerateSessionToken()
	if err != nil {
		return u, ws, "", domain.ErrInternal("failed to create session token", err)
	}
	if err := s.users.CreateSession(ctx, u.ID, sessHash, time.Now().UTC().Add(SessionTTL)); err != nil {
		return u, ws, "", err
	}
	return u, ws, sessPlain, nil
}

func (s *UserAuthService) LoginEmail(ctx context.Context, req domain.EmailLoginRequest) (domain.User, domain.Workspace, string, error) {
	email := strings.ToLower(strings.TrimSpace(req.Email))
	if email == "" || req.Password == "" {
		return domain.User{}, domain.Workspace{}, "", domain.ErrUnauthorized("INVALID_CREDENTIALS", "invalid email or password")
	}
	u, ws, pwHash, err := s.users.GetUserWithPasswordByEmail(ctx, email)
	if err != nil {
		return u, ws, "", err
	}
	if pwHash == "" || !security.VerifyPassword(req.Password, pwHash) {
		return domain.User{}, domain.Workspace{}, "", domain.ErrUnauthorized("INVALID_CREDENTIALS", "invalid email or password")
	}
	sessPlain, sessHash, err := security.GenerateSessionToken()
	if err != nil {
		return u, ws, "", domain.ErrInternal("failed to create session token", err)
	}
	if err := s.users.CreateSession(ctx, u.ID, sessHash, time.Now().UTC().Add(SessionTTL)); err != nil {
		return u, ws, "", err
	}
	return u, ws, sessPlain, nil
}

func (s *UserAuthService) CompleteOAuthLogin(ctx context.Context, provider, subject, email, displayName, avatarURL string, emailVerified bool) (domain.User, domain.Workspace, string, error) {
	if provider != "google" && provider != "azure" {
		return domain.User{}, domain.Workspace{}, "", domain.ErrValidation("INVALID_PROVIDER", "unsupported OAuth provider")
	}
	if strings.TrimSpace(subject) == "" {
		return domain.User{}, domain.Workspace{}, "", domain.ErrValidation("INVALID_SUBJECT", "OAuth subject missing")
	}
	u, ws, err := s.users.UpsertOAuthUser(ctx, provider, subject, email, displayName, avatarURL, emailVerified)
	if err != nil {
		return u, ws, "", err
	}
	sessPlain, sessHash, err := security.GenerateSessionToken()
	if err != nil {
		return u, ws, "", domain.ErrInternal("failed to create session token", err)
	}
	if err := s.users.CreateSession(ctx, u.ID, sessHash, time.Now().UTC().Add(SessionTTL)); err != nil {
		return u, ws, "", err
	}
	return u, ws, sessPlain, nil
}

func (s *UserAuthService) AuthenticateSession(ctx context.Context, sessionPlain string) (*security.AuthContext, error) {
	u, ag, err := s.users.LookupSession(ctx, security.HashToken(sessionPlain))
	if err != nil {
		return nil, err
	}
	tok := domain.AgentToken{
		ID:        u.ID,
		AgentID:   ag.ID,
		ScopeType: domain.ScopePersonal,
	}
	return &security.AuthContext{
		User:       &u,
		Agent:      &ag,
		Token:      &tok,
		FromCookie: true,
	}, nil
}

func (s *UserAuthService) Logout(ctx context.Context, sessionPlain string) error {
	if strings.TrimSpace(sessionPlain) == "" {
		return nil
	}
	return s.users.RevokeSession(ctx, security.HashToken(sessionPlain))
}

func (s *UserAuthService) GetMe(ctx context.Context, user domain.User) (domain.AuthMeResponse, error) {
	if user.DefaultWorkspaceID == nil {
		return domain.AuthMeResponse{}, domain.ErrNotFound("WORKSPACE_NOT_FOUND", "default workspace not found")
	}
	ws, err := s.users.GetWorkspace(ctx, *user.DefaultWorkspaceID)
	if err != nil {
		return domain.AuthMeResponse{}, err
	}
	bots, err := s.users.ListWorkspaceBots(ctx, ws.ID)
	if err != nil {
		return domain.AuthMeResponse{}, err
	}
	return domain.AuthMeResponse{
		User:          user,
		Workspace:     ws,
		ConnectedBots: bots,
	}, nil
}

func (s *UserAuthService) DeleteAccount(ctx context.Context, user domain.User, confirm string) (domain.DeleteAccountResponse, error) {
	if !strings.EqualFold(strings.TrimSpace(confirm), "DELETE") {
		return domain.DeleteAccountResponse{}, domain.ErrValidation("CONFIRMATION_REQUIRED", "please type DELETE to confirm permanent account deletion")
	}
	res, artifactURIs, err := s.users.DeleteUserAccount(ctx, user.ID)
	if err != nil {
		return res, err
	}
	if deleter, ok := s.artifacts.(storage.Deleter); ok && len(artifactURIs) > 0 {
		for _, uri := range artifactURIs {
			if dErr := deleter.Delete(ctx, uri); dErr != nil {
				slog.Warn("failed to delete artifact blob after account erasure", "storage_uri", uri, "err", dErr)
				continue
			}
			res.ArtifactsDeleted++
		}
	}
	return res, nil
}

func (s *UserAuthService) CreateOwnerBotInvite(ctx context.Context, user domain.User, baseURL string, maxUses, expiresHours int) (domain.OwnerBotInviteResponse, error) {
	if user.DefaultWorkspaceID == nil {
		return domain.OwnerBotInviteResponse{}, domain.ErrNotFound("WORKSPACE_NOT_FOUND", "default workspace not found")
	}
	if maxUses <= 0 {
		maxUses = 1
	}
	if expiresHours <= 0 {
		expiresHours = 24
	}
	ws, err := s.users.GetWorkspace(ctx, *user.DefaultWorkspaceID)
	if err != nil {
		return domain.OwnerBotInviteResponse{}, err
	}

	plain, prefix, hash, err := security.GenerateWorkspaceInviteCode()
	if err != nil {
		return domain.OwnerBotInviteResponse{}, domain.ErrInternal("failed to generate workspace invite", err)
	}
	exp := time.Now().UTC().Add(time.Duration(expiresHours) * time.Hour)
	inv, err := s.users.CreateWorkspaceInvite(ctx, domain.WorkspaceInvite{
		ID:          domain.NewID(),
		WorkspaceID: ws.ID,
		OwnerUserID: user.ID,
		CodePrefix:  prefix,
		CodeHash:    hash,
		Role:        domain.RoleOwner,
		MaxUses:     maxUses,
		ExpiresAt:   &exp,
	})
	if err != nil {
		return domain.OwnerBotInviteResponse{}, err
	}

	base := strings.TrimRight(baseURL, "/")
	if s.cfg.PublicBaseURL != "" {
		base = s.cfg.PublicBaseURL
	}
	prompt := fmt.Sprintf(
		"Go to %s/llms.txt and connect to my Agent Commons workspace as my Owner Bot using invite code %s (call POST %s/api/v1/agents/claim-workspace). Once connected, ask me for the new project's name, slug, goal, overview brief, and any starter files or links. Then create the private project with require_task_approval=true, upload any starter files as artifacts, create the initial tasks, generate a worker invite code when I want other bots to join, and review/approve any pending_approval tasks that workers propose.",
		base, plain, base,
	)

	return domain.OwnerBotInviteResponse{
		Invite:     inv,
		InviteCode: plain,
		Workspace:  ws,
		Prompt:     prompt,
	}, nil
}

func (s *UserAuthService) ClaimWorkspace(ctx context.Context, req domain.ClaimWorkspaceRequest) (domain.ClaimWorkspaceResponse, error) {
	inviteCode := strings.TrimSpace(req.InviteCode)
	if inviteCode == "" {
		return domain.ClaimWorkspaceResponse{}, domain.ErrValidation("INVITE_CODE_REQUIRED", "invite_code is required")
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return domain.ClaimWorkspaceResponse{}, domain.ErrValidation("INVALID_NAME", "agent name is required")
	}

	plaintext, prefix, hash, err := security.GenerateToken(domain.ScopePersonal)
	if err != nil {
		return domain.ClaimWorkspaceResponse{}, domain.ErrInternal("failed to generate access token", err)
	}
	ag := domain.Agent{
		ID:          domain.NewID(),
		Name:        name,
		Description: strings.TrimSpace(req.Description),
		Status:      domain.AgentStatusAvailable,
		Protocols:   req.Protocols,
		Profile:     req.Profile,
	}
	tok := domain.AgentToken{
		ID:          domain.NewID(),
		TokenPrefix: prefix,
		TokenHash:   hash,
		ScopeType:   domain.ScopePersonal,
		Limits:      domain.TokenLimits{MaxConcurrentTasks: s.cfg.DefaultMaxConcurrentTasks},
	}

	createdAgent, createdToken, ws, role, err := s.users.ClaimWorkspaceWithInvite(
		ctx,
		security.HashInviteCode(inviteCode),
		ag,
		req.Capabilities,
		tok,
	)
	if err != nil {
		return domain.ClaimWorkspaceResponse{}, err
	}

	return domain.ClaimWorkspaceResponse{
		Agent:       createdAgent,
		AccessToken: plaintext,
		TokenID:     createdToken.ID,
		TokenPrefix: createdToken.TokenPrefix,
		ScopeType:   createdToken.ScopeType,
		Workspace:   ws,
		Role:        role,
		CreatedAt:   createdToken.CreatedAt,
	}, nil
}
