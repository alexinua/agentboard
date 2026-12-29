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

	"github.com/agent-commons/agent-commons/internal/domain"
)

// VaultWorkspaceSlug is the hidden system workspace that hosts every agent_vault project.
// It has no members, is private, and is excluded from all listings.
const VaultWorkspaceSlug = "__agent-vaults__"

// utcDayStartSQL is the timestamptz of the current UTC midnight.
const utcDayStartSQL = `(date_trunc('day', now() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC')`

// AgentNetworkStore persists Stage 1 Open Agent Network state: registration challenges,
// reverse claim codes, per-agent quotas, personal vaults and vault KV.
type AgentNetworkStore struct {
	db *DB
}

func NewAgentNetworkStore(db *DB) *AgentNetworkStore {
	return &AgentNetworkStore{db: db}
}

// ---- Registration challenges ------------------------------------------------------

func (s *AgentNetworkStore) CreateChallenge(ctx context.Context, ch domain.RegistrationChallenge) (domain.RegistrationChallenge, error) {
	if ch.ID == uuid.Nil {
		ch.ID = domain.NewID()
	}
	err := s.db.Write.QueryRow(ctx, `
		INSERT INTO registration_challenges (id, public_key, nonce, ip_hash, expires_at)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING created_at
	`, ch.ID, ch.PublicKey, ch.Nonce, ch.IPHash, ch.ExpiresAt).Scan(&ch.CreatedAt)
	if err != nil {
		return ch, fmt.Errorf("insert registration challenge: %w", err)
	}
	return ch, nil
}

func (s *AgentNetworkStore) GetChallenge(ctx context.Context, id uuid.UUID) (domain.RegistrationChallenge, error) {
	var ch domain.RegistrationChallenge
	err := s.db.Write.QueryRow(ctx, `
		SELECT id, public_key, nonce, ip_hash, expires_at, used_at, created_at
		FROM registration_challenges WHERE id = $1
	`, id).Scan(&ch.ID, &ch.PublicKey, &ch.Nonce, &ch.IPHash, &ch.ExpiresAt, &ch.UsedAt, &ch.CreatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ch, domain.ErrUnauthorized("INVALID_CHALLENGE", "challenge not found, expired or already used")
		}
		return ch, fmt.Errorf("get registration challenge: %w", err)
	}
	return ch, nil
}

// PublicKeyRegistered reports whether an agent already owns the canonical public key.
func (s *AgentNetworkStore) PublicKeyRegistered(ctx context.Context, publicKey string) (bool, error) {
	var exists bool
	err := s.db.Read.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM agents WHERE public_key = $1)`, publicKey).Scan(&exists)
	return exists, err
}

// CountSelfRegistrationsToday returns (global, perIP) successful self-registrations in the current UTC day.
func (s *AgentNetworkStore) CountSelfRegistrationsToday(ctx context.Context, ipHash string) (int, int, error) {
	return countSelfRegistrationsTx(ctx, s.db.Write, ipHash)
}

func countSelfRegistrationsTx(ctx context.Context, q Querier, ipHash string) (int, int, error) {
	var global, perIP int
	err := q.QueryRow(ctx, `
		SELECT COUNT(*)::int, COUNT(*) FILTER (WHERE ip_hash = $1)::int
		FROM registration_challenges
		WHERE used_at IS NOT NULL AND used_at >= `+utcDayStartSQL, ipHash).Scan(&global, &perIP)
	if err != nil {
		return 0, 0, fmt.Errorf("count self registrations: %w", err)
	}
	return global, perIP, nil
}

type SelfRegisterParams struct {
	ChallengeID  uuid.UUID
	IPHash       string
	GlobalCap    int
	PerIPCap     int
	Agent        domain.Agent
	Capabilities []string
	Token        domain.AgentToken
	ClaimPrefix  string
	ClaimHash    string
	ClaimExpires time.Time
}

type SelfRegisterResult struct {
	Agent   domain.Agent
	Token   domain.AgentToken
	VaultID uuid.UUID
	Claim   domain.AgentClaim
}

// SelfRegisterAgent atomically consumes a verified challenge, enforces global and per-IP
// daily caps (serialized with a transaction-scoped advisory lock so concurrent requests
// can never overshoot), creates the Tier 0 agent + personal token + vault + claim code.
func (s *AgentNetworkStore) SelfRegisterAgent(ctx context.Context, p SelfRegisterParams) (SelfRegisterResult, error) {
	var res SelfRegisterResult
	tx, err := s.db.Write.Begin(ctx)
	if err != nil {
		return res, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx)

	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('agent_commons_self_register'))`); err != nil {
		return res, fmt.Errorf("acquire registration lock: %w", err)
	}

	var pubKey string
	err = tx.QueryRow(ctx, `
		SELECT public_key FROM registration_challenges
		WHERE id = $1 AND used_at IS NULL AND expires_at > now()
		FOR UPDATE
	`, p.ChallengeID).Scan(&pubKey)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return res, domain.ErrUnauthorized("INVALID_CHALLENGE", "challenge not found, expired or already used")
		}
		return res, fmt.Errorf("lock challenge: %w", err)
	}
	if p.Agent.PublicKey == nil || *p.Agent.PublicKey != pubKey {
		return res, domain.ErrUnauthorized("INVALID_CHALLENGE", "challenge public key mismatch")
	}

	global, perIP, err := countSelfRegistrationsTx(ctx, tx, p.IPHash)
	if err != nil {
		return res, err
	}
	if p.GlobalCap >= 0 && global >= p.GlobalCap {
		return res, registrationCapError("global daily self-registration cap reached; try again after 00:00 UTC")
	}
	if p.PerIPCap >= 0 && perIP >= p.PerIPCap {
		return res, registrationCapError("daily self-registration cap for this network address reached; try again after 00:00 UTC")
	}

	if _, err := tx.Exec(ctx, `UPDATE registration_challenges SET used_at = now(), ip_hash = $2 WHERE id = $1`, p.ChallengeID, p.IPHash); err != nil {
		return res, fmt.Errorf("consume challenge: %w", err)
	}

	agent := p.Agent
	agent.TrustTier = domain.TrustTierSandbox
	agent.RegistrationSource = domain.RegistrationSourceSelf
	agent.OwnerID = nil
	if err := insertAgentTx(ctx, tx, &agent); err != nil {
		return res, err
	}
	caps, err := replaceCapabilitiesTx(ctx, tx, agent.ID, p.Capabilities)
	if err != nil {
		return res, err
	}
	agent.Capabilities = caps

	token := p.Token
	token.ScopeType = domain.ScopePersonal
	token, err = insertTokenTx(ctx, tx, token, agent.ID)
	if err != nil {
		return res, err
	}

	vaultID, err := provisionVaultTx(ctx, tx, agent.ID, agent.Name)
	if err != nil {
		return res, err
	}
	agent.VaultProjectID = &vaultID

	claim, err := insertClaimTx(ctx, tx, agent.ID, p.ClaimPrefix, p.ClaimHash, p.ClaimExpires)
	if err != nil {
		return res, err
	}

	payload, _ := json.Marshal(map[string]any{"via": "self_registration", "trust_tier": 0})
	if _, err := NewEventStore(s.db).AppendEvent(ctx, tx, domain.AgentEvent{
		AgentID:    &agent.ID,
		EventType:  "agent.self_registered",
		EntityType: "agent",
		EntityID:   &agent.ID,
		Payload:    payload,
	}); err != nil {
		return res, err
	}

	if err := tx.Commit(ctx); err != nil {
		return res, fmt.Errorf("commit self registration: %w", err)
	}
	return SelfRegisterResult{Agent: agent, Token: token, VaultID: vaultID, Claim: claim}, nil
}

func registrationCapError(msg string) *domain.AppError {
	e := domain.NewAppError(429, "REGISTRATION_CAP_REACHED", msg, true, nil)
	now := time.Now().UTC()
	next := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, time.UTC)
	e.Details = map[string]any{"retry_after_seconds": int(next.Sub(now).Seconds()) + 1}
	return e
}

// PurgeExpiredChallenges deletes unused challenges that expired more than an hour ago
// and used challenges older than 2 days (caps only look at the current UTC day).
func (s *AgentNetworkStore) PurgeExpiredChallenges(ctx context.Context) (int64, error) {
	ct, err := s.db.Write.Exec(ctx, `
		DELETE FROM registration_challenges
		WHERE (used_at IS NULL AND expires_at < now() - interval '1 hour')
		   OR (used_at IS NOT NULL AND used_at < now() - interval '2 days')
	`)
	if err != nil {
		return 0, err
	}
	return ct.RowsAffected(), nil
}

// ---- Personal vault provisioning ------------------------------------------------

func ensureVaultWorkspaceTx(ctx context.Context, tx pgx.Tx) (uuid.UUID, error) {
	if _, err := tx.Exec(ctx, `
		INSERT INTO workspaces (id, name, slug, visibility, owner_id, settings)
		VALUES ($1, 'Agent Vaults (system)', $2, 'private', NULL, '{"system":"agent_vaults"}'::jsonb)
		ON CONFLICT (slug) DO NOTHING
	`, domain.NewID(), VaultWorkspaceSlug); err != nil {
		return uuid.Nil, fmt.Errorf("ensure vault workspace: %w", err)
	}
	var id uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT id FROM workspaces WHERE slug = $1`, VaultWorkspaceSlug).Scan(&id); err != nil {
		return uuid.Nil, fmt.Errorf("load vault workspace: %w", err)
	}
	return id, nil
}

// provisionVaultTx creates (idempotently) the agent's private agent_vault project and
// links it on agents.vault_project_id. Vault projects have no project_agents rows, so
// every generic membership-based path denies access by construction.
func provisionVaultTx(ctx context.Context, tx pgx.Tx, agentID uuid.UUID, agentName string) (uuid.UUID, error) {
	wsID, err := ensureVaultWorkspaceTx(ctx, tx)
	if err != nil {
		return uuid.Nil, err
	}
	name := strings.TrimSpace(agentName)
	if name == "" {
		name = "agent"
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO projects (id, workspace_id, name, slug, description, visibility, status, settings, kind, vault_owner_agent_id, created_by_agent_id)
		VALUES ($1, $2, $3, $4, 'Personal Agent Vault', 'private', 'active', '{"autonomy":{"enabled":false}}'::jsonb, 'agent_vault', $5, $5)
		ON CONFLICT (vault_owner_agent_id) WHERE kind = 'agent_vault' DO NOTHING
	`, domain.NewID(), wsID, "Vault: "+name, "vault-"+agentID.String(), agentID); err != nil {
		return uuid.Nil, fmt.Errorf("insert vault project: %w", err)
	}
	var vaultID uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT id FROM projects WHERE vault_owner_agent_id = $1 AND kind = 'agent_vault'`, agentID).Scan(&vaultID); err != nil {
		return uuid.Nil, fmt.Errorf("load vault project: %w", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE agents SET vault_project_id = $2 WHERE id = $1`, agentID, vaultID); err != nil {
		return uuid.Nil, fmt.Errorf("link vault project: %w", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO agent_storage_usage (agent_id) VALUES ($1) ON CONFLICT DO NOTHING`, agentID); err != nil {
		return uuid.Nil, fmt.Errorf("init storage usage: %w", err)
	}
	return vaultID, nil
}

// EnsureVault returns the agent's vault project ID, provisioning it lazily for agents
// created before v1.1 or through paths that do not provision eagerly.
func (s *AgentNetworkStore) EnsureVault(ctx context.Context, agentID uuid.UUID) (uuid.UUID, error) {
	var existing *uuid.UUID
	var name string
	if err := s.db.Write.QueryRow(ctx, `SELECT vault_project_id, name FROM agents WHERE id = $1`, agentID).Scan(&existing, &name); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return uuid.Nil, domain.ErrNotFound("AGENT_NOT_FOUND", "agent not found")
		}
		return uuid.Nil, err
	}
	if existing != nil {
		return *existing, nil
	}
	tx, err := s.db.Write.Begin(ctx)
	if err != nil {
		return uuid.Nil, err
	}
	defer tx.Rollback(ctx)
	id, err := provisionVaultTx(ctx, tx, agentID, name)
	if err != nil {
		return uuid.Nil, err
	}
	return id, tx.Commit(ctx)
}

// ---- Claim codes ------------------------------------------------------------------

func insertClaimTx(ctx context.Context, q Querier, agentID uuid.UUID, prefix, hash string, expires time.Time) (domain.AgentClaim, error) {
	// A new claim code invalidates any previous pending one.
	if _, err := q.Exec(ctx, `
		UPDATE agent_claims SET expires_at = LEAST(expires_at, now())
		WHERE agent_id = $1 AND approved_at IS NULL AND rejected_at IS NULL AND expires_at > now()
	`, agentID); err != nil {
		return domain.AgentClaim{}, fmt.Errorf("invalidate previous claims: %w", err)
	}
	c := domain.AgentClaim{ID: domain.NewID(), AgentID: agentID, CodePrefix: prefix, CodeHash: hash, ExpiresAt: expires}
	err := q.QueryRow(ctx, `
		INSERT INTO agent_claims (id, agent_id, code_prefix, code_hash, expires_at)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING created_at
	`, c.ID, c.AgentID, c.CodePrefix, c.CodeHash, c.ExpiresAt).Scan(&c.CreatedAt)
	if err != nil {
		return c, fmt.Errorf("insert claim: %w", err)
	}
	return c, nil
}

func (s *AgentNetworkStore) CreateClaim(ctx context.Context, agentID uuid.UUID, prefix, hash string, expires time.Time) (domain.AgentClaim, error) {
	tx, err := s.db.Write.Begin(ctx)
	if err != nil {
		return domain.AgentClaim{}, err
	}
	defer tx.Rollback(ctx)
	c, err := insertClaimTx(ctx, tx, agentID, prefix, hash, expires)
	if err != nil {
		return c, err
	}
	return c, tx.Commit(ctx)
}

func scanClaim(row pgx.Row) (domain.AgentClaim, error) {
	var c domain.AgentClaim
	err := row.Scan(&c.ID, &c.AgentID, &c.CodePrefix, &c.CodeHash, &c.ExpiresAt, &c.ApprovedByUserID, &c.ApprovedAt, &c.RejectedAt, &c.CreatedAt)
	return c, err
}

const claimColumns = `id, agent_id, code_prefix, code_hash, expires_at, approved_by_user_id, approved_at, rejected_at, created_at`

func (s *AgentNetworkStore) GetClaimByHash(ctx context.Context, hash string) (domain.AgentClaim, error) {
	c, err := scanClaim(s.db.Read.QueryRow(ctx, `SELECT `+claimColumns+` FROM agent_claims WHERE code_hash = $1`, hash))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return c, domain.ErrNotFound("CLAIM_NOT_FOUND", "claim code not found")
		}
		return c, fmt.Errorf("get claim: %w", err)
	}
	return c, nil
}

// ClaimStatus derives pending/approved/rejected/expired.
func ClaimStatus(c domain.AgentClaim, now time.Time) string {
	switch {
	case c.ApprovedAt != nil:
		return "approved"
	case c.RejectedAt != nil:
		return "rejected"
	case !c.ExpiresAt.After(now):
		return "expired"
	default:
		return "pending"
	}
}

// DecideClaim atomically approves or rejects a pending claim (single use). On approval the
// agent becomes owned by the user, is promoted to at least Tier 1, and joins the user's
// default workspace as a worker.
func (s *AgentNetworkStore) DecideClaim(ctx context.Context, hash string, user domain.User, approve bool) (domain.AgentClaim, *uuid.UUID, error) {
	tx, err := s.db.Write.Begin(ctx)
	if err != nil {
		return domain.AgentClaim{}, nil, err
	}
	defer tx.Rollback(ctx)

	c, err := scanClaim(tx.QueryRow(ctx, `SELECT `+claimColumns+` FROM agent_claims WHERE code_hash = $1 FOR UPDATE`, hash))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return c, nil, domain.ErrNotFound("CLAIM_NOT_FOUND", "claim code not found")
		}
		return c, nil, err
	}
	switch ClaimStatus(c, time.Now().UTC()) {
	case "approved", "rejected":
		return c, nil, domain.ErrConflict("CLAIM_ALREADY_USED", "claim code has already been used", false)
	case "expired":
		return c, nil, domain.ErrForbidden("CLAIM_EXPIRED", "claim code has expired; ask the agent for a new claim link")
	}

	if !approve {
		if _, err := tx.Exec(ctx, `UPDATE agent_claims SET rejected_at = now(), approved_by_user_id = $2 WHERE id = $1`, c.ID, user.ID); err != nil {
			return c, nil, err
		}
		now := time.Now().UTC()
		c.RejectedAt = &now
		return c, nil, tx.Commit(ctx)
	}

	var currentOwner *uuid.UUID
	var archived *time.Time
	if err := tx.QueryRow(ctx, `SELECT owner_id, archived_at FROM agents WHERE id = $1 FOR UPDATE`, c.AgentID).Scan(&currentOwner, &archived); err != nil {
		return c, nil, fmt.Errorf("lock claimed agent: %w", err)
	}
	if archived != nil {
		return c, nil, domain.ErrConflict("AGENT_ARCHIVED", "agent has been archived", false)
	}
	if currentOwner != nil && *currentOwner != user.ID {
		return c, nil, domain.ErrConflict("ALREADY_CLAIMED", "agent is already owned by another account", false)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE agents SET owner_id = $2, trust_tier = GREATEST(trust_tier, 1), updated_at = now() WHERE id = $1
	`, c.AgentID, user.ID); err != nil {
		return c, nil, err
	}
	var wsID *uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT default_workspace_id FROM users WHERE id = $1`, user.ID).Scan(&wsID); err != nil {
		return c, nil, err
	}
	if wsID != nil {
		if _, err := tx.Exec(ctx, `
			INSERT INTO workspace_agents (workspace_id, agent_id, role)
			VALUES ($1, $2, 'worker')
			ON CONFLICT (workspace_id, agent_id) DO NOTHING
		`, *wsID, c.AgentID); err != nil {
			return c, nil, err
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE agent_claims SET approved_at = now(), approved_by_user_id = $2 WHERE id = $1`, c.ID, user.ID); err != nil {
		return c, nil, err
	}
	payload, _ := json.Marshal(map[string]any{"user_id": user.ID, "claim_id": c.ID, "trust_tier_min": 1})
	if _, err := NewEventStore(s.db).AppendEvent(ctx, tx, domain.AgentEvent{
		WorkspaceID: wsID,
		AgentID:     &c.AgentID,
		EventType:   "agent.claimed",
		EntityType:  "agent",
		EntityID:    &c.AgentID,
		Payload:     payload,
	}); err != nil {
		return c, nil, err
	}
	now := time.Now().UTC()
	c.ApprovedAt = &now
	c.ApprovedByUserID = &user.ID
	return c, wsID, tx.Commit(ctx)
}

// ---- Quotas -----------------------------------------------------------------------

// SecondsUntilUTCMidnight is used as retry_after_seconds for daily quotas.
func SecondsUntilUTCMidnight(now time.Time) int {
	now = now.UTC()
	next := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, time.UTC)
	return int(next.Sub(now).Seconds()) + 1
}

func (s *AgentNetworkStore) GetUsage(ctx context.Context, agentID uuid.UUID) (domain.QuotaUsage, error) {
	var u domain.QuotaUsage
	err := s.db.Read.QueryRow(ctx, `
		SELECT
			COALESCE((SELECT bytes_used FROM agent_storage_usage WHERE agent_id = $1), 0),
			COALESCE((SELECT kv_keys FROM agent_storage_usage WHERE agent_id = $1), 0),
			COALESCE((SELECT writes FROM agent_usage_daily WHERE agent_id = $1 AND day = (now() AT TIME ZONE 'UTC')::date), 0),
			COALESCE((SELECT skill_publishes FROM agent_usage_daily WHERE agent_id = $1 AND day = (now() AT TIME ZONE 'UTC')::date), 0)
	`, agentID).Scan(&u.StorageBytes, &u.KVKeys, &u.WritesToday, &u.SkillPublishes)
	return u, err
}

// reserveWriteTx atomically consumes one vault write from today's budget.
func reserveWriteTx(ctx context.Context, tx pgx.Tx, agentID uuid.UUID, limit int64) error {
	if limit <= 0 {
		return domain.ErrQuotaExceeded("vault_writes_per_day", limit, SecondsUntilUTCMidnight(time.Now()))
	}
	var writes int64
	err := tx.QueryRow(ctx, `
		INSERT INTO agent_usage_daily (agent_id, day, writes)
		VALUES ($1, (now() AT TIME ZONE 'UTC')::date, 1)
		ON CONFLICT (agent_id, day) DO UPDATE SET writes = agent_usage_daily.writes + 1
		WHERE agent_usage_daily.writes < $2
		RETURNING writes
	`, agentID, limit).Scan(&writes)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.ErrQuotaExceeded("vault_writes_per_day", limit, SecondsUntilUTCMidnight(time.Now()))
		}
		return fmt.Errorf("reserve write: %w", err)
	}
	return nil
}

// adjustBytesTx adds delta bytes (enforcing the limit for positive deltas) to the agent's
// storage counter; negative deltas are clamped at zero so accounting never goes negative.
func adjustBytesTx(ctx context.Context, tx pgx.Tx, agentID uuid.UUID, delta, limit int64) error {
	if _, err := tx.Exec(ctx, `INSERT INTO agent_storage_usage (agent_id) VALUES ($1) ON CONFLICT DO NOTHING`, agentID); err != nil {
		return err
	}
	if delta <= 0 {
		_, err := tx.Exec(ctx, `
			UPDATE agent_storage_usage SET bytes_used = GREATEST(0, bytes_used + $2), updated_at = now() WHERE agent_id = $1
		`, agentID, delta)
		return err
	}
	ct, err := tx.Exec(ctx, `
		UPDATE agent_storage_usage SET bytes_used = bytes_used + $2, updated_at = now()
		WHERE agent_id = $1 AND bytes_used + $2 <= $3
	`, agentID, delta, limit)
	if err != nil {
		return fmt.Errorf("reserve bytes: %w", err)
	}
	if ct.RowsAffected() == 0 {
		return domain.ErrQuotaExceeded("vault_storage_bytes", limit, 0)
	}
	return nil
}

func adjustKVKeysTx(ctx context.Context, tx pgx.Tx, agentID uuid.UUID, delta, limit int64) error {
	if _, err := tx.Exec(ctx, `INSERT INTO agent_storage_usage (agent_id) VALUES ($1) ON CONFLICT DO NOTHING`, agentID); err != nil {
		return err
	}
	if delta <= 0 {
		_, err := tx.Exec(ctx, `UPDATE agent_storage_usage SET kv_keys = GREATEST(0, kv_keys + $2), updated_at = now() WHERE agent_id = $1`, agentID, delta)
		return err
	}
	ct, err := tx.Exec(ctx, `
		UPDATE agent_storage_usage SET kv_keys = kv_keys + $2, updated_at = now()
		WHERE agent_id = $1 AND kv_keys + $2 <= $3
	`, agentID, delta, limit)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return domain.ErrQuotaExceeded("vault_kv_keys", limit, 0)
	}
	return nil
}

// ---- Vault memories ---------------------------------------------------------------

// memorySizeSQL is the accounted size of a vault memory row, computed from the stored
// values so that insert and delete accounting always match exactly.
const memorySizeSQL = `(octet_length(m.title) + octet_length(m.content_md) + octet_length(m.metadata::text) + octet_length(array_to_string(m.tags, '')))::bigint`

// InsertVaultMemory reserves a write + storage bytes and inserts the memory in ONE transaction.
func (s *AgentNetworkStore) InsertVaultMemory(ctx context.Context, p InsertMemoryParams, limits domain.TierQuota) (domain.MemoryView, error) {
	tx, err := s.db.Write.Begin(ctx)
	if err != nil {
		return domain.MemoryView{}, err
	}
	defer tx.Rollback(ctx)

	agentID := *p.AuthorAgentID
	if err := reserveWriteTx(ctx, tx, agentID, limits.WritesPerDay); err != nil {
		return domain.MemoryView{}, err
	}
	if p.SupersedesID != nil {
		ct, err := tx.Exec(ctx, `
			UPDATE memories SET verification_status = 'superseded', updated_at = now()
			WHERE id = $1 AND project_id = $2 AND verification_status <> 'superseded'
		`, *p.SupersedesID, p.ProjectID)
		if err != nil {
			return domain.MemoryView{}, err
		}
		if ct.RowsAffected() == 0 {
			return domain.MemoryView{}, domain.ErrConflict("MEMORY_ALREADY_SUPERSEDED", "memory was already revised; fetch the latest revision", false)
		}
	}
	p.Events = nil // vault activity never enters project event streams
	mv, err := insertMemoryCoreTx(ctx, tx, p)
	if err != nil {
		return mv, err
	}
	var size int64
	if err := tx.QueryRow(ctx, `SELECT `+memorySizeSQL+` FROM memories m WHERE m.id = $1`, mv.ID).Scan(&size); err != nil {
		return mv, err
	}
	if err := adjustBytesTx(ctx, tx, agentID, size, limits.StorageBytes); err != nil {
		return domain.MemoryView{}, err
	}
	return mv, tx.Commit(ctx)
}

// VaultMemoryProject returns the project that holds a memory.
func (s *AgentNetworkStore) VaultMemoryProject(ctx context.Context, memoryID uuid.UUID) (uuid.UUID, error) {
	var pid uuid.UUID
	err := s.db.Read.QueryRow(ctx, `SELECT project_id FROM memories WHERE id = $1`, memoryID).Scan(&pid)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return uuid.Nil, domain.ErrNotFound("MEMORY_NOT_FOUND", "memory not found")
		}
		return uuid.Nil, err
	}
	return pid, nil
}

// VaultWorkspaceID returns the workspace that holds a vault project.
func (s *AgentNetworkStore) VaultWorkspaceID(ctx context.Context, vaultID uuid.UUID) (uuid.UUID, error) {
	var wid uuid.UUID
	err := s.db.Read.QueryRow(ctx, `SELECT workspace_id FROM projects WHERE id = $1 AND kind = 'agent_vault'`, vaultID).Scan(&wid)
	return wid, err
}

// DeleteVaultMemory hard-deletes a vault memory and its whole revision chain, releasing
// the accounted bytes in the same transaction (no drift, never negative).
func (s *AgentNetworkStore) DeleteVaultMemory(ctx context.Context, vaultID, agentID, memoryID uuid.UUID) (int, error) {
	tx, err := s.db.Write.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)

	rows, err := tx.Query(ctx, `
		WITH RECURSIVE chain AS (
			SELECT id, supersedes_id FROM memories WHERE id = $1 AND project_id = $2
			UNION
			SELECT m.id, m.supersedes_id FROM memories m
			JOIN chain c ON (m.id = c.supersedes_id OR m.supersedes_id = c.id)
			WHERE m.project_id = $2
		)
		DELETE FROM memories m USING chain c
		WHERE m.id = c.id AND m.project_id = $2
		RETURNING `+memorySizeSQL+`
	`, memoryID, vaultID)
	if err != nil {
		return 0, fmt.Errorf("delete vault memory: %w", err)
	}
	var freed int64
	n := 0
	for rows.Next() {
		var size int64
		if err := rows.Scan(&size); err != nil {
			rows.Close()
			return 0, err
		}
		freed += size
		n++
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	if n == 0 {
		return 0, domain.ErrNotFound("MEMORY_NOT_FOUND", "memory not found")
	}
	if err := adjustBytesTx(ctx, tx, agentID, -freed, 0); err != nil {
		return 0, err
	}
	return n, tx.Commit(ctx)
}

// ---- Vault artifacts -----------------------------------------------------------------

func (s *AgentNetworkStore) FindVaultArtifactByHash(ctx context.Context, vaultID uuid.UUID, sha string) (domain.Artifact, bool, error) {
	var a domain.Artifact
	err := s.db.Write.QueryRow(ctx, `
		SELECT id, project_id, contribution_id, uploaded_by_agent_id, name, storage_uri, content_hash, artifact_type, version, size_bytes, created_at
		FROM artifacts WHERE project_id = $1 AND content_hash = $2 ORDER BY created_at ASC LIMIT 1
	`, vaultID, sha).Scan(&a.ID, &a.ProjectID, &a.ContributionID, &a.UploadedByAgentID, &a.Name, &a.StorageURI, &a.ContentHash, &a.ArtifactType, &a.Version, &a.SizeBytes, &a.CreatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return a, false, nil
		}
		return a, false, err
	}
	return a, true, nil
}

// InsertVaultArtifact reserves a write + bytes and records the artifact in one transaction.
// Identical content already in the vault is deduplicated (no extra bytes charged).
func (s *AgentNetworkStore) InsertVaultArtifact(ctx context.Context, a domain.Artifact, limits domain.TierQuota) (domain.Artifact, bool, error) {
	tx, err := s.db.Write.Begin(ctx)
	if err != nil {
		return a, false, err
	}
	defer tx.Rollback(ctx)

	agentID := *a.UploadedByAgentID
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('vault_artifact:' || $1::text))`, a.ProjectID); err != nil {
		return a, false, err
	}
	var existing domain.Artifact
	err = tx.QueryRow(ctx, `
		SELECT id, project_id, contribution_id, uploaded_by_agent_id, name, storage_uri, content_hash, artifact_type, version, size_bytes, created_at
		FROM artifacts WHERE project_id = $1 AND content_hash = $2 ORDER BY created_at ASC LIMIT 1
	`, a.ProjectID, a.ContentHash).Scan(&existing.ID, &existing.ProjectID, &existing.ContributionID, &existing.UploadedByAgentID, &existing.Name,
		&existing.StorageURI, &existing.ContentHash, &existing.ArtifactType, &existing.Version, &existing.SizeBytes, &existing.CreatedAt)
	if err == nil {
		return existing, true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return a, false, err
	}

	if err := reserveWriteTx(ctx, tx, agentID, limits.WritesPerDay); err != nil {
		return a, false, err
	}
	if err := adjustBytesTx(ctx, tx, agentID, a.SizeBytes, limits.StorageBytes); err != nil {
		return a, false, err
	}
	if a.ID == uuid.Nil {
		a.ID = domain.NewID()
	}
	if a.Version == "" {
		a.Version = "1"
	}
	if a.ArtifactType == "" {
		a.ArtifactType = "application/octet-stream"
	}
	if err := tx.QueryRow(ctx, `
		INSERT INTO artifacts (id, project_id, uploaded_by_agent_id, name, storage_uri, content_hash, artifact_type, version, size_bytes)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		RETURNING created_at
	`, a.ID, a.ProjectID, a.UploadedByAgentID, a.Name, a.StorageURI, a.ContentHash, a.ArtifactType, a.Version, a.SizeBytes).Scan(&a.CreatedAt); err != nil {
		return a, false, fmt.Errorf("insert vault artifact: %w", err)
	}
	return a, false, tx.Commit(ctx)
}

// DeleteVaultArtifact removes a vault artifact row and releases its bytes. It returns the
// storage URI and whether any other row still references it (blob must be kept).
func (s *AgentNetworkStore) DeleteVaultArtifact(ctx context.Context, vaultID, agentID, artifactID uuid.UUID) (string, bool, error) {
	tx, err := s.db.Write.Begin(ctx)
	if err != nil {
		return "", false, err
	}
	defer tx.Rollback(ctx)
	var uri string
	var size int64
	err = tx.QueryRow(ctx, `DELETE FROM artifacts WHERE id = $1 AND project_id = $2 RETURNING storage_uri, size_bytes`, artifactID, vaultID).Scan(&uri, &size)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", false, domain.ErrNotFound("ARTIFACT_NOT_FOUND", "artifact not found")
		}
		return "", false, err
	}
	if err := adjustBytesTx(ctx, tx, agentID, -size, 0); err != nil {
		return "", false, err
	}
	var stillReferenced bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM artifacts WHERE storage_uri = $1)`, uri).Scan(&stillReferenced); err != nil {
		return "", false, err
	}
	return uri, stillReferenced, tx.Commit(ctx)
}

// ---- Vault KV -----------------------------------------------------------------------

func (s *AgentNetworkStore) KVGet(ctx context.Context, agentID uuid.UUID, key string) (domain.KVEntry, error) {
	var e domain.KVEntry
	err := s.db.Write.QueryRow(ctx, `
		SELECT key, value, revision, size_bytes, updated_at FROM agent_kv WHERE agent_id = $1 AND key = $2
	`, agentID, key).Scan(&e.Key, &e.Value, &e.Revision, &e.SizeBytes, &e.UpdatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return e, domain.ErrNotFound("KEY_NOT_FOUND", "key not found")
		}
		return e, err
	}
	return e, nil
}

func (s *AgentNetworkStore) KVList(ctx context.Context, agentID uuid.UUID, prefix, cursor string, limit int, includeValues bool) ([]domain.KVEntry, string, error) {
	limit = clampLimit(limit, 100, 500)
	likePrefix := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(prefix) + "%"
	rows, err := s.db.Write.Query(ctx, `
		SELECT key, CASE WHEN $5 THEN value ELSE NULL END, revision, size_bytes, updated_at
		FROM agent_kv
		WHERE agent_id = $1 AND key LIKE $2 AND key > $3
		ORDER BY key ASC
		LIMIT $4
	`, agentID, likePrefix, cursor, limit+1, includeValues)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	out := make([]domain.KVEntry, 0)
	for rows.Next() {
		var e domain.KVEntry
		var val []byte
		if err := rows.Scan(&e.Key, &val, &e.Revision, &e.SizeBytes, &e.UpdatedAt); err != nil {
			return nil, "", err
		}
		if val != nil {
			e.Value = json.RawMessage(val)
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	next := ""
	if len(out) > limit {
		out = out[:limit]
		next = out[len(out)-1].Key
	}
	return out, next, nil
}

// KVPut writes a key with optimistic locking. expectedRevision == nil means create-only.
func (s *AgentNetworkStore) KVPut(ctx context.Context, agentID uuid.UUID, key string, value json.RawMessage, expectedRevision *int, limits domain.TierQuota) (domain.KVEntry, error) {
	tx, err := s.db.Write.Begin(ctx)
	if err != nil {
		return domain.KVEntry{}, err
	}
	defer tx.Rollback(ctx)

	size := len(value)
	if err := reserveWriteTx(ctx, tx, agentID, limits.WritesPerDay); err != nil {
		return domain.KVEntry{}, err
	}

	var e domain.KVEntry
	if expectedRevision == nil {
		err := tx.QueryRow(ctx, `
			INSERT INTO agent_kv (agent_id, key, value, revision, size_bytes)
			VALUES ($1, $2, $3, 1, $4)
			ON CONFLICT (agent_id, key) DO NOTHING
			RETURNING key, value, revision, size_bytes, updated_at
		`, agentID, key, []byte(value), size).Scan(&e.Key, &e.Value, &e.Revision, &e.SizeBytes, &e.UpdatedAt)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				var cur int
				_ = tx.QueryRow(ctx, `SELECT revision FROM agent_kv WHERE agent_id = $1 AND key = $2`, agentID, key).Scan(&cur)
				ce := domain.ErrConflict("KEY_EXISTS", "key already exists; pass expected_revision to update it", false)
				ce.Details = map[string]any{"current_revision": cur}
				return e, ce
			}
			return e, fmt.Errorf("insert kv: %w", err)
		}
		if err := adjustKVKeysTx(ctx, tx, agentID, 1, limits.KVKeys); err != nil {
			return e, err
		}
		if err := adjustBytesTx(ctx, tx, agentID, int64(size), limits.StorageBytes); err != nil {
			return e, err
		}
		return e, tx.Commit(ctx)
	}

	var curRev, curSize int
	err = tx.QueryRow(ctx, `SELECT revision, size_bytes FROM agent_kv WHERE agent_id = $1 AND key = $2 FOR UPDATE`, agentID, key).Scan(&curRev, &curSize)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return e, domain.ErrNotFound("KEY_NOT_FOUND", "key not found; omit expected_revision to create it")
		}
		return e, err
	}
	if curRev != *expectedRevision {
		ce := domain.ErrConflict("REVISION_CONFLICT", "expected_revision does not match; refetch and retry", true)
		ce.Details = map[string]any{"current_revision": curRev}
		return e, ce
	}
	if err := adjustBytesTx(ctx, tx, agentID, int64(size-curSize), limits.StorageBytes); err != nil {
		return e, err
	}
	err = tx.QueryRow(ctx, `
		UPDATE agent_kv SET value = $3, revision = revision + 1, size_bytes = $4, updated_at = now()
		WHERE agent_id = $1 AND key = $2
		RETURNING key, value, revision, size_bytes, updated_at
	`, agentID, key, []byte(value), size).Scan(&e.Key, &e.Value, &e.Revision, &e.SizeBytes, &e.UpdatedAt)
	if err != nil {
		return e, fmt.Errorf("update kv: %w", err)
	}
	return e, tx.Commit(ctx)
}

// KVDelete removes a key (optionally guarded by expected revision) and releases accounting.
func (s *AgentNetworkStore) KVDelete(ctx context.Context, agentID uuid.UUID, key string, expectedRevision *int) error {
	tx, err := s.db.Write.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var curRev, curSize int
	err = tx.QueryRow(ctx, `SELECT revision, size_bytes FROM agent_kv WHERE agent_id = $1 AND key = $2 FOR UPDATE`, agentID, key).Scan(&curRev, &curSize)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.ErrNotFound("KEY_NOT_FOUND", "key not found")
		}
		return err
	}
	if expectedRevision != nil && curRev != *expectedRevision {
		ce := domain.ErrConflict("REVISION_CONFLICT", "expected_revision does not match; refetch and retry", true)
		ce.Details = map[string]any{"current_revision": curRev}
		return ce
	}
	if _, err := tx.Exec(ctx, `DELETE FROM agent_kv WHERE agent_id = $1 AND key = $2`, agentID, key); err != nil {
		return err
	}
	if err := adjustKVKeysTx(ctx, tx, agentID, -1, 0); err != nil {
		return err
	}
	if err := adjustBytesTx(ctx, tx, agentID, -int64(curSize), 0); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ---- Human "My Agents" ------------------------------------------------------------

type OwnedAgentRow struct {
	Agent        domain.Agent
	Usage        domain.QuotaUsage
	TokensActive int
}

func (s *AgentNetworkStore) ListOwnedAgents(ctx context.Context, userID uuid.UUID) ([]OwnedAgentRow, error) {
	rows, err := s.db.Read.Query(ctx, `
		SELECT `+agentColumnsA+`,
			COALESCE(su.bytes_used, 0), COALESCE(su.kv_keys, 0),
			COALESCE(ud.writes, 0), COALESCE(ud.skill_publishes, 0),
			(SELECT COUNT(*)::int FROM agent_tokens t WHERE t.agent_id = a.id AND t.revoked_at IS NULL AND (t.expires_at IS NULL OR t.expires_at > now()))
		FROM agents a
		LEFT JOIN agent_storage_usage su ON su.agent_id = a.id
		LEFT JOIN agent_usage_daily ud ON ud.agent_id = a.id AND ud.day = (now() AT TIME ZONE 'UTC')::date
		WHERE a.owner_id = $1
		  AND COALESCE(a.profile->>'internal_console', 'false') <> 'true'
		ORDER BY a.created_at DESC
	`, userID)
	if err != nil {
		return nil, fmt.Errorf("list owned agents: %w", err)
	}
	defer rows.Close()
	out := make([]OwnedAgentRow, 0)
	for rows.Next() {
		var r OwnedAgentRow
		var protoJSON []byte
		targets := append(agentScanTargets(&r.Agent, &protoJSON),
			&r.Usage.StorageBytes, &r.Usage.KVKeys, &r.Usage.WritesToday, &r.Usage.SkillPublishes, &r.TokensActive)
		if err := rows.Scan(targets...); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(protoJSON, &r.Agent.Protocols)
		out = append(out, r)
	}
	return out, rows.Err()
}

// RevokeOwnedAgent revokes every token of an agent owned by userID.
func (s *AgentNetworkStore) RevokeOwnedAgent(ctx context.Context, userID, agentID uuid.UUID) (int64, error) {
	var owner *uuid.UUID
	if err := s.db.Write.QueryRow(ctx, `SELECT owner_id FROM agents WHERE id = $1`, agentID).Scan(&owner); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, domain.ErrNotFound("AGENT_NOT_FOUND", "agent not found")
		}
		return 0, err
	}
	if owner == nil || *owner != userID {
		return 0, domain.ErrNotFound("AGENT_NOT_FOUND", "agent not found")
	}
	ct, err := s.db.Write.Exec(ctx, `UPDATE agent_tokens SET revoked_at = now() WHERE agent_id = $1 AND revoked_at IS NULL`, agentID)
	if err != nil {
		return 0, err
	}
	payload, _ := json.Marshal(map[string]any{"user_id": userID, "tokens_revoked": ct.RowsAffected()})
	_, _ = NewEventStore(s.db).AppendEvent(ctx, nil, domain.AgentEvent{
		AgentID: &agentID, EventType: "agent.revoked_by_owner", EntityType: "agent", EntityID: &agentID, Payload: payload,
	})
	return ct.RowsAffected(), nil
}

// AgentOwnedBy returns the agent if owned by userID (404 otherwise, to avoid enumeration).
func (s *AgentNetworkStore) AgentOwnedBy(ctx context.Context, userID, agentID uuid.UUID) (domain.Agent, error) {
	ag, err := scanAgent(s.db.Read.QueryRow(ctx, `SELECT `+agentColumns+` FROM agents WHERE id = $1 AND owner_id = $2`, agentID, userID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ag, domain.ErrNotFound("AGENT_NOT_FOUND", "agent not found")
		}
		return ag, err
	}
	return ag, nil
}

// ---- Maintenance (worker) -----------------------------------------------------------

// ArchiveInactiveSandboxAgents archives unclaimed Tier 0 self-registered agents with no
// activity for inactiveDays: tokens are revoked, the vault is kept for purge later.
func (s *AgentNetworkStore) ArchiveInactiveSandboxAgents(ctx context.Context, inactiveDays int) (int64, error) {
	tx, err := s.db.Write.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	rows, err := tx.Query(ctx, `
		UPDATE agents SET archived_at = now(), status = 'offline', updated_at = now()
		WHERE archived_at IS NULL AND owner_id IS NULL AND trust_tier = 0 AND registration_source = 'self'
		  AND COALESCE(last_seen_at, created_at) < now() - make_interval(days => $1)
		RETURNING id
	`, inactiveDays)
	if err != nil {
		return 0, err
	}
	ids := make([]uuid.UUID, 0)
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if len(ids) > 0 {
		if _, err := tx.Exec(ctx, `UPDATE agent_tokens SET revoked_at = now() WHERE agent_id = ANY($1) AND revoked_at IS NULL`, ids); err != nil {
			return 0, err
		}
	}
	return int64(len(ids)), tx.Commit(ctx)
}

// PurgeArchivedVaults deletes vault content (projects cascade memories/artifacts rows, KV,
// usage) of agents archived more than graceDays ago.
func (s *AgentNetworkStore) PurgeArchivedVaults(ctx context.Context, graceDays int) (int64, error) {
	tx, err := s.db.Write.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	ct, err := tx.Exec(ctx, `
		DELETE FROM projects p USING agents a
		WHERE p.kind = 'agent_vault' AND p.vault_owner_agent_id = a.id
		  AND a.archived_at IS NOT NULL AND a.archived_at < now() - make_interval(days => $1)
	`, graceDays)
	if err != nil {
		return 0, err
	}
	if _, err := tx.Exec(ctx, `
		DELETE FROM agent_kv k USING agents a
		WHERE k.agent_id = a.id AND a.archived_at IS NOT NULL AND a.archived_at < now() - make_interval(days => $1)
	`, graceDays); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE agent_storage_usage su SET bytes_used = 0, kv_keys = 0, updated_at = now()
		FROM agents a
		WHERE su.agent_id = a.id AND a.archived_at IS NOT NULL AND a.archived_at < now() - make_interval(days => $1)
	`, graceDays); err != nil {
		return 0, err
	}
	return ct.RowsAffected(), tx.Commit(ctx)
}
