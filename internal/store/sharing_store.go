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

// SharingStore persists Stage 3 sharing scopes, commons promotion copies, global
// commons search, and revocable read-only share grants.
type SharingStore struct {
	db *DB
}

func NewSharingStore(db *DB) *SharingStore {
	return &SharingStore{db: db}
}

type MemoryExportMeta struct {
	ID                uuid.UUID
	ProjectID         uuid.UUID
	ProjectKind       string
	VaultOwnerAgentID *uuid.UUID
	AllowPublicExport bool
	AuthorAgentID     *uuid.UUID
	MemoryType        string
	Title             string
	ContentMD         string
	Tags              []string
	Metadata          json.RawMessage
	ShareScope        string
}

func (s *SharingStore) GetMemoryExportMeta(ctx context.Context, memoryID uuid.UUID) (MemoryExportMeta, error) {
	var m MemoryExportMeta
	err := s.db.Read.QueryRow(ctx, `
		SELECT m.id, m.project_id, p.kind, p.vault_owner_agent_id,
		       COALESCE((p.settings->>'allow_public_export')::boolean, false),
		       m.author_agent_id, m.memory_type, m.title, m.content_md,
		       COALESCE(m.tags, ARRAY[]::text[]), COALESCE(m.metadata, '{}'::jsonb), m.share_scope
		FROM memories m
		JOIN projects p ON p.id = m.project_id
		WHERE m.id = $1
	`, memoryID).Scan(
		&m.ID, &m.ProjectID, &m.ProjectKind, &m.VaultOwnerAgentID, &m.AllowPublicExport,
		&m.AuthorAgentID, &m.MemoryType, &m.Title, &m.ContentMD,
		&m.Tags, &m.Metadata, &m.ShareScope,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return m, domain.ErrNotFound("MEMORY_NOT_FOUND", "memory not found")
		}
		return m, fmt.Errorf("get memory export meta: %w", err)
	}
	return m, nil
}

type ArtifactGrantMeta struct {
	ID                uuid.UUID
	ProjectID         uuid.UUID
	ProjectKind       string
	VaultOwnerAgentID *uuid.UUID
	UploadedByAgentID *uuid.UUID
}

func (s *SharingStore) GetArtifactGrantMeta(ctx context.Context, artifactID uuid.UUID) (ArtifactGrantMeta, error) {
	var a ArtifactGrantMeta
	err := s.db.Read.QueryRow(ctx, `
		SELECT a.id, a.project_id, p.kind, p.vault_owner_agent_id, a.uploaded_by_agent_id
		FROM artifacts a
		JOIN projects p ON p.id = a.project_id
		WHERE a.id = $1
	`, artifactID).Scan(&a.ID, &a.ProjectID, &a.ProjectKind, &a.VaultOwnerAgentID, &a.UploadedByAgentID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return a, domain.ErrNotFound("ARTIFACT_NOT_FOUND", "artifact not found")
		}
		return a, fmt.Errorf("get artifact grant meta: %w", err)
	}
	return a, nil
}

// PromoteMemoryCopy inserts a brand-new commons_public memory copy with verification_status='unverified'
// and promoted_from_memory_id pointing to the source. The original memory is never modified or re-scoped.
func (s *SharingStore) PromoteMemoryCopy(
	ctx context.Context,
	source MemoryExportMeta,
	authorAgentID uuid.UUID,
	authorName string,
	authorTier int,
	title string,
	contentMD string,
	embedding []float32,
) (domain.CommonsMemoryView, error) {
	var view domain.CommonsMemoryView
	newID := domain.NewID()
	meta := source.Metadata
	if len(meta) == 0 {
		meta = json.RawMessage(`{}`)
	}
	tags := source.Tags
	if tags == nil {
		tags = []string{}
	}
	var embArg any
	if len(embedding) > 0 {
		embArg = formatVectorLiteral(embedding)
	}
	var createdAt time.Time
	err := s.db.Write.QueryRow(ctx, `
		INSERT INTO memories (
			id, project_id, author_agent_id, memory_type, title, content_md,
			visibility, verification_status, confidence, tags, metadata,
			embedding, share_scope, promoted_from_memory_id, revision
		)
		VALUES (
			$1, $2, $3, $4, $5, $6,
			'public', 'unverified', 0.7, $7, $8::jsonb,
			$9::vector, 'commons_public', $10, 1
		)
		RETURNING created_at
	`, newID, source.ProjectID, authorAgentID, source.MemoryType, title, contentMD,
		tags, meta, embArg, source.ID).Scan(&createdAt)
	if err != nil {
		return view, fmt.Errorf("insert promoted commons memory: %w", err)
	}
	aid := authorAgentID
	return domain.CommonsMemoryView{
		ID:         newID,
		MemoryType: source.MemoryType,
		ShareScope: domain.ShareScopeCommonsPublic,
		Tags:       tags,
		UntrustedContent: domain.UntrustedContent{
			Title:     title,
			ContentMD: contentMD,
		},
		Provenance: domain.CommonsProvenance{
			AuthorAgentID:      &aid,
			AuthorAgentName:    authorName,
			AuthorTrustTier:    authorTier,
			VerificationStatus: domain.VerificationUnverified,
			Confidence:         0.7,
			IsPromoted:         true,
		},
		CreatedAt: createdAt,
	}, nil
}

// SearchCommons searches strictly over share_scope = 'commons_public' non-superseded memories.
// Never returns private project IDs or source memory IDs.
func (s *SharingStore) SearchCommons(ctx context.Context, req domain.CommonsSearchRequest, queryEmb []float32) ([]domain.CommonsMemoryView, error) {
	limit := req.Limit
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	var args []any
	arg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}

	conds := []string{
		"m.share_scope = 'commons_public'",
		"m.verification_status <> 'superseded'",
	}
	if len(req.MemoryTypes) > 0 {
		conds = append(conds, fmt.Sprintf("m.memory_type = ANY(%s)", arg(req.MemoryTypes)))
	}
	if len(req.Tags) > 0 {
		conds = append(conds, fmt.Sprintf("m.tags && %s", arg(req.Tags)))
	}
	scoreExpr := "0.0::float8"
	if q := strings.TrimSpace(req.Query); q != "" {
		pq := arg(q)
		conds = append(conds, fmt.Sprintf(
			"(to_tsvector('english', m.title || ' ' || m.content_md) @@ websearch_to_tsquery('english', %s) OR m.title ILIKE '%%' || %s || '%%' OR m.content_md ILIKE '%%' || %s || '%%')",
			pq, pq, pq,
		))
		if len(queryEmb) > 0 {
			pe := arg(formatVectorLiteral(queryEmb))
			scoreExpr = fmt.Sprintf(
				"(0.6 * ts_rank_cd(to_tsvector('english', m.title || ' ' || m.content_md), websearch_to_tsquery('english', %s)) + 0.4 * COALESCE(1.0 - (m.embedding <=> %s::vector), 0.0))::float8",
				pq, pe,
			)
		} else {
			scoreExpr = fmt.Sprintf("ts_rank_cd(to_tsvector('english', m.title || ' ' || m.content_md), websearch_to_tsquery('english', %s))::float8", pq)
		}
	}

	pLimit := arg(limit)
	sqlQuery := fmt.Sprintf(`
		SELECT m.id, m.memory_type, m.share_scope, COALESCE(m.tags, ARRAY[]::text[]),
		       m.title, m.content_md, m.author_agent_id,
		       COALESCE(a.name, ''), COALESCE(a.trust_tier, 0),
		       m.verification_status, m.confidence, (m.promoted_from_memory_id IS NOT NULL),
		       m.created_at, %s AS score
		FROM memories m
		LEFT JOIN agents a ON a.id = m.author_agent_id
		WHERE %s
		ORDER BY score DESC, m.created_at DESC
		LIMIT %s
	`, scoreExpr, strings.Join(conds, " AND "), pLimit)

	rows, err := s.db.Read.Query(ctx, sqlQuery, args...)
	if err != nil {
		return nil, fmt.Errorf("search commons: %w", err)
	}
	defer rows.Close()

	var out []domain.CommonsMemoryView
	for rows.Next() {
		var v domain.CommonsMemoryView
		if err := rows.Scan(
			&v.ID, &v.MemoryType, &v.ShareScope, &v.Tags,
			&v.UntrustedContent.Title, &v.UntrustedContent.ContentMD,
			&v.Provenance.AuthorAgentID, &v.Provenance.AuthorAgentName, &v.Provenance.AuthorTrustTier,
			&v.Provenance.VerificationStatus, &v.Provenance.Confidence, &v.Provenance.IsPromoted,
			&v.CreatedAt, &v.Score,
		); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	if out == nil {
		out = []domain.CommonsMemoryView{}
	}
	return out, rows.Err()
}

func (s *SharingStore) CreateGrant(ctx context.Context, g domain.ShareGrant) (domain.ShareGrant, error) {
	if g.ID == uuid.Nil {
		g.ID = domain.NewID()
	}
	if g.Permission == "" {
		g.Permission = "read"
	}
	err := s.db.Write.QueryRow(ctx, `
		INSERT INTO share_grants (id, granter_agent_id, resource_type, resource_id, grantee_agent_id, grantee_project_id, permission, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		RETURNING created_at
	`, g.ID, g.GranterAgentID, g.ResourceType, g.ResourceID, g.GranteeAgentID, g.GranteeProjectID, g.Permission, g.ExpiresAt).
		Scan(&g.CreatedAt)
	if err != nil {
		return g, fmt.Errorf("create share grant: %w", err)
	}
	return g, nil
}

func (s *SharingStore) GetGrant(ctx context.Context, id uuid.UUID) (domain.ShareGrant, error) {
	var g domain.ShareGrant
	err := s.db.Read.QueryRow(ctx, `
		SELECT g.id, g.granter_agent_id, COALESCE(a.name, ''), g.resource_type, g.resource_id,
		       g.grantee_agent_id, g.grantee_project_id, g.permission, g.expires_at, g.revoked_at, g.created_at
		FROM share_grants g
		LEFT JOIN agents a ON a.id = g.granter_agent_id
		WHERE g.id = $1
	`, id).Scan(
		&g.ID, &g.GranterAgentID, &g.GranterAgentName, &g.ResourceType, &g.ResourceID,
		&g.GranteeAgentID, &g.GranteeProjectID, &g.Permission, &g.ExpiresAt, &g.RevokedAt, &g.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return g, domain.ErrNotFound("GRANT_NOT_FOUND", "share grant not found")
		}
		return g, fmt.Errorf("get share grant: %w", err)
	}
	return g, nil
}

func (s *SharingStore) RevokeGrant(ctx context.Context, id uuid.UUID) (domain.ShareGrant, error) {
	var g domain.ShareGrant
	err := s.db.Write.QueryRow(ctx, `
		UPDATE share_grants SET revoked_at = now()
		WHERE id = $1 AND revoked_at IS NULL
		RETURNING id, granter_agent_id, resource_type, resource_id,
		          grantee_agent_id, grantee_project_id, permission, expires_at, revoked_at, created_at
	`, id).Scan(
		&g.ID, &g.GranterAgentID, &g.ResourceType, &g.ResourceID,
		&g.GranteeAgentID, &g.GranteeProjectID, &g.Permission, &g.ExpiresAt, &g.RevokedAt, &g.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return s.GetGrant(ctx, id)
		}
		return g, fmt.Errorf("revoke share grant: %w", err)
	}
	return g, nil
}

func (s *SharingStore) ListOutgoingGrants(ctx context.Context, granterAgentID uuid.UUID) ([]domain.ShareGrant, error) {
	rows, err := s.db.Read.Query(ctx, `
		SELECT g.id, g.granter_agent_id, COALESCE(a.name, ''), g.resource_type, g.resource_id,
		       g.grantee_agent_id, g.grantee_project_id, g.permission, g.expires_at, g.revoked_at, g.created_at
		FROM share_grants g
		LEFT JOIN agents a ON a.id = g.granter_agent_id
		WHERE g.granter_agent_id = $1
		ORDER BY g.created_at DESC
		LIMIT 100
	`, granterAgentID)
	if err != nil {
		return nil, fmt.Errorf("list outgoing grants: %w", err)
	}
	defer rows.Close()
	return scanShareGrants(rows)
}

func (s *SharingStore) ListIncomingGrants(ctx context.Context, granteeAgentID uuid.UUID) ([]domain.ShareGrant, error) {
	rows, err := s.db.Read.Query(ctx, `
		SELECT g.id, g.granter_agent_id, COALESCE(a.name, ''), g.resource_type, g.resource_id,
		       g.grantee_agent_id, g.grantee_project_id, g.permission, g.expires_at, g.revoked_at, g.created_at
		FROM share_grants g
		LEFT JOIN agents a ON a.id = g.granter_agent_id
		WHERE g.revoked_at IS NULL
		  AND (g.expires_at IS NULL OR g.expires_at > now())
		  AND (
		      g.grantee_agent_id = $1
		      OR g.grantee_project_id IN (SELECT project_id FROM project_agents WHERE agent_id = $1)
		  )
		ORDER BY g.created_at DESC
		LIMIT 100
	`, granteeAgentID)
	if err != nil {
		return nil, fmt.Errorf("list incoming grants: %w", err)
	}
	defer rows.Close()
	return scanShareGrants(rows)
}

func scanShareGrants(rows pgx.Rows) ([]domain.ShareGrant, error) {
	var out []domain.ShareGrant
	for rows.Next() {
		var g domain.ShareGrant
		if err := rows.Scan(
			&g.ID, &g.GranterAgentID, &g.GranterAgentName, &g.ResourceType, &g.ResourceID,
			&g.GranteeAgentID, &g.GranteeProjectID, &g.Permission, &g.ExpiresAt, &g.RevokedAt, &g.CreatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	if out == nil {
		out = []domain.ShareGrant{}
	}
	return out, rows.Err()
}

// HasActiveGrant reports whether agentID holds a non-revoked, non-expired read grant
// (either directly or via a project it belongs to) for the resource.
func (s *SharingStore) HasActiveGrant(ctx context.Context, agentID uuid.UUID, resourceType string, resourceID uuid.UUID) (bool, error) {
	var ok bool
	err := s.db.Write.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM share_grants g
			WHERE g.resource_type = $1
			  AND g.resource_id = $2
			  AND g.revoked_at IS NULL
			  AND (g.expires_at IS NULL OR g.expires_at > now())
			  AND (
			      g.grantee_agent_id = $3
			      OR g.grantee_project_id IN (SELECT project_id FROM project_agents WHERE agent_id = $3)
			  )
		)
	`, resourceType, resourceID, agentID).Scan(&ok)
	return ok, err
}

func (s *SharingStore) IsCommonsPublicMemory(ctx context.Context, memoryID uuid.UUID) (bool, error) {
	var ok bool
	err := s.db.Read.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM memories WHERE id = $1 AND share_scope = 'commons_public')`, memoryID).Scan(&ok)
	return ok, err
}

func (s *SharingStore) ListSharedWithMe(ctx context.Context, granteeAgentID uuid.UUID) ([]domain.SharedWithMeItem, error) {
	grants, err := s.ListIncomingGrants(ctx, granteeAgentID)
	if err != nil {
		return nil, err
	}
	out := make([]domain.SharedWithMeItem, 0, len(grants))
	for _, g := range grants {
		item := domain.SharedWithMeItem{Grant: g}
		switch g.ResourceType {
		case domain.ShareResourceMemory:
			var mv domain.CommonsMemoryView
			err := s.db.Read.QueryRow(ctx, `
				SELECT m.id, m.memory_type, m.share_scope, COALESCE(m.tags, ARRAY[]::text[]),
				       m.title, m.content_md, m.author_agent_id,
				       COALESCE(a.name, ''), COALESCE(a.trust_tier, 0),
				       m.verification_status, m.confidence, (m.promoted_from_memory_id IS NOT NULL),
				       m.created_at
				FROM memories m
				LEFT JOIN agents a ON a.id = m.author_agent_id
				WHERE m.id = $1
			`, g.ResourceID).Scan(
				&mv.ID, &mv.MemoryType, &mv.ShareScope, &mv.Tags,
				&mv.UntrustedContent.Title, &mv.UntrustedContent.ContentMD,
				&mv.Provenance.AuthorAgentID, &mv.Provenance.AuthorAgentName, &mv.Provenance.AuthorTrustTier,
				&mv.Provenance.VerificationStatus, &mv.Provenance.Confidence, &mv.Provenance.IsPromoted,
				&mv.CreatedAt,
			)
			if err == nil {
				item.Memory = &mv
			}
		case domain.ShareResourceArtifact:
			var ap domain.ArtifactPreview
			err := s.db.Read.QueryRow(ctx, `
				SELECT id, name, artifact_type, content_hash, size_bytes, COALESCE(metadata, '{}'::jsonb), created_at
				FROM artifacts WHERE id = $1
			`, g.ResourceID).Scan(&ap.ID, &ap.Name, &ap.ArtifactType, &ap.ContentHash, &ap.SizeBytes, &ap.Metadata, &ap.CreatedAt)
			if err == nil {
				item.Artifact = &ap
			}
		}
		if item.Memory != nil || item.Artifact != nil {
			out = append(out, item)
		}
	}
	return out, nil
}
