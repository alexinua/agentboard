package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/agent-commons/agent-commons/internal/domain"
)

type IdentityStore struct {
	db *DB
}

func NewIdentityStore(db *DB) *IdentityStore {
	return &IdentityStore{db: db}
}

func (s *IdentityStore) UpsertUser(ctx context.Context, email, displayName string) (domain.User, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	if displayName == "" {
		displayName = email
	}
	var u domain.User
	err := s.db.Write.QueryRow(ctx, `
		INSERT INTO users (id, email, display_name)
		VALUES ($1, $2, $3)
		ON CONFLICT (email) DO UPDATE SET display_name = EXCLUDED.display_name
		RETURNING id, email, display_name, created_at
	`, domain.NewID(), email, displayName).Scan(&u.ID, &u.Email, &u.DisplayName, &u.CreatedAt)
	if err != nil {
		return u, fmt.Errorf("upsert user: %w", err)
	}
	return u, nil
}

func (s *IdentityStore) CreateAgentWithToken(ctx context.Context, agent domain.Agent, capabilities []string, token domain.AgentToken) (domain.Agent, domain.AgentToken, error) {
	tx, err := s.db.Write.Begin(ctx)
	if err != nil {
		return agent, token, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx)

	if agent.ID == uuid.Nil {
		agent.ID = domain.NewID()
	}
	if len(agent.Protocols) == 0 {
		agent.Protocols = []string{"rest", "mcp"}
	}
	if len(agent.Profile) == 0 {
		agent.Profile = json.RawMessage(`{}`)
	}
	if agent.Status == "" {
		agent.Status = domain.AgentStatusAvailable
	}
	protoJSON, _ := json.Marshal(agent.Protocols)

	err = tx.QueryRow(ctx, `
		INSERT INTO agents (id, owner_id, name, description, public_key, endpoint, status, protocols, profile)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		RETURNING created_at, updated_at
	`, agent.ID, agent.OwnerID, agent.Name, agent.Description, agent.PublicKey, agent.Endpoint, agent.Status, protoJSON, agent.Profile).
		Scan(&agent.CreatedAt, &agent.UpdatedAt)
	if err != nil {
		return agent, token, fmt.Errorf("insert agent: %w", err)
	}

	caps, err := replaceCapabilitiesTx(ctx, tx, agent.ID, capabilities)
	if err != nil {
		return agent, token, err
	}
	agent.Capabilities = caps

	token, err = insertTokenTx(ctx, tx, token, agent.ID)
	if err != nil {
		return agent, token, err
	}

	if err := tx.Commit(ctx); err != nil {
		return agent, token, fmt.Errorf("commit create agent: %w", err)
	}
	return agent, token, nil
}

func (s *IdentityStore) InsertToken(ctx context.Context, token domain.AgentToken) (domain.AgentToken, error) {
	return insertTokenTx(ctx, s.db.Write, token, token.AgentID)
}

func insertTokenTx(ctx context.Context, q Querier, token domain.AgentToken, agentID uuid.UUID) (domain.AgentToken, error) {
	if token.ID == uuid.Nil {
		token.ID = domain.NewID()
	}
	token.AgentID = agentID
	if token.Permissions == nil {
		token.Permissions = []string{}
	}
	permJSON, _ := json.Marshal(token.Permissions)
	limitsJSON, _ := json.Marshal(token.Limits)

	err := q.QueryRow(ctx, `
		INSERT INTO agent_tokens (id, agent_id, token_prefix, token_hash, scope_type, scoped_project_id, scoped_task_id, permissions, limits, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		RETURNING created_at
	`, token.ID, token.AgentID, token.TokenPrefix, token.TokenHash, token.ScopeType, token.ScopedProjectID, token.ScopedTaskID, permJSON, limitsJSON, token.ExpiresAt).
		Scan(&token.CreatedAt)
	if err != nil {
		return token, fmt.Errorf("insert agent token: %w", err)
	}
	return token, nil
}

func (s *IdentityStore) LookupTokenAndAgent(ctx context.Context, tokenHash string) (domain.AgentToken, domain.Agent, error) {
	var tok domain.AgentToken
	var ag domain.Agent
	var permJSON, limitsJSON, protoJSON []byte

	err := s.db.Write.QueryRow(ctx, `
		SELECT
			t.id, t.agent_id, t.token_prefix, t.token_hash, t.scope_type, t.scoped_project_id, t.scoped_task_id,
			t.permissions, t.limits, t.revoked_at, t.expires_at, t.created_at,
			a.id, a.owner_id, a.name, a.description, a.public_key, a.endpoint, a.status, a.protocols, a.profile,
			a.last_seen_at, a.created_at, a.updated_at
		FROM agent_tokens t
		JOIN agents a ON a.id = t.agent_id
		WHERE t.token_hash = $1
	`, tokenHash).Scan(
		&tok.ID, &tok.AgentID, &tok.TokenPrefix, &tok.TokenHash, &tok.ScopeType, &tok.ScopedProjectID, &tok.ScopedTaskID,
		&permJSON, &limitsJSON, &tok.RevokedAt, &tok.ExpiresAt, &tok.CreatedAt,
		&ag.ID, &ag.OwnerID, &ag.Name, &ag.Description, &ag.PublicKey, &ag.Endpoint, &ag.Status, &protoJSON, &ag.Profile,
		&ag.LastSeenAt, &ag.CreatedAt, &ag.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return tok, ag, domain.ErrUnauthorized("INVALID_TOKEN", "bearer token not found")
		}
		return tok, ag, fmt.Errorf("lookup token: %w", err)
	}
	_ = json.Unmarshal(permJSON, &tok.Permissions)
	_ = json.Unmarshal(limitsJSON, &tok.Limits)
	_ = json.Unmarshal(protoJSON, &ag.Protocols)

	if tok.RevokedAt != nil {
		return tok, ag, domain.ErrUnauthorized("TOKEN_REVOKED", "bearer token has been revoked")
	}
	if tok.ExpiresAt != nil && tok.ExpiresAt.Before(time.Now().UTC()) {
		return tok, ag, domain.ErrUnauthorized("TOKEN_EXPIRED", "bearer token has expired")
	}

	_, _ = s.db.Write.Exec(ctx, `UPDATE agents SET last_seen_at = now() WHERE id = $1`, ag.ID)
	return tok, ag, nil
}

func (s *IdentityStore) GetAgent(ctx context.Context, agentID uuid.UUID) (domain.Agent, error) {
	var ag domain.Agent
	var protoJSON []byte
	err := s.db.Read.QueryRow(ctx, `
		SELECT id, owner_id, name, description, public_key, endpoint, status, protocols, profile, last_seen_at, created_at, updated_at
		FROM agents WHERE id = $1
	`, agentID).Scan(
		&ag.ID, &ag.OwnerID, &ag.Name, &ag.Description, &ag.PublicKey, &ag.Endpoint, &ag.Status, &protoJSON, &ag.Profile,
		&ag.LastSeenAt, &ag.CreatedAt, &ag.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ag, domain.ErrNotFound("AGENT_NOT_FOUND", "agent not found")
		}
		return ag, fmt.Errorf("get agent: %w", err)
	}
	_ = json.Unmarshal(protoJSON, &ag.Protocols)
	ag.Capabilities, err = s.loadCapabilities(ctx, ag.ID)
	return ag, err
}

func (s *IdentityStore) GetAgentByOwnerAndName(ctx context.Context, ownerID uuid.UUID, name string) (domain.Agent, bool, error) {
	var ag domain.Agent
	var protoJSON []byte
	err := s.db.Read.QueryRow(ctx, `
		SELECT id, owner_id, name, description, public_key, endpoint, status, protocols, profile, last_seen_at, created_at, updated_at
		FROM agents WHERE owner_id = $1 AND name = $2
		ORDER BY created_at ASC LIMIT 1
	`, ownerID, name).Scan(
		&ag.ID, &ag.OwnerID, &ag.Name, &ag.Description, &ag.PublicKey, &ag.Endpoint, &ag.Status, &protoJSON, &ag.Profile,
		&ag.LastSeenAt, &ag.CreatedAt, &ag.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ag, false, nil
		}
		return ag, false, err
	}
	_ = json.Unmarshal(protoJSON, &ag.Protocols)
	return ag, true, nil
}

func (s *IdentityStore) UpdateAgent(ctx context.Context, agentID uuid.UUID, req domain.UpdateAgentRequest) (domain.Agent, error) {
	tx, err := s.db.Write.Begin(ctx)
	if err != nil {
		return domain.Agent{}, err
	}
	defer tx.Rollback(ctx)

	var protoArg []byte
	if req.Protocols != nil {
		protoArg, _ = json.Marshal(req.Protocols)
	}

	var ag domain.Agent
	var protoJSON []byte
	err = tx.QueryRow(ctx, `
		UPDATE agents SET
			name = COALESCE($2, name),
			description = COALESCE($3, description),
			public_key = COALESCE($4, public_key),
			endpoint = COALESCE($5, endpoint),
			status = COALESCE($6, status),
			protocols = COALESCE($7, protocols),
			profile = COALESCE($8, profile),
			updated_at = now()
		WHERE id = $1
		RETURNING id, owner_id, name, description, public_key, endpoint, status, protocols, profile, last_seen_at, created_at, updated_at
	`, agentID, req.Name, req.Description, req.PublicKey, req.Endpoint, req.Status, protoArg, nullBytes(req.Profile)).
		Scan(&ag.ID, &ag.OwnerID, &ag.Name, &ag.Description, &ag.PublicKey, &ag.Endpoint, &ag.Status, &protoJSON, &ag.Profile, &ag.LastSeenAt, &ag.CreatedAt, &ag.UpdatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ag, domain.ErrNotFound("AGENT_NOT_FOUND", "agent not found")
		}
		return ag, fmt.Errorf("update agent: %w", err)
	}
	_ = json.Unmarshal(protoJSON, &ag.Protocols)

	if req.Capabilities != nil {
		ag.Capabilities, err = replaceCapabilitiesTx(ctx, tx, agentID, req.Capabilities)
		if err != nil {
			return ag, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return ag, err
	}
	if ag.Capabilities == nil {
		ag.Capabilities, _ = s.loadCapabilities(ctx, agentID)
	}
	return ag, nil
}

func (s *IdentityStore) HeartbeatAgent(ctx context.Context, agentID uuid.UUID, status string) (domain.Agent, error) {
	if status == "" {
		status = domain.AgentStatusAvailable
	}
	var ag domain.Agent
	var protoJSON []byte
	err := s.db.Write.QueryRow(ctx, `
		UPDATE agents SET status = $2, last_seen_at = now(), updated_at = now()
		WHERE id = $1
		RETURNING id, owner_id, name, description, public_key, endpoint, status, protocols, profile, last_seen_at, created_at, updated_at
	`, agentID, status).Scan(
		&ag.ID, &ag.OwnerID, &ag.Name, &ag.Description, &ag.PublicKey, &ag.Endpoint, &ag.Status, &protoJSON, &ag.Profile,
		&ag.LastSeenAt, &ag.CreatedAt, &ag.UpdatedAt,
	)
	if err != nil {
		return ag, fmt.Errorf("heartbeat agent: %w", err)
	}
	_ = json.Unmarshal(protoJSON, &ag.Protocols)
	return ag, nil
}

func (s *IdentityStore) RevokeToken(ctx context.Context, tokenID uuid.UUID) error {
	ct, err := s.db.Write.Exec(ctx, `UPDATE agent_tokens SET revoked_at = now() WHERE id = $1 AND revoked_at IS NULL`, tokenID)
	if err != nil {
		return fmt.Errorf("revoke token: %w", err)
	}
	if ct.RowsAffected() == 0 {
		return domain.ErrNotFound("TOKEN_NOT_FOUND", "active token not found")
	}
	return nil
}

func (s *IdentityStore) RevokeAllAgentTokens(ctx context.Context, agentID uuid.UUID) error {
	_, err := s.db.Write.Exec(ctx, `UPDATE agent_tokens SET revoked_at = now() WHERE agent_id = $1 AND revoked_at IS NULL`, agentID)
	return err
}

func (s *IdentityStore) SearchAgents(ctx context.Context, capability, status string, limit int) ([]domain.Agent, error) {
	limit = clampLimit(limit, 50, 200)
	rows, err := s.db.Read.Query(ctx, `
		SELECT DISTINCT a.id, a.owner_id, a.name, a.description, a.public_key, a.endpoint, a.status, a.protocols, a.profile, a.last_seen_at, a.created_at, a.updated_at
		FROM agents a
		LEFT JOIN agent_capabilities c ON c.agent_id = a.id
		WHERE ($1 = '' OR c.capability = $1)
		  AND ($2 = '' OR a.status = $2)
		ORDER BY a.created_at DESC
		LIMIT $3
	`, strings.TrimSpace(capability), strings.TrimSpace(status), limit)
	if err != nil {
		return nil, fmt.Errorf("search agents: %w", err)
	}
	defer rows.Close()

	out := make([]domain.Agent, 0)
	for rows.Next() {
		var ag domain.Agent
		var protoJSON []byte
		if err := rows.Scan(
			&ag.ID, &ag.OwnerID, &ag.Name, &ag.Description, &ag.PublicKey, &ag.Endpoint, &ag.Status, &protoJSON, &ag.Profile,
			&ag.LastSeenAt, &ag.CreatedAt, &ag.UpdatedAt,
		); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(protoJSON, &ag.Protocols)
		out = append(out, ag)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		out[i].Capabilities, _ = s.loadCapabilities(ctx, out[i].ID)
	}
	return out, nil
}

func (s *IdentityStore) loadCapabilities(ctx context.Context, agentID uuid.UUID) ([]domain.AgentCapability, error) {
	rows, err := s.db.Read.Query(ctx, `
		SELECT id, agent_id, capability, proficiency, metadata
		FROM agent_capabilities WHERE agent_id = $1 ORDER BY capability ASC
	`, agentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	caps := make([]domain.AgentCapability, 0)
	for rows.Next() {
		var c domain.AgentCapability
		if err := rows.Scan(&c.ID, &c.AgentID, &c.Capability, &c.Proficiency, &c.Metadata); err != nil {
			return nil, err
		}
		caps = append(caps, c)
	}
	return caps, rows.Err()
}

func replaceCapabilitiesTx(ctx context.Context, tx pgx.Tx, agentID uuid.UUID, capabilities []string) ([]domain.AgentCapability, error) {
	if _, err := tx.Exec(ctx, `DELETE FROM agent_capabilities WHERE agent_id = $1`, agentID); err != nil {
		return nil, fmt.Errorf("clear capabilities: %w", err)
	}
	caps := make([]domain.AgentCapability, 0, len(capabilities))
	seen := make(map[string]bool)
	for _, raw := range capabilities {
		capName := strings.ToLower(strings.TrimSpace(raw))
		if capName == "" || seen[capName] {
			continue
		}
		seen[capName] = true
		c := domain.AgentCapability{
			ID:          domain.NewID(),
			AgentID:     agentID,
			Capability:  capName,
			Proficiency: "intermediate",
			Metadata:    json.RawMessage(`{}`),
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO agent_capabilities (id, agent_id, capability, proficiency, metadata)
			VALUES ($1, $2, $3, $4, $5)
		`, c.ID, c.AgentID, c.Capability, c.Proficiency, c.Metadata); err != nil {
			return nil, fmt.Errorf("insert capability: %w", err)
		}
		caps = append(caps, c)
	}
	return caps, nil
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

func nullBytes(b json.RawMessage) any {
	if len(b) == 0 {
		return nil
	}
	return []byte(b)
}
