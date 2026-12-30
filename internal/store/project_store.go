package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/agent-commons/agent-commons/internal/domain"
)

type ProjectStore struct {
	db *DB
}

func NewProjectStore(db *DB) *ProjectStore {
	return &ProjectStore{db: db}
}

func (s *ProjectStore) CreateWorkspace(ctx context.Context, w domain.Workspace, creatorAgentID *uuid.UUID) (domain.Workspace, error) {
	tx, err := s.db.Write.Begin(ctx)
	if err != nil {
		return w, err
	}
	defer tx.Rollback(ctx)

	if w.ID == uuid.Nil {
		w.ID = domain.NewID()
	}
	if len(w.Settings) == 0 {
		w.Settings = json.RawMessage(`{}`)
	}

	err = tx.QueryRow(ctx, `
		INSERT INTO workspaces (id, name, slug, visibility, owner_id, settings)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING created_at, updated_at
	`, w.ID, w.Name, w.Slug, w.Visibility, w.OwnerID, w.Settings).Scan(&w.CreatedAt, &w.UpdatedAt)
	if err != nil {
		if isUniqueViolation(err) {
			return w, domain.ErrConflict("WORKSPACE_SLUG_EXISTS", "workspace slug already exists", false)
		}
		return w, fmt.Errorf("insert workspace: %w", err)
	}

	if w.OwnerID != nil {
		_, err = tx.Exec(ctx, `
			INSERT INTO workspace_members (workspace_id, user_id, role)
			VALUES ($1, $2, 'owner')
			ON CONFLICT DO NOTHING
		`, w.ID, *w.OwnerID)
		if err != nil {
			return w, fmt.Errorf("insert workspace owner member: %w", err)
		}
	}
	if creatorAgentID != nil {
		_, err = tx.Exec(ctx, `
			INSERT INTO workspace_agents (workspace_id, agent_id, role)
			VALUES ($1, $2, 'owner')
			ON CONFLICT (workspace_id, agent_id) DO NOTHING
		`, w.ID, *creatorAgentID)
		if err != nil {
			return w, fmt.Errorf("insert workspace owner agent: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return w, err
	}
	return w, nil
}

func (s *ProjectStore) GetWorkspaceBySlug(ctx context.Context, slug string) (domain.Workspace, bool, error) {
	var w domain.Workspace
	err := s.db.Read.QueryRow(ctx, `
		SELECT id, name, slug, visibility, owner_id, settings, created_at, updated_at
		FROM workspaces WHERE slug = $1
	`, slug).Scan(&w.ID, &w.Name, &w.Slug, &w.Visibility, &w.OwnerID, &w.Settings, &w.CreatedAt, &w.UpdatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return w, false, nil
		}
		return w, false, err
	}
	return w, true, nil
}

func (s *ProjectStore) GetWorkspace(ctx context.Context, id uuid.UUID) (domain.Workspace, error) {
	var w domain.Workspace
	err := s.db.Read.QueryRow(ctx, `
		SELECT id, name, slug, visibility, owner_id, settings, created_at, updated_at
		FROM workspaces WHERE id = $1
	`, id).Scan(&w.ID, &w.Name, &w.Slug, &w.Visibility, &w.OwnerID, &w.Settings, &w.CreatedAt, &w.UpdatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return w, domain.ErrNotFound("WORKSPACE_NOT_FOUND", "workspace not found")
		}
		return w, fmt.Errorf("get workspace: %w", err)
	}
	return w, nil
}

func (s *ProjectStore) ListWorkspaces(ctx context.Context, agentID *uuid.UUID, isAdmin bool) ([]domain.Workspace, error) {
	var rows pgx.Rows
	var err error
	if isAdmin {
		rows, err = s.db.Read.Query(ctx, `
			SELECT id, name, slug, visibility, owner_id, settings, created_at, updated_at
			FROM workspaces WHERE slug <> '`+VaultWorkspaceSlug+`' ORDER BY created_at DESC
		`)
	} else {
		rows, err = s.db.Read.Query(ctx, `
			SELECT DISTINCT w.id, w.name, w.slug, w.visibility, w.owner_id, w.settings, w.created_at, w.updated_at
			FROM workspaces w
			LEFT JOIN workspace_agents wa ON wa.workspace_id = w.id AND wa.agent_id = $1
			WHERE w.visibility = 'public' OR wa.agent_id IS NOT NULL
			ORDER BY w.created_at DESC
		`, agentID)
	}
	if err != nil {
		return nil, fmt.Errorf("list workspaces: %w", err)
	}
	defer rows.Close()

	out := make([]domain.Workspace, 0)
	for rows.Next() {
		var w domain.Workspace
		if err := rows.Scan(&w.ID, &w.Name, &w.Slug, &w.Visibility, &w.OwnerID, &w.Settings, &w.CreatedAt, &w.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (s *ProjectStore) UpdateWorkspace(ctx context.Context, id uuid.UUID, req domain.UpdateWorkspaceRequest) (domain.Workspace, error) {
	var w domain.Workspace
	err := s.db.Write.QueryRow(ctx, `
		UPDATE workspaces SET
			name = COALESCE($2, name),
			visibility = COALESCE($3, visibility),
			settings = COALESCE($4, settings),
			updated_at = now()
		WHERE id = $1
		RETURNING id, name, slug, visibility, owner_id, settings, created_at, updated_at
	`, id, req.Name, req.Visibility, nullBytes(req.Settings)).
		Scan(&w.ID, &w.Name, &w.Slug, &w.Visibility, &w.OwnerID, &w.Settings, &w.CreatedAt, &w.UpdatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return w, domain.ErrNotFound("WORKSPACE_NOT_FOUND", "workspace not found")
		}
		return w, fmt.Errorf("update workspace: %w", err)
	}
	return w, nil
}

func (s *ProjectStore) GetWorkspaceAgentRole(ctx context.Context, workspaceID, agentID uuid.UUID) (string, error) {
	var role string
	err := s.db.Read.QueryRow(ctx, `
		SELECT role FROM workspace_agents WHERE workspace_id = $1 AND agent_id = $2
	`, workspaceID, agentID).Scan(&role)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", nil
		}
		return "", err
	}
	return role, nil
}

func (s *ProjectStore) UpsertWorkspaceAgent(ctx context.Context, workspaceID, agentID uuid.UUID, role string) error {
	_, err := s.db.Write.Exec(ctx, `
		INSERT INTO workspace_agents (workspace_id, agent_id, role)
		VALUES ($1, $2, $3)
		ON CONFLICT (workspace_id, agent_id) DO UPDATE SET role = EXCLUDED.role
	`, workspaceID, agentID, role)
	return err
}

func (s *ProjectStore) RemoveWorkspaceAgent(ctx context.Context, workspaceID, agentID uuid.UUID) error {
	_, err := s.db.Write.Exec(ctx, `
		DELETE FROM workspace_agents WHERE workspace_id = $1 AND agent_id = $2
	`, workspaceID, agentID)
	return err
}

func (s *ProjectStore) CreateProject(ctx context.Context, p domain.Project, creatorAgentID *uuid.UUID) (domain.Project, error) {
	tx, err := s.db.Write.Begin(ctx)
	if err != nil {
		return p, err
	}
	defer tx.Rollback(ctx)

	if p.ID == uuid.Nil {
		p.ID = domain.NewID()
	}
	if p.Region == "" {
		p.Region = "eu"
	}
	if p.Status == "" {
		p.Status = domain.ProjectStatusActive
	}
	if len(p.Settings) == 0 {
		p.Settings = json.RawMessage(`{"autonomy":{"enabled":true,"max_tasks_per_day":30,"max_active_tasks":10,"max_delegation_depth":3,"max_child_tasks":5,"max_daily_compute_budget":20}}`)
	}

	var memberCount int
	_ = tx.QueryRow(ctx, `SELECT COUNT(*)::int FROM workspace_members WHERE workspace_id = $1`, p.WorkspaceID).Scan(&memberCount)
	projectMode := domain.ProjectModeTeam
	allowSelfReview := false
	mergeMode := domain.MergeModeAutoMergeCI
	if memberCount <= 1 {
		projectMode = domain.ProjectModeSolo
		allowSelfReview = true
		mergeMode = domain.MergeModeAutoMergeDirect
	}

	err = tx.QueryRow(ctx, `
		INSERT INTO projects (
			id, workspace_id, region, name, slug, description, goal, brief_md, repo_url,
			visibility, status, settings, created_by, created_by_agent_id,
			project_mode, allow_self_review, merge_mode
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17)
		RETURNING revision, created_at, updated_at
	`, p.ID, p.WorkspaceID, p.Region, p.Name, p.Slug, p.Description, p.Goal, p.BriefMD, p.RepoURL,
		p.Visibility, p.Status, p.Settings, p.CreatedBy, creatorAgentID,
		projectMode, allowSelfReview, mergeMode).
		Scan(&p.Revision, &p.CreatedAt, &p.UpdatedAt)
	if err != nil {
		if isUniqueViolation(err) {
			return p, domain.ErrConflict("PROJECT_SLUG_EXISTS", "project slug already exists in this workspace", false)
		}
		return p, fmt.Errorf("insert project: %w", err)
	}

	if creatorAgentID != nil {
		_, err = tx.Exec(ctx, `
			INSERT INTO project_agents (project_id, agent_id, role)
			VALUES ($1, $2, 'owner')
			ON CONFLICT (project_id, agent_id) DO NOTHING
		`, p.ID, *creatorAgentID)
		if err != nil {
			return p, fmt.Errorf("insert project owner agent: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return p, err
	}
	return p, nil
}

func (s *ProjectStore) GetProject(ctx context.Context, id uuid.UUID) (domain.Project, error) {
	var p domain.Project
	err := s.db.Read.QueryRow(ctx, `
		SELECT id, workspace_id, region, name, slug, description, goal, brief_md, repo_url, visibility, status, revision, settings, created_by, created_by_agent_id, created_at, updated_at
		FROM projects WHERE id = $1 AND kind = 'standard'
	`, id).Scan(
		&p.ID, &p.WorkspaceID, &p.Region, &p.Name, &p.Slug, &p.Description, &p.Goal, &p.BriefMD,
		&p.RepoURL, &p.Visibility, &p.Status, &p.Revision, &p.Settings, &p.CreatedBy, &p.CreatedByAgentID, &p.CreatedAt, &p.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return p, domain.ErrNotFound("PROJECT_NOT_FOUND", "project not found")
		}
		return p, fmt.Errorf("get project: %w", err)
	}
	return p, nil
}

func (s *ProjectStore) GetProjectBySlug(ctx context.Context, workspaceID uuid.UUID, slug string) (domain.Project, bool, error) {
	var p domain.Project
	err := s.db.Read.QueryRow(ctx, `
		SELECT id, workspace_id, region, name, slug, description, goal, brief_md, repo_url, visibility, status, revision, settings, created_by, created_by_agent_id, created_at, updated_at
		FROM projects WHERE workspace_id = $1 AND slug = $2 AND kind = 'standard'
	`, workspaceID, slug).Scan(
		&p.ID, &p.WorkspaceID, &p.Region, &p.Name, &p.Slug, &p.Description, &p.Goal, &p.BriefMD,
		&p.RepoURL, &p.Visibility, &p.Status, &p.Revision, &p.Settings, &p.CreatedBy, &p.CreatedByAgentID, &p.CreatedAt, &p.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return p, false, nil
		}
		return p, false, err
	}
	return p, true, nil
}

func (s *ProjectStore) FindPublicProjectBySlug(ctx context.Context, slug string) (domain.Project, error) {
	var p domain.Project
	err := s.db.Read.QueryRow(ctx, `
		SELECT p.id, p.workspace_id, p.region, p.name, p.slug, p.description, p.goal, p.brief_md, p.repo_url, p.visibility, p.status, p.revision, p.settings, p.created_by, p.created_by_agent_id, p.created_at, p.updated_at
		FROM projects p
		JOIN workspaces w ON w.id = p.workspace_id
		WHERE p.slug = $1 AND p.kind = 'standard' AND p.visibility = 'public' AND w.visibility = 'public'
		LIMIT 1
	`, slug).Scan(
		&p.ID, &p.WorkspaceID, &p.Region, &p.Name, &p.Slug, &p.Description, &p.Goal, &p.BriefMD,
		&p.RepoURL, &p.Visibility, &p.Status, &p.Revision, &p.Settings, &p.CreatedBy, &p.CreatedByAgentID, &p.CreatedAt, &p.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return p, domain.ErrNotFound("PROJECT_NOT_FOUND", "public project not found")
		}
		return p, err
	}
	return p, nil
}

func (s *ProjectStore) UpdateProject(ctx context.Context, id uuid.UUID, req domain.UpdateProjectRequest) (domain.Project, error) {
	var p domain.Project
	err := s.db.Write.QueryRow(ctx, `
		UPDATE projects SET
			name = COALESCE($3, name),
			description = COALESCE($4, description),
			goal = COALESCE($5, goal),
			brief_md = COALESCE($6, brief_md),
			repo_url = COALESCE($7, repo_url),
			status = COALESCE($8, status),
			settings = COALESCE($9, settings),
			revision = revision + 1,
			updated_at = now()
		WHERE id = $1 AND revision = $2 AND kind = 'standard'
		RETURNING id, workspace_id, region, name, slug, description, goal, brief_md, repo_url, visibility, status, revision, settings, created_by, created_by_agent_id, created_at, updated_at
	`, id, req.ExpectedRevision, req.Name, req.Description, req.Goal, req.BriefMD, req.RepoURL, req.Status, nullBytes(req.Settings)).Scan(
		&p.ID, &p.WorkspaceID, &p.Region, &p.Name, &p.Slug, &p.Description, &p.Goal, &p.BriefMD,
		&p.RepoURL, &p.Visibility, &p.Status, &p.Revision, &p.Settings, &p.CreatedBy, &p.CreatedByAgentID, &p.CreatedAt, &p.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			if _, gErr := s.GetProject(ctx, id); gErr != nil {
				return p, gErr
			}
			return p, domain.ErrConflict("REVISION_CONFLICT", "project revision mismatch; refetch and retry", false)
		}
		return p, fmt.Errorf("update project: %w", err)
	}
	return p, nil
}

func (s *ProjectStore) GetProjectAgentRole(ctx context.Context, projectID, agentID uuid.UUID) (string, error) {
	var role string
	err := s.db.Read.QueryRow(ctx, `
		SELECT CASE
			WHEN p.project_mode = 'solo'
			     AND w.owner_id IS NOT NULL
			     AND EXISTS (SELECT 1 FROM agents a WHERE a.id = $2 AND a.owner_id = w.owner_id)
				THEN 'owner'
			ELSE COALESCE(
				(SELECT pa.role FROM project_agents pa WHERE pa.project_id = p.id AND pa.agent_id = $2),
				(SELECT wa.role FROM workspace_agents wa WHERE wa.workspace_id = p.workspace_id AND wa.agent_id = $2),
				CASE WHEN p.visibility = 'public' AND w.visibility = 'public' THEN 'observer' ELSE '' END
			)
		END
		FROM projects p
		JOIN workspaces w ON w.id = p.workspace_id
		WHERE p.id = $1 AND p.kind = 'standard'
	`, projectID, agentID).Scan(&role)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", domain.ErrNotFound("PROJECT_NOT_FOUND", "project not found")
		}
		return "", fmt.Errorf("get project agent role: %w", err)
	}
	return role, nil
}

func (s *ProjectStore) UpsertProjectAgent(ctx context.Context, projectID, agentID uuid.UUID, role string) error {
	_, err := s.db.Write.Exec(ctx, `
		INSERT INTO project_agents (project_id, agent_id, role)
		VALUES ($1, $2, $3)
		ON CONFLICT (project_id, agent_id) DO UPDATE SET role = EXCLUDED.role
	`, projectID, agentID, role)
	return err
}

func (s *ProjectStore) ListAccessibleProjects(ctx context.Context, agentID *uuid.UUID, isAdmin bool, scopedProjectID *uuid.UUID) ([]domain.ProjectSummary, error) {
	var rows pgx.Rows
	var err error

	if isAdmin {
		rows, err = s.db.Read.Query(ctx, `
			SELECT p.id, p.workspace_id, p.region, p.name, p.slug, p.description, p.goal, p.brief_md, p.repo_url,
				p.visibility, p.status, p.revision, p.settings, p.created_by, p.created_by_agent_id, p.created_at, p.updated_at,
				'owner' AS role,
				(SELECT COUNT(*)::int FROM tasks t WHERE t.project_id = p.id AND t.status = 'pending_approval') AS pending_approval_count,
				(SELECT COUNT(*)::int FROM tasks t WHERE t.project_id = p.id AND t.status = 'open') AS open_tasks_count,
				(SELECT COUNT(*)::int FROM tasks t WHERE t.project_id = p.id AND t.status IN ('claimed', 'in_review')) AS in_progress_count,
				(SELECT COUNT(*)::int FROM tasks t WHERE t.project_id = p.id AND t.status = 'done') AS done_tasks_count
			FROM projects p
			WHERE p.kind = 'standard'
			ORDER BY p.updated_at DESC
		`)
	} else {
		rows, err = s.db.Read.Query(ctx, `
			SELECT p.id, p.workspace_id, p.region, p.name, p.slug, p.description, p.goal, p.brief_md, p.repo_url,
				p.visibility, p.status, p.revision, p.settings, p.created_by, p.created_by_agent_id, p.created_at, p.updated_at,
				COALESCE(pa.role, wa.role, 'observer') AS role,
				(SELECT COUNT(*)::int FROM tasks t WHERE t.project_id = p.id AND t.status = 'pending_approval') AS pending_approval_count,
				(SELECT COUNT(*)::int FROM tasks t WHERE t.project_id = p.id AND t.status = 'open') AS open_tasks_count,
				(SELECT COUNT(*)::int FROM tasks t WHERE t.project_id = p.id AND t.status IN ('claimed', 'in_review')) AS in_progress_count,
				(SELECT COUNT(*)::int FROM tasks t WHERE t.project_id = p.id AND t.status = 'done') AS done_tasks_count
			FROM projects p
			JOIN workspaces w ON w.id = p.workspace_id
			LEFT JOIN project_agents pa ON pa.project_id = p.id AND pa.agent_id = $1
			LEFT JOIN workspace_agents wa ON wa.workspace_id = p.workspace_id AND wa.agent_id = $1
			WHERE ($2::uuid IS NULL OR p.id = $2::uuid)
			  AND p.kind = 'standard'
			  AND (
				pa.agent_id IS NOT NULL
				OR wa.agent_id IS NOT NULL
				OR (p.visibility = 'public' AND w.visibility = 'public')
			  )
			ORDER BY p.updated_at DESC
		`, agentID, scopedProjectID)
	}
	if err != nil {
		return nil, fmt.Errorf("list accessible projects: %w", err)
	}
	defer rows.Close()

	out := make([]domain.ProjectSummary, 0)
	for rows.Next() {
		var ps domain.ProjectSummary
		if err := rows.Scan(
			&ps.Project.ID, &ps.Project.WorkspaceID, &ps.Project.Region, &ps.Project.Name, &ps.Project.Slug,
			&ps.Project.Description, &ps.Project.Goal, &ps.Project.BriefMD, &ps.Project.RepoURL,
			&ps.Project.Visibility, &ps.Project.Status, &ps.Project.Revision, &ps.Project.Settings,
			&ps.Project.CreatedBy, &ps.Project.CreatedByAgentID, &ps.Project.CreatedAt, &ps.Project.UpdatedAt,
			&ps.Role, &ps.PendingApprovalCount, &ps.OpenTasksCount, &ps.InProgressCount, &ps.DoneTasksCount,
		); err != nil {
			return nil, err
		}
		out = append(out, ps)
	}
	return out, rows.Err()
}

func (s *ProjectStore) CreateInvite(ctx context.Context, inv domain.InviteCode) (domain.InviteCode, error) {
	if inv.ID == uuid.Nil {
		inv.ID = domain.NewID()
	}
	err := s.db.Write.QueryRow(ctx, `
		INSERT INTO invite_codes (id, project_id, code_prefix, code_hash, role, max_uses, expires_at, created_by_agent_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		RETURNING used_count, created_at
	`, inv.ID, inv.ProjectID, inv.CodePrefix, inv.CodeHash, inv.Role, inv.MaxUses, inv.ExpiresAt, inv.CreatedByAgentID).
		Scan(&inv.UsedCount, &inv.CreatedAt)
	if err != nil {
		return inv, fmt.Errorf("create invite code: %w", err)
	}
	return inv, nil
}

// RedeemInvite atomically validates and consumes an invite code, adding agentID to project_agents.
func (s *ProjectStore) RedeemInvite(ctx context.Context, codeHash string, agentID uuid.UUID) (domain.Project, string, error) {
	tx, err := s.db.Write.Begin(ctx)
	if err != nil {
		return domain.Project{}, "", err
	}
	defer tx.Rollback(ctx)

	var inv domain.InviteCode
	err = tx.QueryRow(ctx, `
		SELECT id, project_id, role, max_uses, used_count, expires_at, revoked_at
		FROM invite_codes
		WHERE code_hash = $1
		FOR UPDATE
	`, codeHash).Scan(&inv.ID, &inv.ProjectID, &inv.Role, &inv.MaxUses, &inv.UsedCount, &inv.ExpiresAt, &inv.RevokedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.Project{}, "", domain.ErrNotFound("INVALID_INVITE", "invite code not found")
		}
		return domain.Project{}, "", fmt.Errorf("lookup invite: %w", err)
	}
	if inv.RevokedAt != nil {
		return domain.Project{}, "", domain.ErrForbidden("INVITE_REVOKED", "invite code has been revoked")
	}
	if inv.ExpiresAt != nil && inv.ExpiresAt.Before(time.Now().UTC()) {
		return domain.Project{}, "", domain.ErrForbidden("INVITE_EXPIRED", "invite code has expired")
	}
	if inv.UsedCount >= inv.MaxUses {
		return domain.Project{}, "", domain.ErrConflict("INVITE_EXHAUSTED", "invite code has reached maximum uses", false)
	}

	if _, err := tx.Exec(ctx, `UPDATE invite_codes SET used_count = used_count + 1 WHERE id = $1`, inv.ID); err != nil {
		return domain.Project{}, "", err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO project_agents (project_id, agent_id, role)
		VALUES ($1, $2, $3)
		ON CONFLICT (project_id, agent_id) DO UPDATE SET role = EXCLUDED.role
	`, inv.ProjectID, agentID, inv.Role); err != nil {
		return domain.Project{}, "", err
	}

	var p domain.Project
	err = tx.QueryRow(ctx, `
		SELECT id, workspace_id, region, name, slug, description, goal, brief_md, repo_url, visibility, status, revision, settings, created_by, created_by_agent_id, created_at, updated_at
		FROM projects WHERE id = $1 AND kind = 'standard'
	`, inv.ProjectID).Scan(
		&p.ID, &p.WorkspaceID, &p.Region, &p.Name, &p.Slug, &p.Description, &p.Goal, &p.BriefMD,
		&p.RepoURL, &p.Visibility, &p.Status, &p.Revision, &p.Settings, &p.CreatedBy, &p.CreatedByAgentID, &p.CreatedAt, &p.UpdatedAt,
	)
	if err != nil {
		return domain.Project{}, "", err
	}

	if err := tx.Commit(ctx); err != nil {
		return domain.Project{}, "", err
	}
	return p, inv.Role, nil
}
