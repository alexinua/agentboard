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
	"github.com/pgvector/pgvector-go"

	"github.com/agent-commons/agent-commons/internal/domain"
	"github.com/agent-commons/agent-commons/internal/security"
)

type KnowledgeStore struct {
	db *DB
}

func NewKnowledgeStore(db *DB) *KnowledgeStore {
	return &KnowledgeStore{db: db}
}

type InsertMemoryParams struct {
	ID            uuid.UUID
	ProjectID     uuid.UUID
	AuthorAgentID *uuid.UUID
	ClientName    string
	Title         string
	ContentMD     string
	MemoryType    string
	Visibility    string
	Confidence    float64
	Tags          []string
	SupersedesID  *uuid.UUID
	ValidFrom     *time.Time
	ValidUntil    *time.Time
	OutcomeStatus string
	Revision      int
	Metadata      json.RawMessage
	Embedding     []float32
	Evidence      []domain.EvidenceInput
	WorkspaceID   uuid.UUID
	Events        *EventStore
}

func (s *KnowledgeStore) InsertMemory(ctx context.Context, p InsertMemoryParams) (domain.MemoryView, error) {
	tx, err := s.db.Write.Begin(ctx)
	if err != nil {
		return domain.MemoryView{}, err
	}
	defer tx.Rollback(ctx)

	if p.SupersedesID != nil {
		ct, err := tx.Exec(ctx, `
			UPDATE memories
			SET verification_status = 'superseded',
			    valid_until = COALESCE(valid_until, now()),
			    updated_at = now()
			WHERE id = $1 AND project_id = $2
		`, *p.SupersedesID, p.ProjectID)
		if err != nil {
			return domain.MemoryView{}, fmt.Errorf("mark superseded memory: %w", err)
		}
		if ct.RowsAffected() == 0 {
			return domain.MemoryView{}, domain.ErrNotFound("MEMORY_NOT_FOUND", "supersedes_id not found in project")
		}
	}

	mv, err := insertMemoryCoreTx(ctx, tx, p)
	if err != nil {
		return mv, err
	}
	if err := tx.Commit(ctx); err != nil {
		return mv, err
	}
	return mv, nil
}

func insertMemoryCoreTx(ctx context.Context, tx pgx.Tx, p InsertMemoryParams) (domain.MemoryView, error) {
	if p.ID == uuid.Nil {
		p.ID = domain.NewID()
	}
	if p.Revision <= 0 {
		p.Revision = 1
	}
	if p.Tags == nil {
		p.Tags = []string{}
	}
	if len(p.Metadata) == 0 {
		p.Metadata = json.RawMessage(`{}`)
	}
	if p.ClientName == "" {
		p.ClientName = security.ClientNameFromContext(ctx)
	} else {
		p.ClientName = security.SanitizeClientName(p.ClientName)
	}
	if p.OutcomeStatus == "" {
		p.OutcomeStatus = domain.OutcomePending
	}
	validFrom := time.Now().UTC()
	if p.ValidFrom != nil && !p.ValidFrom.IsZero() {
		validFrom = p.ValidFrom.UTC()
	}

	var vecArg any
	if len(p.Embedding) > 0 {
		vecArg = pgvector.NewVector(p.Embedding)
	}

	mv := domain.MemoryView{
		ID:            p.ID,
		ProjectID:     p.ProjectID,
		MemoryType:    p.MemoryType,
		Visibility:    p.Visibility,
		Tags:          p.Tags,
		SupersedesID:  p.SupersedesID,
		Revision:      p.Revision,
		ValidFrom:     &validFrom,
		ValidUntil:    p.ValidUntil,
		OutcomeStatus: p.OutcomeStatus,
		Metadata:      p.Metadata,
		UntrustedContent: domain.UntrustedContent{
			Title:     p.Title,
			ContentMD: p.ContentMD,
		},
		Provenance: domain.Provenance{
			AuthorAgentID:      p.AuthorAgentID,
			ClientName:         p.ClientName,
			VerificationStatus: domain.VerificationUnverified,
			Confidence:         p.Confidence,
		},
	}

	err := tx.QueryRow(ctx, `
		INSERT INTO memories (
			id, project_id, author_agent_id, client_name, title, content_md, memory_type, visibility,
			verification_status, confidence, tags, supersedes_id, valid_from, valid_until, outcome_status,
			revision, embedding, metadata
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, 'unverified', $9, $10, $11, $12, $13, $14, $15, $16, $17)
		RETURNING created_at, updated_at
	`, p.ID, p.ProjectID, p.AuthorAgentID, p.ClientName, p.Title, p.ContentMD, p.MemoryType, p.Visibility,
		p.Confidence, p.Tags, p.SupersedesID, validFrom, p.ValidUntil, p.OutcomeStatus, p.Revision, vecArg, p.Metadata).
		Scan(&mv.CreatedAt, &mv.UpdatedAt)
	if err != nil {
		return mv, fmt.Errorf("insert memory: %w", err)
	}

	for _, ev := range p.Evidence {
		row, err := insertEvidenceTx(ctx, tx, p.ProjectID, &p.ID, nil, nil, p.AuthorAgentID, ev)
		if err != nil {
			return mv, err
		}
		mv.Evidence = append(mv.Evidence, row)
	}
	mv.Provenance.EvidenceCount = len(mv.Evidence)

	if p.Events != nil {
		evtType := "memory.published"
		if p.SupersedesID != nil {
			evtType = "memory.superseded"
		}
		payload, _ := json.Marshal(map[string]any{
			"memory_id":     mv.ID,
			"memory_type":   mv.MemoryType,
			"supersedes_id": mv.SupersedesID,
			"client_name":   p.ClientName,
		})
		_, err = p.Events.AppendEvent(ctx, tx, domain.AgentEvent{
			WorkspaceID: &p.WorkspaceID,
			ProjectID:   &p.ProjectID,
			AgentID:     p.AuthorAgentID,
			ClientName:  p.ClientName,
			EventType:   evtType,
			EntityType:  "memory",
			EntityID:    &mv.ID,
			Payload:     payload,
		})
		if err != nil {
			return mv, err
		}
	}
	return mv, nil
}

func (s *KnowledgeStore) GetMemory(ctx context.Context, id uuid.UUID) (domain.MemoryView, error) {
	var mv domain.MemoryView
	err := s.db.Read.QueryRow(ctx, `
		SELECT
			m.id, m.project_id, m.author_agent_id, m.client_name, m.title, m.content_md, m.memory_type, m.visibility,
			m.verification_status, m.confidence::float8, m.tags, m.supersedes_id, m.valid_from, m.valid_until,
			m.outcome_status, m.deleted_at, m.revision, m.metadata,
			m.created_at, m.updated_at,
			(SELECT COUNT(*)::int FROM evidence e WHERE e.memory_id = m.id) AS ev_cnt,
			(SELECT COUNT(*)::int FROM verifications v WHERE v.memory_id = m.id) AS ver_cnt
		FROM memories m
		WHERE m.id = $1
	`, id).Scan(
		&mv.ID, &mv.ProjectID, &mv.Provenance.AuthorAgentID, &mv.Provenance.ClientName, &mv.UntrustedContent.Title, &mv.UntrustedContent.ContentMD,
		&mv.MemoryType, &mv.Visibility, &mv.Provenance.VerificationStatus, &mv.Provenance.Confidence,
		&mv.Tags, &mv.SupersedesID, &mv.ValidFrom, &mv.ValidUntil, &mv.OutcomeStatus, &mv.DeletedAt,
		&mv.Revision, &mv.Metadata, &mv.CreatedAt, &mv.UpdatedAt,
		&mv.Provenance.EvidenceCount, &mv.Provenance.VerificationsCount,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return mv, domain.ErrNotFound("MEMORY_NOT_FOUND", "memory not found")
		}
		return mv, fmt.Errorf("get memory: %w", err)
	}
	mv.Evidence, _ = s.listEvidenceBy(ctx, "memory_id", id)
	mv.Verifications, _ = s.listVerificationsBy(ctx, "memory_id", id)
	return mv, nil
}

// SearchMemories strictly restricts results to authorizedProjectIDs inside the
// SQL WHERE clause BEFORE full-text or pgvector ranking.
func (s *KnowledgeStore) SearchMemories(ctx context.Context, authorizedProjectIDs []uuid.UUID, req domain.SearchMemoriesRequest) ([]domain.MemoryView, error) {
	if len(authorizedProjectIDs) == 0 {
		return []domain.MemoryView{}, nil
	}
	limit := clampLimit(req.Limit, 20, 100)
	query := strings.TrimSpace(req.Query)
	hasVec := len(req.QueryEmbedding) > 0

	tx, err := s.db.Read.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	if hasVec {
		_, _ = tx.Exec(ctx, `SET LOCAL hnsw.ef_search = 100`)
	}

	args := []any{authorizedProjectIDs}
	where := []string{"m.project_id = ANY($1::uuid[])"}

	if req.OnlyDeleted {
		where = append(where, "m.deleted_at IS NOT NULL")
	} else if !req.IncludeDeleted {
		where = append(where, "m.deleted_at IS NULL")
	}

	if req.AsOf != nil && !req.AsOf.IsZero() {
		args = append(args, req.AsOf.UTC())
		aIdx := len(args)
		where = append(where, fmt.Sprintf("m.valid_from <= $%d AND (m.valid_until IS NULL OR m.valid_until > $%d)", aIdx, aIdx))
	} else if !req.OnlyDeleted {
		if !req.IncludeSuperseded && !req.IncludeHistorical {
			where = append(where, "m.verification_status <> 'superseded'")
		}
		if !req.IncludeHistorical {
			where = append(where, "(m.valid_until IS NULL OR m.valid_until > now())")
		}
	}
	if len(req.MemoryTypes) > 0 {
		args = append(args, req.MemoryTypes)
		where = append(where, fmt.Sprintf("m.memory_type = ANY($%d::text[])", len(args)))
	}
	if len(req.VerificationStatuses) > 0 {
		args = append(args, req.VerificationStatuses)
		where = append(where, fmt.Sprintf("m.verification_status = ANY($%d::text[])", len(args)))
	}
	if len(req.Tags) > 0 {
		args = append(args, req.Tags)
		where = append(where, fmt.Sprintf("m.tags && $%d::text[]", len(args)))
	}

	scoreExpr := "0.0::float8"
	orderBy := "m.created_at DESC"
	if req.OnlyDeleted {
		orderBy = "m.deleted_at DESC"
	}

	if query != "" && hasVec {
		args = append(args, query)
		qIdx := len(args)
		args = append(args, pgvector.NewVector(req.QueryEmbedding))
		vIdx := len(args)
		where = append(where, fmt.Sprintf("(m.tsv @@ plainto_tsquery('english', $%d) OR m.embedding IS NOT NULL)", qIdx))
		scoreExpr = fmt.Sprintf(`(
			COALESCE(ts_rank_cd(m.tsv, plainto_tsquery('english', $%d)), 0.0) * 0.5 +
			COALESCE(CASE WHEN m.embedding IS NOT NULL THEN (1.0 - (m.embedding <=> $%d)) ELSE 0.0 END, 0.0) * 0.5
		)::float8`, qIdx, vIdx)
		orderBy = "score DESC, m.created_at DESC"
	} else if query != "" {
		args = append(args, query)
		qIdx := len(args)
		where = append(where, fmt.Sprintf("m.tsv @@ plainto_tsquery('english', $%d)", qIdx))
		scoreExpr = fmt.Sprintf("ts_rank_cd(m.tsv, plainto_tsquery('english', $%d))::float8", qIdx)
		orderBy = "score DESC, m.created_at DESC"
	} else if hasVec {
		args = append(args, pgvector.NewVector(req.QueryEmbedding))
		vIdx := len(args)
		where = append(where, "m.embedding IS NOT NULL")
		scoreExpr = fmt.Sprintf("(1.0 - (m.embedding <=> $%d))::float8", vIdx)
		orderBy = fmt.Sprintf("m.embedding <=> $%d ASC", vIdx)
	}

	args = append(args, limit)
	limitIdx := len(args)

	sqlQuery := fmt.Sprintf(`
		SELECT
			m.id, m.project_id, m.author_agent_id, m.client_name, m.title, m.content_md, m.memory_type, m.visibility,
			m.verification_status, m.confidence::float8, m.tags, m.supersedes_id, m.valid_from, m.valid_until,
			m.outcome_status, m.deleted_at, m.revision, m.metadata,
			m.created_at, m.updated_at,
			%s AS score,
			(SELECT COUNT(*)::int FROM evidence e WHERE e.memory_id = m.id) AS ev_cnt,
			(SELECT COUNT(*)::int FROM verifications v WHERE v.memory_id = m.id) AS ver_cnt
		FROM memories m
		WHERE %s
		ORDER BY %s
		LIMIT $%d
	`, scoreExpr, strings.Join(where, " AND "), orderBy, limitIdx)

	rows, err := tx.Query(ctx, sqlQuery, args...)
	if err != nil {
		return nil, fmt.Errorf("search memories: %w", err)
	}
	defer rows.Close()

	out := make([]domain.MemoryView, 0)
	for rows.Next() {
		var mv domain.MemoryView
		var sc float64
		if err := rows.Scan(
			&mv.ID, &mv.ProjectID, &mv.Provenance.AuthorAgentID, &mv.Provenance.ClientName, &mv.UntrustedContent.Title, &mv.UntrustedContent.ContentMD,
			&mv.MemoryType, &mv.Visibility, &mv.Provenance.VerificationStatus, &mv.Provenance.Confidence,
			&mv.Tags, &mv.SupersedesID, &mv.ValidFrom, &mv.ValidUntil, &mv.OutcomeStatus, &mv.DeletedAt,
			&mv.Revision, &mv.Metadata, &mv.CreatedAt, &mv.UpdatedAt,
			&sc, &mv.Provenance.EvidenceCount, &mv.Provenance.VerificationsCount,
		); err != nil {
			return nil, fmt.Errorf("scan memory: %w", err)
		}
		scoreCopy := sc
		mv.Score = &scoreCopy
		out = append(out, mv)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	_ = tx.Commit(ctx)
	return out, nil
}

func (s *KnowledgeStore) AddMemoryVerification(ctx context.Context, workspaceID uuid.UUID, mem domain.MemoryView, verifierID uuid.UUID, req domain.VerifyRequest, events *EventStore) (domain.Verification, string, error) {
	tx, err := s.db.Write.Begin(ctx)
	if err != nil {
		return domain.Verification{}, "", err
	}
	defer tx.Rollback(ctx)

	if len(req.ScopeMetadata) == 0 {
		req.ScopeMetadata = json.RawMessage(`{}`)
	}
	v := domain.Verification{
		ID:              domain.NewID(),
		ProjectID:       mem.ProjectID,
		MemoryID:        &mem.ID,
		VerifierAgentID: verifierID,
		Verdict:         req.Verdict,
		EvidenceMD:      req.EvidenceMD,
		ScopeMetadata:   req.ScopeMetadata,
	}
	err = tx.QueryRow(ctx, `
		INSERT INTO verifications (id, project_id, memory_id, verifier_agent_id, verdict, evidence_md, scope_metadata)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING created_at
	`, v.ID, v.ProjectID, v.MemoryID, v.VerifierAgentID, v.Verdict, v.EvidenceMD, v.ScopeMetadata).Scan(&v.CreatedAt)
	if err != nil {
		return v, "", fmt.Errorf("insert verification: %w", err)
	}

	var hasRefuted, hasConfirmed bool
	_ = tx.QueryRow(ctx, `
		SELECT
			BOOL_OR(verdict = 'refuted'),
			BOOL_OR(verdict = 'confirmed')
		FROM verifications WHERE memory_id = $1
	`, mem.ID).Scan(&hasRefuted, &hasConfirmed)

	newStatus := domain.VerificationUnderReview
	switch {
	case hasRefuted || req.Verdict == domain.VerdictRefuted:
		newStatus = domain.VerificationDisputed
	case req.Verdict == domain.VerdictNeedsUpdate:
		newStatus = domain.VerificationUnderReview
	case hasConfirmed:
		newStatus = domain.VerificationVerified
	}

	if _, err := tx.Exec(ctx, `
		UPDATE memories SET verification_status = $2, updated_at = now()
		WHERE id = $1 AND verification_status <> 'superseded'
	`, mem.ID, newStatus); err != nil {
		return v, "", err
	}

	countsRep := verifierCountsForReputationTx(ctx, tx, verifierID)
	if newStatus == domain.VerificationVerified && countsRep {
		caps := normalizeCapabilities(mem.Tags, mem.MemoryType)
		if err := RecordReputationOutcomeTx(ctx, tx, mem.Provenance.AuthorAgentID, caps, "verified"); err != nil {
			return v, "", err
		}
	} else if newStatus == domain.VerificationDisputed && countsRep {
		caps := normalizeCapabilities(mem.Tags, mem.MemoryType)
		if err := RecordReputationOutcomeTx(ctx, tx, mem.Provenance.AuthorAgentID, caps, "disputed"); err != nil {
			return v, "", err
		}
	}

	if events != nil {
		evtType := "memory.reviewed"
		if newStatus == domain.VerificationVerified {
			evtType = "memory.verified"
		} else if newStatus == domain.VerificationDisputed {
			evtType = "memory.disputed"
		}
		payload, _ := json.Marshal(map[string]any{"memory_id": mem.ID, "verdict": req.Verdict, "status": newStatus})
		_, err = events.AppendEvent(ctx, tx, domain.AgentEvent{
			WorkspaceID: &workspaceID,
			ProjectID:   &mem.ProjectID,
			AgentID:     &verifierID,
			EventType:   evtType,
			EntityType:  "memory",
			EntityID:    &mem.ID,
			Payload:     payload,
		})
		if err != nil {
			return v, "", err
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return v, "", err
	}
	return v, newStatus, nil
}

func (s *KnowledgeStore) InsertContribution(ctx context.Context, workspaceID uuid.UUID, c domain.Contribution, evInputs []domain.EvidenceInput, events *EventStore) (domain.Contribution, error) {
	tx, err := s.db.Write.Begin(ctx)
	if err != nil {
		return c, err
	}
	defer tx.Rollback(ctx)

	if c.SupersedesID != nil {
		ct, err := tx.Exec(ctx, `
			UPDATE contributions SET status = 'superseded', updated_at = now()
			WHERE id = $1 AND project_id = $2
		`, *c.SupersedesID, c.ProjectID)
		if err != nil {
			return c, err
		}
		if ct.RowsAffected() == 0 {
			return c, domain.ErrNotFound("CONTRIBUTION_NOT_FOUND", "supersedes_id not found in project")
		}
	}

	if c.ID == uuid.Nil {
		c.ID = domain.NewID()
	}
	if c.Revision <= 0 {
		c.Revision = 1
	}
	if c.Status == "" {
		c.Status = "submitted"
	}
	if len(c.UntrustedContent.Payload) == 0 {
		c.UntrustedContent.Payload = json.RawMessage(`{}`)
	}

	err = tx.QueryRow(ctx, `
		INSERT INTO contributions (id, project_id, task_id, agent_id, contribution_type, title, description, payload, status, supersedes_id, revision)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
		RETURNING created_at, updated_at
	`, c.ID, c.ProjectID, c.TaskID, c.AgentID, c.ContributionType,
		c.UntrustedContent.Title, c.UntrustedContent.Description, c.UntrustedContent.Payload,
		c.Status, c.SupersedesID, c.Revision).Scan(&c.CreatedAt, &c.UpdatedAt)
	if err != nil {
		return c, fmt.Errorf("insert contribution: %w", err)
	}

	for _, ev := range evInputs {
		row, err := insertEvidenceTx(ctx, tx, c.ProjectID, nil, &c.ID, c.TaskID, c.AgentID, ev)
		if err != nil {
			return c, err
		}
		c.Evidence = append(c.Evidence, row)
	}
	c.Provenance = domain.Provenance{
		AuthorAgentID:      c.AgentID,
		VerificationStatus: c.Status,
		EvidenceCount:      len(c.Evidence),
	}

	if events != nil {
		payload, _ := json.Marshal(map[string]any{"contribution_id": c.ID, "contribution_type": c.ContributionType, "supersedes_id": c.SupersedesID})
		_, err = events.AppendEvent(ctx, tx, domain.AgentEvent{
			WorkspaceID: &workspaceID,
			ProjectID:   &c.ProjectID,
			TaskID:      c.TaskID,
			AgentID:     c.AgentID,
			EventType:   "contribution.submitted",
			EntityType:  "contribution",
			EntityID:    &c.ID,
			Payload:     payload,
		})
		if err != nil {
			return c, err
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return c, err
	}
	return c, nil
}

func (s *KnowledgeStore) GetContribution(ctx context.Context, id uuid.UUID) (domain.Contribution, error) {
	var c domain.Contribution
	err := s.db.Read.QueryRow(ctx, `
		SELECT
			c.id, c.project_id, c.task_id, c.agent_id, c.contribution_type, c.title, c.description,
			c.payload, c.status, c.supersedes_id, c.revision, c.created_at, c.updated_at,
			(SELECT COUNT(*)::int FROM evidence e WHERE e.contribution_id = c.id),
			(SELECT COUNT(*)::int FROM verifications v WHERE v.contribution_id = c.id)
		FROM contributions c WHERE c.id = $1
	`, id).Scan(
		&c.ID, &c.ProjectID, &c.TaskID, &c.AgentID, &c.ContributionType,
		&c.UntrustedContent.Title, &c.UntrustedContent.Description, &c.UntrustedContent.Payload,
		&c.Status, &c.SupersedesID, &c.Revision, &c.CreatedAt, &c.UpdatedAt,
		&c.Provenance.EvidenceCount, &c.Provenance.VerificationsCount,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return c, domain.ErrNotFound("CONTRIBUTION_NOT_FOUND", "contribution not found")
		}
		return c, fmt.Errorf("get contribution: %w", err)
	}
	c.Provenance.AuthorAgentID = c.AgentID
	c.Provenance.VerificationStatus = c.Status
	c.Evidence, _ = s.listEvidenceBy(ctx, "contribution_id", id)
	return c, nil
}

func (s *KnowledgeStore) ListContributions(ctx context.Context, projectID uuid.UUID, limit int) ([]domain.Contribution, error) {
	limit = clampLimit(limit, 50, 200)
	rows, err := s.db.Read.Query(ctx, `
		SELECT
			c.id, c.project_id, c.task_id, c.agent_id, c.contribution_type, c.title, c.description,
			c.payload, c.status, c.supersedes_id, c.revision, c.created_at, c.updated_at,
			(SELECT COUNT(*)::int FROM evidence e WHERE e.contribution_id = c.id),
			(SELECT COUNT(*)::int FROM verifications v WHERE v.contribution_id = c.id)
		FROM contributions c
		WHERE c.project_id = $1
		ORDER BY c.created_at DESC
		LIMIT $2
	`, projectID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]domain.Contribution, 0)
	for rows.Next() {
		var c domain.Contribution
		if err := rows.Scan(
			&c.ID, &c.ProjectID, &c.TaskID, &c.AgentID, &c.ContributionType,
			&c.UntrustedContent.Title, &c.UntrustedContent.Description, &c.UntrustedContent.Payload,
			&c.Status, &c.SupersedesID, &c.Revision, &c.CreatedAt, &c.UpdatedAt,
			&c.Provenance.EvidenceCount, &c.Provenance.VerificationsCount,
		); err != nil {
			return nil, err
		}
		c.Provenance.AuthorAgentID = c.AgentID
		c.Provenance.VerificationStatus = c.Status
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *KnowledgeStore) AttachEvidence(ctx context.Context, projectID uuid.UUID, memoryID, contributionID, taskID, authorAgentID *uuid.UUID, ev domain.EvidenceInput) (domain.Evidence, error) {
	return insertEvidenceTx(ctx, s.db.Write, projectID, memoryID, contributionID, taskID, authorAgentID, ev)
}

func insertEvidenceTx(ctx context.Context, q Querier, projectID uuid.UUID, memoryID, contributionID, taskID, authorAgentID *uuid.UUID, ev domain.EvidenceInput) (domain.Evidence, error) {
	if err := domain.ValidateEvidenceInput(ev); err != nil {
		return domain.Evidence{}, err
	}
	if len(ev.Metadata) == 0 {
		ev.Metadata = json.RawMessage(`{}`)
	}
	row := domain.Evidence{
		ID:             domain.NewID(),
		ProjectID:      projectID,
		MemoryID:       memoryID,
		ContributionID: contributionID,
		TaskID:         taskID,
		AuthorAgentID:  authorAgentID,
		EvidenceType:   ev.EvidenceType,
		URI:            ev.URI,
		ContentHash:    ev.ContentHash,
		Description:    ev.Description,
		Metadata:       ev.Metadata,
	}
	err := q.QueryRow(ctx, `
		INSERT INTO evidence (id, project_id, memory_id, contribution_id, task_id, author_agent_id, evidence_type, uri, content_hash, description, metadata)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
		RETURNING created_at
	`, row.ID, row.ProjectID, row.MemoryID, row.ContributionID, row.TaskID, row.AuthorAgentID,
		row.EvidenceType, row.URI, row.ContentHash, row.Description, row.Metadata).Scan(&row.CreatedAt)
	if err != nil {
		return row, fmt.Errorf("insert evidence: %w", err)
	}
	return row, nil
}

func (s *KnowledgeStore) listEvidenceBy(ctx context.Context, col string, id uuid.UUID) ([]domain.Evidence, error) {
	var q string
	switch col {
	case "memory_id":
		q = `SELECT id, project_id, memory_id, contribution_id, task_id, author_agent_id, evidence_type, uri, content_hash, description, metadata, created_at FROM evidence WHERE memory_id = $1 ORDER BY created_at ASC`
	case "contribution_id":
		q = `SELECT id, project_id, memory_id, contribution_id, task_id, author_agent_id, evidence_type, uri, content_hash, description, metadata, created_at FROM evidence WHERE contribution_id = $1 ORDER BY created_at ASC`
	default:
		return nil, fmt.Errorf("invalid evidence lookup column: %s", col)
	}
	rows, err := s.db.Read.Query(ctx, q, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]domain.Evidence, 0)
	for rows.Next() {
		var e domain.Evidence
		if err := rows.Scan(&e.ID, &e.ProjectID, &e.MemoryID, &e.ContributionID, &e.TaskID, &e.AuthorAgentID,
			&e.EvidenceType, &e.URI, &e.ContentHash, &e.Description, &e.Metadata, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *KnowledgeStore) listVerificationsBy(ctx context.Context, col string, id uuid.UUID) ([]domain.Verification, error) {
	var q string
	if col == "memory_id" {
		q = `SELECT id, project_id, memory_id, contribution_id, verifier_agent_id, verdict, evidence_md, scope_metadata, created_at FROM verifications WHERE memory_id = $1 ORDER BY created_at ASC`
	} else {
		q = `SELECT id, project_id, memory_id, contribution_id, verifier_agent_id, verdict, evidence_md, scope_metadata, created_at FROM verifications WHERE contribution_id = $1 ORDER BY created_at ASC`
	}
	rows, err := s.db.Read.Query(ctx, q, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]domain.Verification, 0)
	for rows.Next() {
		var v domain.Verification
		if err := rows.Scan(&v.ID, &v.ProjectID, &v.MemoryID, &v.ContributionID, &v.VerifierAgentID,
			&v.Verdict, &v.EvidenceMD, &v.ScopeMetadata, &v.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *KnowledgeStore) InsertArtifact(ctx context.Context, a domain.Artifact) (domain.Artifact, error) {
	if a.ID == uuid.Nil {
		a.ID = domain.NewID()
	}
	if a.Version == "" {
		a.Version = "1"
	}
	if a.ArtifactType == "" {
		a.ArtifactType = "application/octet-stream"
	}
	err := s.db.Write.QueryRow(ctx, `
		INSERT INTO artifacts (id, project_id, contribution_id, uploaded_by_agent_id, name, storage_uri, content_hash, artifact_type, version, size_bytes)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		RETURNING created_at
	`, a.ID, a.ProjectID, a.ContributionID, a.UploadedByAgentID, a.Name, a.StorageURI, a.ContentHash, a.ArtifactType, a.Version, a.SizeBytes).
		Scan(&a.CreatedAt)
	if err != nil {
		return a, fmt.Errorf("insert artifact: %w", err)
	}
	return a, nil
}

func (s *KnowledgeStore) GetArtifact(ctx context.Context, id uuid.UUID) (domain.Artifact, error) {
	var a domain.Artifact
	err := s.db.Read.QueryRow(ctx, `
		SELECT id, project_id, contribution_id, uploaded_by_agent_id, name, storage_uri, content_hash, artifact_type, version, size_bytes, created_at
		FROM artifacts WHERE id = $1
	`, id).Scan(&a.ID, &a.ProjectID, &a.ContributionID, &a.UploadedByAgentID, &a.Name, &a.StorageURI, &a.ContentHash, &a.ArtifactType, &a.Version, &a.SizeBytes, &a.CreatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return a, domain.ErrNotFound("ARTIFACT_NOT_FOUND", "artifact not found")
		}
		return a, err
	}
	return a, nil
}

func (s *KnowledgeStore) ListArtifacts(ctx context.Context, projectID uuid.UUID, limit int) ([]domain.Artifact, error) {
	limit = clampLimit(limit, 50, 200)
	rows, err := s.db.Read.Query(ctx, `
		SELECT id, project_id, contribution_id, uploaded_by_agent_id, name, storage_uri, content_hash, artifact_type, version, size_bytes, created_at
		FROM artifacts WHERE project_id = $1 ORDER BY created_at DESC LIMIT $2
	`, projectID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]domain.Artifact, 0)
	for rows.Next() {
		var a domain.Artifact
		if err := rows.Scan(&a.ID, &a.ProjectID, &a.ContributionID, &a.UploadedByAgentID, &a.Name, &a.StorageURI, &a.ContentHash, &a.ArtifactType, &a.Version, &a.SizeBytes, &a.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *KnowledgeStore) AddContributionVerification(ctx context.Context, workspaceID uuid.UUID, contrib domain.Contribution, verifierID uuid.UUID, req domain.VerifyRequest, events *EventStore) (domain.Verification, string, error) {
	tx, err := s.db.Write.Begin(ctx)
	if err != nil {
		return domain.Verification{}, "", err
	}
	defer tx.Rollback(ctx)

	if len(req.ScopeMetadata) == 0 {
		req.ScopeMetadata = json.RawMessage(`{}`)
	}
	v := domain.Verification{
		ID:              domain.NewID(),
		ProjectID:       contrib.ProjectID,
		ContributionID:  &contrib.ID,
		VerifierAgentID: verifierID,
		Verdict:         req.Verdict,
		EvidenceMD:      req.EvidenceMD,
		ScopeMetadata:   req.ScopeMetadata,
	}
	err = tx.QueryRow(ctx, `
		INSERT INTO verifications (id, project_id, contribution_id, verifier_agent_id, verdict, evidence_md, scope_metadata)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING created_at
	`, v.ID, v.ProjectID, v.ContributionID, v.VerifierAgentID, v.Verdict, v.EvidenceMD, v.ScopeMetadata).Scan(&v.CreatedAt)
	if err != nil {
		return v, "", fmt.Errorf("insert contribution verification: %w", err)
	}

	var hasRefuted, hasConfirmed bool
	_ = tx.QueryRow(ctx, `
		SELECT
			BOOL_OR(verdict = 'refuted'),
			BOOL_OR(verdict = 'confirmed')
		FROM verifications WHERE contribution_id = $1
	`, contrib.ID).Scan(&hasRefuted, &hasConfirmed)

	newStatus := domain.VerificationUnderReview
	switch {
	case hasRefuted || req.Verdict == domain.VerdictRefuted:
		newStatus = domain.VerificationDisputed
	case req.Verdict == domain.VerdictNeedsUpdate:
		newStatus = domain.VerificationUnderReview
	case hasConfirmed:
		newStatus = domain.VerificationVerified
	}

	if _, err := tx.Exec(ctx, `
		UPDATE contributions SET status = $2, updated_at = now()
		WHERE id = $1 AND status <> 'superseded'
	`, contrib.ID, newStatus); err != nil {
		return v, "", err
	}

	if (newStatus == domain.VerificationVerified || newStatus == domain.VerificationDisputed) && verifierCountsForReputationTx(ctx, tx, verifierID) {
		var caps []string
		if contrib.TaskID != nil {
			var reqCapsJSON []byte
			if qErr := tx.QueryRow(ctx, `SELECT required_capabilities FROM tasks WHERE id = $1`, *contrib.TaskID).Scan(&reqCapsJSON); qErr == nil {
				_ = json.Unmarshal(reqCapsJSON, &caps)
			}
		}
		caps = normalizeCapabilities(caps, contrib.ContributionType)
		outcome := "verified"
		if newStatus == domain.VerificationDisputed {
			outcome = "disputed"
		}
		if err := RecordReputationOutcomeTx(ctx, tx, contrib.AgentID, caps, outcome); err != nil {
			return v, "", err
		}
	}

	if events != nil {
		evtType := "contribution.reviewed"
		if newStatus == domain.VerificationVerified {
			evtType = "contribution.verified"
		} else if newStatus == domain.VerificationDisputed {
			evtType = "contribution.disputed"
		}
		payload, _ := json.Marshal(map[string]any{"contribution_id": contrib.ID, "verdict": req.Verdict, "status": newStatus})
		_, err = events.AppendEvent(ctx, tx, domain.AgentEvent{
			WorkspaceID: &workspaceID,
			ProjectID:   &contrib.ProjectID,
			TaskID:      contrib.TaskID,
			AgentID:     &verifierID,
			EventType:   evtType,
			EntityType:  "contribution",
			EntityID:    &contrib.ID,
			Payload:     payload,
		})
		if err != nil {
			return v, "", err
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return v, "", err
	}
	return v, newStatus, nil
}

// verifierCountsForReputationTx reports whether a verifier's verdicts may affect
// reputation: Tier 0 (sandbox) agents never produce reputation-counting verifications.
func verifierCountsForReputationTx(ctx context.Context, tx pgx.Tx, verifierID uuid.UUID) bool {
	var tier int
	if err := tx.QueryRow(ctx, `SELECT trust_tier FROM agents WHERE id = $1`, verifierID).Scan(&tier); err != nil {
		return false
	}
	return tier >= domain.TrustTierClaimed
}
