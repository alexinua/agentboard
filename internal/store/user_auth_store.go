package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/agent-commons/agent-commons/internal/domain"
)

type UserAuthStore struct {
	db *DB
}

func NewUserAuthStore(db *DB) *UserAuthStore {
	return &UserAuthStore{db: db}
}

var nonSlugChars = regexp.MustCompile(`[^a-z0-9]+`)

func slugifyName(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	s = nonSlugChars.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	if s == "" {
		s = "workspace"
	}
	if len(s) > 32 {
		s = strings.Trim(s[:32], "-")
	}
	return s
}

func (s *UserAuthStore) ensureUserWorkspaceAndAgentTx(ctx context.Context, tx pgx.Tx, u *domain.User) (domain.Workspace, error) {
	var ws domain.Workspace
	if u.DefaultWorkspaceID != nil {
		err := tx.QueryRow(ctx, `
			SELECT id, name, slug, visibility, owner_id, settings, created_at, updated_at
			FROM workspaces WHERE id = $1
		`, *u.DefaultWorkspaceID).Scan(&ws.ID, &ws.Name, &ws.Slug, &ws.Visibility, &ws.OwnerID, &ws.Settings, &ws.CreatedAt, &ws.UpdatedAt)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return ws, fmt.Errorf("load default workspace: %w", err)
		}
		if err == pgx.ErrNoRows {
			u.DefaultWorkspaceID = nil
		}
	}

	if u.DefaultWorkspaceID == nil {
		wsID := domain.NewID()
		short := strings.ReplaceAll(wsID.String(), "-", "")
		if len(short) > 6 {
			short = short[len(short)-6:]
		}
		ws = domain.Workspace{
			ID:         wsID,
			Name:       u.DisplayName + "'s Workspace",
			Slug:       slugifyName(u.DisplayName) + "-" + short,
			Visibility: domain.VisibilityPrivate,
			OwnerID:    &u.ID,
			Settings:   json.RawMessage(`{}`),
		}
		err := tx.QueryRow(ctx, `
			INSERT INTO workspaces (id, name, slug, visibility, owner_id, settings)
			VALUES ($1, $2, $3, $4, $5, $6)
			RETURNING created_at, updated_at
		`, ws.ID, ws.Name, ws.Slug, ws.Visibility, ws.OwnerID, ws.Settings).Scan(&ws.CreatedAt, &ws.UpdatedAt)
		if err != nil {
			return ws, fmt.Errorf("create default workspace: %w", err)
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO workspace_members (workspace_id, user_id, role)
			VALUES ($1, $2, 'owner')
			ON CONFLICT DO NOTHING
		`, ws.ID, u.ID); err != nil {
			return ws, fmt.Errorf("insert workspace member: %w", err)
		}
		u.DefaultWorkspaceID = &ws.ID
	}

	if u.OwnerAgentID == nil {
		agID := domain.NewID()
		profile := json.RawMessage(`{"internal_console":true}`)
		if _, err := tx.Exec(ctx, `
			INSERT INTO agents (id, owner_id, name, description, status, protocols, profile, trust_tier, registration_source)
			VALUES ($1, $2, $3, $4, 'available', '["rest"]'::jsonb, $5, 1, 'admin')
		`, agID, u.ID, u.DisplayName+" (Console)", "Human web console session actor", profile); err != nil {
			return ws, fmt.Errorf("create console agent: %w", err)
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO workspace_agents (workspace_id, agent_id, role)
			VALUES ($1, $2, 'owner')
			ON CONFLICT (workspace_id, agent_id) DO UPDATE SET role = 'owner'
		`, ws.ID, agID); err != nil {
			return ws, fmt.Errorf("attach console agent to workspace: %w", err)
		}
		u.OwnerAgentID = &agID
	} else {
		_, _ = tx.Exec(ctx, `
			INSERT INTO workspace_agents (workspace_id, agent_id, role)
			VALUES ($1, $2, 'owner')
			ON CONFLICT (workspace_id, agent_id) DO UPDATE SET role = 'owner'
		`, ws.ID, *u.OwnerAgentID)
	}

	if _, err := tx.Exec(ctx, `
		UPDATE users SET default_workspace_id = $2, owner_agent_id = $3 WHERE id = $1
	`, u.ID, u.DefaultWorkspaceID, u.OwnerAgentID); err != nil {
		return ws, fmt.Errorf("update user defaults: %w", err)
	}
	return ws, nil
}

func (s *UserAuthStore) CreateEmailUser(ctx context.Context, email, displayName, passwordHash string) (domain.User, domain.Workspace, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	displayName = strings.TrimSpace(displayName)
	if displayName == "" {
		displayName = strings.Split(email, "@")[0]
	}
	tx, err := s.db.Write.Begin(ctx)
	if err != nil {
		return domain.User{}, domain.Workspace{}, err
	}
	defer tx.Rollback(ctx)

	u := domain.User{
		ID:          domain.NewID(),
		Email:       email,
		DisplayName: displayName,
	}
	err = tx.QueryRow(ctx, `
		INSERT INTO users (id, email, display_name, password_hash)
		VALUES ($1, $2, $3, $4)
		RETURNING created_at
	`, u.ID, u.Email, u.DisplayName, passwordHash).Scan(&u.CreatedAt)
	if err != nil {
		if isUniqueViolation(err) {
			return u, domain.Workspace{}, domain.ErrConflict("EMAIL_EXISTS", "an account with this email already exists", false)
		}
		return u, domain.Workspace{}, fmt.Errorf("insert email user: %w", err)
	}

	ws, err := s.ensureUserWorkspaceAndAgentTx(ctx, tx, &u)
	if err != nil {
		return u, ws, err
	}
	if err := tx.Commit(ctx); err != nil {
		return u, ws, err
	}
	return u, ws, nil
}

func (s *UserAuthStore) GetUserWithPasswordByEmail(ctx context.Context, email string) (domain.User, domain.Workspace, string, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	tx, err := s.db.Write.Begin(ctx)
	if err != nil {
		return domain.User{}, domain.Workspace{}, "", err
	}
	defer tx.Rollback(ctx)

	var u domain.User
	var pwHash string
	err = tx.QueryRow(ctx, `
		SELECT id, email, display_name, avatar_url, default_workspace_id, owner_agent_id, created_at, COALESCE(password_hash, '')
		FROM users WHERE email = $1
	`, email).Scan(&u.ID, &u.Email, &u.DisplayName, &u.AvatarURL, &u.DefaultWorkspaceID, &u.OwnerAgentID, &u.CreatedAt, &pwHash)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return u, domain.Workspace{}, "", domain.ErrUnauthorized("INVALID_CREDENTIALS", "invalid email or password")
		}
		return u, domain.Workspace{}, "", err
	}
	ws, err := s.ensureUserWorkspaceAndAgentTx(ctx, tx, &u)
	if err != nil {
		return u, ws, "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return u, ws, "", err
	}
	return u, ws, pwHash, nil
}

func (s *UserAuthStore) UpsertOAuthUser(ctx context.Context, provider, subject, email, displayName, avatarURL string, emailVerified bool) (domain.User, domain.Workspace, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	displayName = strings.TrimSpace(displayName)
	if displayName == "" {
		if email != "" {
			displayName = strings.Split(email, "@")[0]
		} else {
			displayName = provider + "-user"
		}
	}

	tx, err := s.db.Write.Begin(ctx)
	if err != nil {
		return domain.User{}, domain.Workspace{}, err
	}
	defer tx.Rollback(ctx)

	var u domain.User
	var found bool

	// 1. Existing federated identity
	var userID uuid.UUID
	err = tx.QueryRow(ctx, `
		SELECT user_id FROM user_identities WHERE provider = $1 AND provider_subject = $2
	`, provider, subject).Scan(&userID)
	if err == nil {
		err = tx.QueryRow(ctx, `
			SELECT id, email, display_name, avatar_url, default_workspace_id, owner_agent_id, created_at
			FROM users WHERE id = $1
		`, userID).Scan(&u.ID, &u.Email, &u.DisplayName, &u.AvatarURL, &u.DefaultWorkspaceID, &u.OwnerAgentID, &u.CreatedAt)
		if err != nil {
			return u, domain.Workspace{}, fmt.Errorf("load oauth user: %w", err)
		}
		if avatarURL != "" && u.AvatarURL == "" {
			_, _ = tx.Exec(ctx, `UPDATE users SET avatar_url = $2 WHERE id = $1`, u.ID, avatarURL)
			u.AvatarURL = avatarURL
		}
		found = true
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return u, domain.Workspace{}, fmt.Errorf("lookup user_identity: %w", err)
	}

	// 2. Email-verified account link
	if !found && emailVerified && email != "" {
		err = tx.QueryRow(ctx, `
			SELECT id, email, display_name, avatar_url, default_workspace_id, owner_agent_id, created_at
			FROM users WHERE email = $1
		`, email).Scan(&u.ID, &u.Email, &u.DisplayName, &u.AvatarURL, &u.DefaultWorkspaceID, &u.OwnerAgentID, &u.CreatedAt)
		if err == nil {
			if _, err := tx.Exec(ctx, `
				INSERT INTO user_identities (id, user_id, provider, provider_subject, email)
				VALUES ($1, $2, $3, $4, $5)
				ON CONFLICT (provider, provider_subject) DO NOTHING
			`, domain.NewID(), u.ID, provider, subject, email); err != nil {
				return u, domain.Workspace{}, fmt.Errorf("link user_identity: %w", err)
			}
			if avatarURL != "" && u.AvatarURL == "" {
				_, _ = tx.Exec(ctx, `UPDATE users SET avatar_url = $2 WHERE id = $1`, u.ID, avatarURL)
				u.AvatarURL = avatarURL
			}
			found = true
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return u, domain.Workspace{}, fmt.Errorf("lookup user by email: %w", err)
		}
	}

	// 3. New user
	if !found {
		if email == "" {
			return u, domain.Workspace{}, domain.ErrValidation("EMAIL_REQUIRED", "OAuth provider did not return an email address")
		}
		u = domain.User{
			ID:          domain.NewID(),
			Email:       email,
			DisplayName: displayName,
			AvatarURL:   avatarURL,
		}
		err = tx.QueryRow(ctx, `
			INSERT INTO users (id, email, display_name, avatar_url)
			VALUES ($1, $2, $3, $4)
			RETURNING created_at
		`, u.ID, u.Email, u.DisplayName, u.AvatarURL).Scan(&u.CreatedAt)
		if err != nil {
			if isUniqueViolation(err) {
				return u, domain.Workspace{}, domain.ErrConflict("EMAIL_EXISTS", "an account with this email already exists with an unverified provider claim", false)
			}
			return u, domain.Workspace{}, fmt.Errorf("insert oauth user: %w", err)
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO user_identities (id, user_id, provider, provider_subject, email)
			VALUES ($1, $2, $3, $4, $5)
		`, domain.NewID(), u.ID, provider, subject, email); err != nil {
			return u, domain.Workspace{}, fmt.Errorf("insert user_identity: %w", err)
		}
	}

	ws, err := s.ensureUserWorkspaceAndAgentTx(ctx, tx, &u)
	if err != nil {
		return u, ws, err
	}
	if err := tx.Commit(ctx); err != nil {
		return u, ws, err
	}
	return u, ws, nil
}

func (s *UserAuthStore) CreateSession(ctx context.Context, userID uuid.UUID, tokenHash string, expiresAt time.Time) error {
	_, err := s.db.Write.Exec(ctx, `
		INSERT INTO user_sessions (id, user_id, token_hash, expires_at)
		VALUES ($1, $2, $3, $4)
	`, domain.NewID(), userID, tokenHash, expiresAt)
	if err != nil {
		return fmt.Errorf("create user session: %w", err)
	}
	return nil
}

func (s *UserAuthStore) LookupSession(ctx context.Context, tokenHash string) (domain.User, domain.Agent, error) {
	var u domain.User
	var ag domain.Agent
	var protoJSON []byte
	err := s.db.Read.QueryRow(ctx, `
		SELECT
			u.id, u.email, u.display_name, u.avatar_url, u.default_workspace_id, u.owner_agent_id, u.created_at,
			a.id, a.owner_id, a.name, a.description, a.status, a.protocols, a.profile, a.created_at, a.updated_at,
			a.trust_tier, a.registration_source
		FROM user_sessions s
		JOIN users u ON u.id = s.user_id
		JOIN agents a ON a.id = u.owner_agent_id
		WHERE s.token_hash = $1
		  AND s.revoked_at IS NULL
		  AND s.expires_at > now()
	`, tokenHash).Scan(
		&u.ID, &u.Email, &u.DisplayName, &u.AvatarURL, &u.DefaultWorkspaceID, &u.OwnerAgentID, &u.CreatedAt,
		&ag.ID, &ag.OwnerID, &ag.Name, &ag.Description, &ag.Status, &protoJSON, &ag.Profile, &ag.CreatedAt, &ag.UpdatedAt,
		&ag.TrustTier, &ag.RegistrationSource,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return u, ag, domain.ErrUnauthorized("INVALID_SESSION", "session is invalid or expired")
		}
		return u, ag, fmt.Errorf("lookup session: %w", err)
	}
	_ = json.Unmarshal(protoJSON, &ag.Protocols)
	return u, ag, nil
}

func (s *UserAuthStore) RevokeSession(ctx context.Context, tokenHash string) error {
	_, err := s.db.Write.Exec(ctx, `
		UPDATE user_sessions SET revoked_at = now() WHERE token_hash = $1 AND revoked_at IS NULL
	`, tokenHash)
	return err
}

func (s *UserAuthStore) CreateWorkspaceInvite(ctx context.Context, inv domain.WorkspaceInvite) (domain.WorkspaceInvite, error) {
	if inv.ID == uuid.Nil {
		inv.ID = domain.NewID()
	}
	err := s.db.Write.QueryRow(ctx, `
		INSERT INTO workspace_invites (id, workspace_id, owner_user_id, code_prefix, code_hash, role, max_uses, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		RETURNING used_count, created_at
	`, inv.ID, inv.WorkspaceID, inv.OwnerUserID, inv.CodePrefix, inv.CodeHash, inv.Role, inv.MaxUses, inv.ExpiresAt).
		Scan(&inv.UsedCount, &inv.CreatedAt)
	if err != nil {
		return inv, fmt.Errorf("create workspace invite: %w", err)
	}
	return inv, nil
}

func (s *UserAuthStore) ClaimWorkspaceWithInvite(
	ctx context.Context,
	codeHash string,
	agent domain.Agent,
	capabilities []string,
	token domain.AgentToken,
) (domain.Agent, domain.AgentToken, domain.Workspace, string, error) {
	tx, err := s.db.Write.Begin(ctx)
	if err != nil {
		return agent, token, domain.Workspace{}, "", fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx)

	var inv domain.WorkspaceInvite
	err = tx.QueryRow(ctx, `
		SELECT id, workspace_id, owner_user_id, role, max_uses, used_count, expires_at, revoked_at
		FROM workspace_invites
		WHERE code_hash = $1
		FOR UPDATE
	`, codeHash).Scan(&inv.ID, &inv.WorkspaceID, &inv.OwnerUserID, &inv.Role, &inv.MaxUses, &inv.UsedCount, &inv.ExpiresAt, &inv.RevokedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return agent, token, domain.Workspace{}, "", domain.ErrNotFound("INVALID_INVITE", "workspace invite code not found")
		}
		return agent, token, domain.Workspace{}, "", fmt.Errorf("lookup workspace invite: %w", err)
	}
	if inv.RevokedAt != nil {
		return agent, token, domain.Workspace{}, "", domain.ErrForbidden("INVITE_REVOKED", "workspace invite code has been revoked")
	}
	if inv.ExpiresAt != nil && inv.ExpiresAt.Before(time.Now().UTC()) {
		return agent, token, domain.Workspace{}, "", domain.ErrForbidden("INVITE_EXPIRED", "workspace invite code has expired")
	}
	if inv.UsedCount >= inv.MaxUses {
		return agent, token, domain.Workspace{}, "", domain.ErrConflict("INVITE_EXHAUSTED", "workspace invite code has reached maximum uses", false)
	}

	var ws domain.Workspace
	err = tx.QueryRow(ctx, `
		SELECT id, name, slug, visibility, owner_id, settings, created_at, updated_at
		FROM workspaces WHERE id = $1
	`, inv.WorkspaceID).Scan(&ws.ID, &ws.Name, &ws.Slug, &ws.Visibility, &ws.OwnerID, &ws.Settings, &ws.CreatedAt, &ws.UpdatedAt)
	if err != nil {
		return agent, token, ws, "", fmt.Errorf("load invited workspace: %w", err)
	}

	if _, err := tx.Exec(ctx, `UPDATE workspace_invites SET used_count = used_count + 1 WHERE id = $1`, inv.ID); err != nil {
		return agent, token, ws, "", err
	}

	agent.OwnerID = &inv.OwnerUserID
	agent.RegistrationSource = domain.RegistrationSourceWorkspaceInvite
	agent.TrustTier = domain.TrustTierClaimed
	if err := insertAgentTx(ctx, tx, &agent); err != nil {
		return agent, token, ws, "", err
	}

	caps, err := replaceCapabilitiesTx(ctx, tx, agent.ID, capabilities)
	if err != nil {
		return agent, token, ws, "", err
	}
	agent.Capabilities = caps

	token.ScopeType = domain.ScopePersonal
	token.ScopedProjectID = nil
	token.ScopedTaskID = nil
	token, err = insertTokenTx(ctx, tx, token, agent.ID)
	if err != nil {
		return agent, token, ws, "", err
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO workspace_agents (workspace_id, agent_id, role)
		VALUES ($1, $2, $3)
		ON CONFLICT (workspace_id, agent_id) DO UPDATE SET role = EXCLUDED.role
	`, ws.ID, agent.ID, inv.Role); err != nil {
		return agent, token, ws, "", err
	}

	payload, _ := json.Marshal(map[string]any{"role": inv.Role, "via": "workspace_invite"})
	if _, err := NewEventStore(s.db).AppendEvent(ctx, tx, domain.AgentEvent{
		WorkspaceID: &ws.ID,
		AgentID:     &agent.ID,
		EventType:   "workspace.agent_joined",
		EntityType:  "agent",
		EntityID:    &agent.ID,
		Payload:     payload,
	}); err != nil {
		return agent, token, ws, "", err
	}

	if err := tx.Commit(ctx); err != nil {
		return agent, token, ws, "", fmt.Errorf("commit claim workspace: %w", err)
	}
	return agent, token, ws, inv.Role, nil
}

func (s *UserAuthStore) GetWorkspace(ctx context.Context, workspaceID uuid.UUID) (domain.Workspace, error) {
	var ws domain.Workspace
	err := s.db.Read.QueryRow(ctx, `
		SELECT id, name, slug, visibility, owner_id, settings, created_at, updated_at
		FROM workspaces WHERE id = $1
	`, workspaceID).Scan(&ws.ID, &ws.Name, &ws.Slug, &ws.Visibility, &ws.OwnerID, &ws.Settings, &ws.CreatedAt, &ws.UpdatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ws, domain.ErrNotFound("WORKSPACE_NOT_FOUND", "workspace not found")
		}
		return ws, err
	}
	return ws, nil
}

func (s *UserAuthStore) ListWorkspaceBots(ctx context.Context, workspaceID uuid.UUID) ([]domain.Agent, error) {
	rows, err := s.db.Read.Query(ctx, `
		SELECT `+agentColumnsA+`
		FROM workspace_agents wa
		JOIN agents a ON a.id = wa.agent_id
		WHERE wa.workspace_id = $1
		  AND COALESCE(a.profile->>'internal_console', 'false') <> 'true'
		ORDER BY a.created_at DESC
	`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]domain.Agent, 0)
	for rows.Next() {
		ag, err := scanAgent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, ag)
	}
	return out, rows.Err()
}

// DeleteUserAccount permanently erases a user account and all exclusively owned data
// (solo workspaces, projects, tasks, memories, artifacts, owned agents, sessions, OAuth
// identities, and matching contact inquiries) in a single transaction.
// Shared workspaces with other human members have ownership transferred to the next
// remaining owner/admin/member instead of being deleted.
// Returns deletion counts plus artifact storage URIs to remove from blob storage after commit.
func (s *UserAuthStore) DeleteUserAccount(ctx context.Context, userID uuid.UUID) (domain.DeleteAccountResponse, []string, error) {
	var res domain.DeleteAccountResponse

	tx, err := s.db.Write.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return res, nil, fmt.Errorf("begin delete user account tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var (
		userEmail    string
		ownerAgentID *uuid.UUID
	)
	err = tx.QueryRow(ctx, `
		SELECT email, owner_agent_id
		FROM users
		WHERE id = $1
		FOR UPDATE
	`, userID).Scan(&userEmail, &ownerAgentID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return res, nil, domain.ErrNotFound("USER_NOT_FOUND", "user account not found")
		}
		return res, nil, fmt.Errorf("lock user for deletion: %w", err)
	}

	// 1. Inspect workspaces owned by this user: transfer shared workspaces, mark solo ones for deletion.
	wsRows, err := tx.Query(ctx, `
		SELECT id FROM workspaces WHERE owner_id = $1 ORDER BY id FOR UPDATE
	`, userID)
	if err != nil {
		return res, nil, fmt.Errorf("list owned workspaces: %w", err)
	}
	var ownedWorkspaceIDs []uuid.UUID
	for wsRows.Next() {
		var wsID uuid.UUID
		if err := wsRows.Scan(&wsID); err != nil {
			wsRows.Close()
			return res, nil, err
		}
		ownedWorkspaceIDs = append(ownedWorkspaceIDs, wsID)
	}
	wsRows.Close()
	if err := wsRows.Err(); err != nil {
		return res, nil, err
	}

	var soloWorkspaceIDs []uuid.UUID
	for _, wsID := range ownedWorkspaceIDs {
		var nextOwner uuid.UUID
		err := tx.QueryRow(ctx, `
			SELECT user_id
			FROM workspace_members
			WHERE workspace_id = $1 AND user_id <> $2
			ORDER BY CASE role WHEN 'owner' THEN 0 WHEN 'admin' THEN 1 ELSE 2 END, created_at ASC
			LIMIT 1
		`, wsID, userID).Scan(&nextOwner)
		if err == nil {
			if _, err := tx.Exec(ctx, `UPDATE workspaces SET owner_id = $2, updated_at = now() WHERE id = $1`, wsID, nextOwner); err != nil {
				return res, nil, fmt.Errorf("transfer workspace ownership: %w", err)
			}
			if _, err := tx.Exec(ctx, `UPDATE workspace_members SET role = 'owner' WHERE workspace_id = $1 AND user_id = $2`, wsID, nextOwner); err != nil {
				return res, nil, fmt.Errorf("promote next workspace owner: %w", err)
			}
			res.WorkspacesTransferred++
		} else if errors.Is(err, pgx.ErrNoRows) {
			soloWorkspaceIDs = append(soloWorkspaceIDs, wsID)
		} else {
			return res, nil, fmt.Errorf("check remaining workspace members: %w", err)
		}
	}

	// 2. Collect all agents owned by this user (including their internal console agent) and their personal vault projects.
	agRows, err := tx.Query(ctx, `
		SELECT id, vault_project_id
		FROM agents
		WHERE owner_id = $1 OR ($2::uuid IS NOT NULL AND id = $2)
		FOR UPDATE
	`, userID, ownerAgentID)
	if err != nil {
		return res, nil, fmt.Errorf("list owned agents: %w", err)
	}
	var (
		ownedAgentIDs   []uuid.UUID
		vaultProjectIDs []uuid.UUID
	)
	for agRows.Next() {
		var (
			agID    uuid.UUID
			vaultID *uuid.UUID
		)
		if err := agRows.Scan(&agID, &vaultID); err != nil {
			agRows.Close()
			return res, nil, err
		}
		ownedAgentIDs = append(ownedAgentIDs, agID)
		if vaultID != nil {
			vaultProjectIDs = append(vaultProjectIDs, *vaultID)
		}
	}
	agRows.Close()
	if err := agRows.Err(); err != nil {
		return res, nil, err
	}

	// 3. Collect all project IDs that will be deleted (projects in solo workspaces + agent vault projects).
	projSeen := make(map[uuid.UUID]struct{})
	var projectIDsToDelete []uuid.UUID
	addProjectID := func(pid uuid.UUID) {
		if _, ok := projSeen[pid]; !ok {
			projSeen[pid] = struct{}{}
			projectIDsToDelete = append(projectIDsToDelete, pid)
		}
	}
	if len(soloWorkspaceIDs) > 0 {
		pRows, err := tx.Query(ctx, `SELECT id FROM projects WHERE workspace_id = ANY($1)`, soloWorkspaceIDs)
		if err != nil {
			return res, nil, fmt.Errorf("list solo workspace projects: %w", err)
		}
		for pRows.Next() {
			var pid uuid.UUID
			if err := pRows.Scan(&pid); err != nil {
				pRows.Close()
				return res, nil, err
			}
			addProjectID(pid)
		}
		pRows.Close()
		if err := pRows.Err(); err != nil {
			return res, nil, err
		}
	}
	for _, vid := range vaultProjectIDs {
		addProjectID(vid)
	}

	// 4. Collect artifact storage URIs to delete from blob storage after commit.
	var artifactURIs []string
	if len(projectIDsToDelete) > 0 {
		aRows, err := tx.Query(ctx, `
			SELECT DISTINCT storage_uri
			FROM artifacts
			WHERE project_id = ANY($1) AND storage_uri <> ''
		`, projectIDsToDelete)
		if err != nil {
			return res, nil, fmt.Errorf("collect artifact storage uris: %w", err)
		}
		for aRows.Next() {
			var uri string
			if err := aRows.Scan(&uri); err != nil {
				aRows.Close()
				return res, nil, err
			}
			artifactURIs = append(artifactURIs, uri)
		}
		aRows.Close()
		if err := aRows.Err(); err != nil {
			return res, nil, err
		}
	}

	// 5. Break circular references on users before cascading deletes.
	if _, err := tx.Exec(ctx, `UPDATE users SET default_workspace_id = NULL, owner_agent_id = NULL WHERE id = $1`, userID); err != nil {
		return res, nil, fmt.Errorf("clear user references: %w", err)
	}

	// 6. Delete solo workspaces (cascades projects, tasks, comments, memories, artifacts, webhooks, invites, subscriptions, events).
	if len(soloWorkspaceIDs) > 0 {
		tag, err := tx.Exec(ctx, `DELETE FROM workspaces WHERE id = ANY($1)`, soloWorkspaceIDs)
		if err != nil {
			return res, nil, fmt.Errorf("delete solo workspaces: %w", err)
		}
		res.WorkspacesDeleted = int(tag.RowsAffected())
	}

	// 7. Delete any personal vault projects not already removed with solo workspaces.
	if len(vaultProjectIDs) > 0 {
		if _, err := tx.Exec(ctx, `DELETE FROM projects WHERE id = ANY($1)`, vaultProjectIDs); err != nil {
			return res, nil, fmt.Errorf("delete vault projects: %w", err)
		}
	}

	// 8. Delete owned agents (cascades tokens, KV, claims, share grants, skills).
	if len(ownedAgentIDs) > 0 {
		tag, err := tx.Exec(ctx, `DELETE FROM agents WHERE id = ANY($1)`, ownedAgentIDs)
		if err != nil {
			return res, nil, fmt.Errorf("delete owned agents: %w", err)
		}
		res.AgentsDeleted = int(tag.RowsAffected())
	}

	// 9. Clean up empty credit accounts belonging to deleted agents/projects (preserving any double-entry ledger integrity).
	if len(ownedAgentIDs) > 0 || len(projectIDsToDelete) > 0 {
		if _, err := tx.Exec(ctx, `
			DELETE FROM credit_accounts ca
			WHERE ((ca.owner_type = 'agent' AND ca.owner_id = ANY($1))
			    OR (ca.owner_type = 'project_escrow' AND ca.owner_id = ANY($2)))
			  AND NOT EXISTS (SELECT 1 FROM ledger_entries le WHERE le.account_id = ca.id)
		`, ownedAgentIDs, projectIDsToDelete); err != nil {
			return res, nil, fmt.Errorf("cleanup empty credit accounts: %w", err)
		}
	}

	// 10. Remove any contact form inquiries submitted from this account's email address.
	if strings.TrimSpace(userEmail) != "" {
		if _, err := tx.Exec(ctx, `DELETE FROM contact_messages WHERE LOWER(email) = LOWER($1)`, userEmail); err != nil {
			return res, nil, fmt.Errorf("delete user contact messages: %w", err)
		}
	}

	// 11. Delete the user record (cascades user_sessions, user_identities, remaining workspace_members).
	if _, err := tx.Exec(ctx, `DELETE FROM users WHERE id = $1`, userID); err != nil {
		return res, nil, fmt.Errorf("delete user: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return res, nil, fmt.Errorf("commit delete user account: %w", err)
	}

	res.Deleted = true
	return res, artifactURIs, nil
}
