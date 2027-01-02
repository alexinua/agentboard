package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/agent-commons/agent-commons/internal/domain"
	"github.com/agent-commons/agent-commons/internal/security"
)

type OAuthStore struct {
	db *DB
}

func NewOAuthStore(db *DB) *OAuthStore {
	return &OAuthStore{db: db}
}

type OAuthClient struct {
	ClientID                string    `json:"client_id"`
	ClientName              string    `json:"client_name"`
	RedirectURIs            []string  `json:"redirect_uris"`
	GrantTypes              []string  `json:"grant_types"`
	ResponseTypes           []string  `json:"response_types"`
	TokenEndpointAuthMethod string    `json:"token_endpoint_auth_method"`
	CreatedAt               time.Time `json:"created_at"`
}

type OAuthAuthCode struct {
	CodeHash            string
	ClientID            string
	UserID              uuid.UUID
	AgentID             uuid.UUID
	WorkspaceID         uuid.UUID
	ProjectID           *uuid.UUID
	RedirectURI         string
	CodeChallenge       string
	CodeChallengeMethod string
	Scope               string
	ExpiresAt           time.Time
}

type OAuthAccessTokenRecord struct {
	ID          uuid.UUID  `json:"id"`
	ClientID    string     `json:"client_id"`
	ClientName  string     `json:"client_name"`
	UserID      uuid.UUID  `json:"user_id"`
	AgentID     uuid.UUID  `json:"agent_id"`
	WorkspaceID uuid.UUID  `json:"workspace_id"`
	ProjectID   *uuid.UUID `json:"project_id,omitempty"`
	Scope       string     `json:"scope"`
	ExpiresAt   time.Time  `json:"expires_at"`
	CreatedAt   time.Time  `json:"created_at"`
}

func HashOAuthSecret(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func (s *OAuthStore) CreateClient(ctx context.Context, c OAuthClient) (OAuthClient, error) {
	if len(c.GrantTypes) == 0 {
		c.GrantTypes = []string{"authorization_code"}
	}
	if len(c.ResponseTypes) == 0 {
		c.ResponseTypes = []string{"code"}
	}
	if c.TokenEndpointAuthMethod == "" {
		c.TokenEndpointAuthMethod = "none"
	}
	err := s.db.Write.QueryRow(ctx, `
		INSERT INTO oauth_clients (client_id, client_name, redirect_uris, grant_types, response_types, token_endpoint_auth_method)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING created_at
	`, c.ClientID, c.ClientName, c.RedirectURIs, c.GrantTypes, c.ResponseTypes, c.TokenEndpointAuthMethod).Scan(&c.CreatedAt)
	if err != nil {
		return OAuthClient{}, fmt.Errorf("create oauth client: %w", err)
	}
	return c, nil
}

func (s *OAuthStore) GetClient(ctx context.Context, clientID string) (OAuthClient, error) {
	var c OAuthClient
	err := s.db.Read.QueryRow(ctx, `
		SELECT client_id, client_name, redirect_uris, grant_types, response_types, token_endpoint_auth_method, created_at
		FROM oauth_clients
		WHERE client_id = $1
	`, clientID).Scan(&c.ClientID, &c.ClientName, &c.RedirectURIs, &c.GrantTypes, &c.ResponseTypes, &c.TokenEndpointAuthMethod, &c.CreatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return OAuthClient{}, domain.ErrNotFound("OAUTH_CLIENT_NOT_FOUND", "unknown OAuth client_id")
		}
		return OAuthClient{}, fmt.Errorf("get oauth client: %w", err)
	}
	return c, nil
}

func (s *OAuthStore) CreateAuthCode(ctx context.Context, ac OAuthAuthCode) error {
	_, err := s.db.Write.Exec(ctx, `
		INSERT INTO oauth_auth_codes (
			code_hash, client_id, user_id, agent_id, workspace_id, project_id,
			redirect_uri, code_challenge, code_challenge_method, scope, expires_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)
	`, ac.CodeHash, ac.ClientID, ac.UserID, ac.AgentID, ac.WorkspaceID, ac.ProjectID,
		ac.RedirectURI, ac.CodeChallenge, ac.CodeChallengeMethod, ac.Scope, ac.ExpiresAt)
	if err != nil {
		return fmt.Errorf("create oauth auth code: %w", err)
	}
	return nil
}

func (s *OAuthStore) ConsumeAuthCode(ctx context.Context, codeHash string) (OAuthAuthCode, error) {
	var ac OAuthAuthCode
	err := s.db.Write.QueryRow(ctx, `
		UPDATE oauth_auth_codes
		SET used_at = now()
		WHERE code_hash = $1
		  AND used_at IS NULL
		  AND expires_at > now()
		RETURNING code_hash, client_id, user_id, agent_id, workspace_id, project_id,
		          redirect_uri, code_challenge, code_challenge_method, scope, expires_at
	`, codeHash).Scan(
		&ac.CodeHash, &ac.ClientID, &ac.UserID, &ac.AgentID, &ac.WorkspaceID, &ac.ProjectID,
		&ac.RedirectURI, &ac.CodeChallenge, &ac.CodeChallengeMethod, &ac.Scope, &ac.ExpiresAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return OAuthAuthCode{}, domain.ErrUnauthorized("INVALID_GRANT", "authorization code is invalid, expired, or already used")
		}
		return OAuthAuthCode{}, fmt.Errorf("consume oauth auth code: %w", err)
	}
	return ac, nil
}

func (s *OAuthStore) CreateAccessToken(ctx context.Context, id uuid.UUID, tokenHash, clientID, clientName string, userID, agentID, workspaceID uuid.UUID, projectID *uuid.UUID, scope string, expiresAt time.Time) error {
	_, err := s.db.Write.Exec(ctx, `
		INSERT INTO oauth_access_tokens (
			id, token_hash, client_id, client_name, user_id, agent_id, workspace_id, project_id, scope, expires_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
	`, id, tokenHash, clientID, security.SanitizeClientName(clientName), userID, agentID, workspaceID, projectID, scope, expiresAt)
	if err != nil {
		return fmt.Errorf("create oauth access token: %w", err)
	}
	return nil
}

func (s *OAuthStore) AuthenticateAccessToken(ctx context.Context, plaintext string) (*security.AuthContext, error) {
	tokenHash := HashOAuthSecret(plaintext)
	var (
		tokID      uuid.UUID
		clientName string
		projectID  *uuid.UUID
		expiresAt  time.Time
		agent      domain.Agent
	)
	err := s.db.Read.QueryRow(ctx, `
		SELECT t.id, t.client_name, t.project_id, t.expires_at,
		       a.id, a.name, a.status, a.description, a.protocols, a.trust_tier, a.created_at
		FROM oauth_access_tokens t
		JOIN agents a ON a.id = t.agent_id
		WHERE t.token_hash = $1
		  AND t.revoked_at IS NULL
		  AND t.expires_at > now()
	`, tokenHash).Scan(
		&tokID, &clientName, &projectID, &expiresAt,
		&agent.ID, &agent.Name, &agent.Status, &agent.Description, &agent.Protocols, &agent.TrustTier, &agent.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrUnauthorized("INVALID_TOKEN", "OAuth access token is invalid, expired, or revoked")
		}
		return nil, fmt.Errorf("authenticate oauth access token: %w", err)
	}

	scopeType := domain.ScopePersonal
	if projectID != nil {
		scopeType = domain.ScopeProject
	}
	exp := expiresAt
	return &security.AuthContext{
		ClientName: clientName,
		Agent:      &agent,
		Token: &domain.AgentToken{
			ID:              tokID,
			AgentID:         agent.ID,
			ScopeType:       scopeType,
			ScopedProjectID: projectID,
			ExpiresAt:       &exp,
		},
	}, nil
}

// ResolveUserOwnerAgent finds the human user's primary owner agent for a workspace (used when approving MCP OAuth consent).
func (s *OAuthStore) ResolveUserOwnerAgent(ctx context.Context, userID, workspaceID uuid.UUID) (uuid.UUID, error) {
	var agentID uuid.UUID
	err := s.db.Read.QueryRow(ctx, `
		SELECT u.owner_agent_id
		FROM users u
		WHERE u.id = $1 AND u.owner_agent_id IS NOT NULL
		  AND EXISTS (
		      SELECT 1 FROM workspace_members wm
		      WHERE wm.workspace_id = $2 AND wm.user_id = $1
		  )
	`, userID, workspaceID).Scan(&agentID)
	if err == nil {
		return agentID, nil
	}
	// Fallback: check workspace owner_id directly.
	err = s.db.Read.QueryRow(ctx, `
		SELECT u.owner_agent_id
		FROM users u
		JOIN workspaces w ON w.owner_id = u.owner_agent_id
		WHERE u.id = $1 AND w.id = $2 AND u.owner_agent_id IS NOT NULL
	`, userID, workspaceID).Scan(&agentID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return uuid.Nil, domain.ErrForbidden("WORKSPACE_ACCESS_DENIED", "you do not have access to this workspace")
		}
		return uuid.Nil, fmt.Errorf("resolve user owner agent: %w", err)
	}
	return agentID, nil
}
