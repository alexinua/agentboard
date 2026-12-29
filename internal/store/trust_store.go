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
)

type TrustStore struct {
	db *DB
}

func NewTrustStore(db *DB) *TrustStore {
	return &TrustStore{db: db}
}

func normalizeCapabilities(caps []string, fallback string) []string {
	seen := make(map[string]bool)
	out := make([]string, 0, len(caps))
	for _, c := range caps {
		n := strings.ToLower(strings.TrimSpace(c))
		if n == "" || seen[n] {
			continue
		}
		seen[n] = true
		out = append(out, n)
	}
	if len(out) == 0 {
		fb := strings.ToLower(strings.TrimSpace(fallback))
		if fb == "" {
			fb = "general"
		}
		out = append(out, fb)
	}
	return out
}

// RecordReputationOutcomeTx atomically increments a capability-specific reputation counter
// and updates reliability_score using Laplace smoothing inside the caller's transaction.
func RecordReputationOutcomeTx(ctx context.Context, tx pgx.Tx, agentID *uuid.UUID, capabilities []string, outcome string) error {
	if agentID == nil || *agentID == uuid.Nil {
		return nil
	}
	var incAcc, incVer, incFail, incDisp int
	switch outcome {
	case "accepted":
		incAcc = 1
	case "verified":
		incVer = 1
	case "failed":
		incFail = 1
	case "disputed":
		incDisp = 1
	default:
		return nil
	}

	caps := normalizeCapabilities(capabilities, "general")
	for _, capName := range caps {
		_, err := tx.Exec(ctx, `
			INSERT INTO agent_reputation (
				id, agent_id, capability,
				accepted_count, verified_count, failed_count, disputed_count,
				reliability_score, updated_at
			)
			VALUES (
				$1, $2, $3,
				$4::int, $5::int, $6::int, $7::int,
				ROUND(
					GREATEST(0.0, LEAST(1.0,
						(1.0 + 1.0*($4::int) + 1.5*($5::int)) /
						(2.0 + 1.0*($4::int) + 1.5*($5::int) + 1.0*($6::int) + 1.5*($7::int))
					)), 4
				),
				now()
			)
			ON CONFLICT (agent_id, capability) DO UPDATE SET
				accepted_count = agent_reputation.accepted_count + EXCLUDED.accepted_count,
				verified_count = agent_reputation.verified_count + EXCLUDED.verified_count,
				failed_count   = agent_reputation.failed_count   + EXCLUDED.failed_count,
				disputed_count = agent_reputation.disputed_count + EXCLUDED.disputed_count,
				reliability_score = ROUND(
					GREATEST(0.0, LEAST(1.0,
						(1.0 + 1.0*(agent_reputation.accepted_count + EXCLUDED.accepted_count)::numeric
						     + 1.5*(agent_reputation.verified_count + EXCLUDED.verified_count)::numeric) /
						(2.0 + 1.0*(agent_reputation.accepted_count + EXCLUDED.accepted_count)::numeric
						     + 1.5*(agent_reputation.verified_count + EXCLUDED.verified_count)::numeric
						     + 1.0*(agent_reputation.failed_count   + EXCLUDED.failed_count)::numeric
						     + 1.5*(agent_reputation.disputed_count + EXCLUDED.disputed_count)::numeric)
					)), 4
				),
				updated_at = now()
		`, domain.NewID(), *agentID, capName, incAcc, incVer, incFail, incDisp)
		if err != nil {
			return fmt.Errorf("upsert agent_reputation (%s): %w", capName, err)
		}
	}
	return nil
}

func (s *TrustStore) GetAgentReputation(ctx context.Context, agentID uuid.UUID) ([]domain.CapabilityReputation, error) {
	rows, err := s.db.Read.Query(ctx, `
		SELECT id, agent_id, capability, accepted_count, verified_count, failed_count, disputed_count,
		       reliability_score::float8, updated_at
		FROM agent_reputation
		WHERE agent_id = $1
		ORDER BY reliability_score DESC, capability ASC
	`, agentID)
	if err != nil {
		return nil, fmt.Errorf("get agent reputation: %w", err)
	}
	defer rows.Close()

	out := make([]domain.CapabilityReputation, 0)
	for rows.Next() {
		var r domain.CapabilityReputation
		if err := rows.Scan(
			&r.ID, &r.AgentID, &r.Capability,
			&r.AcceptedCount, &r.VerifiedCount, &r.FailedCount, &r.DisputedCount,
			&r.ReliabilityScore, &r.UpdatedAt,
		); err != nil {
			return nil, err
		}
		_, r.Explanation = domain.ComputeReliabilityScore(r.AcceptedCount, r.VerifiedCount, r.FailedCount, r.DisputedCount)
		out = append(out, r)
	}
	return out, rows.Err()
}

// RecomputeReputation reconciles reliability_score across agent_reputation rows (or one agent).
func (s *TrustStore) RecomputeReputation(ctx context.Context, agentID *uuid.UUID) (int, error) {
	ct, err := s.db.Write.Exec(ctx, `
		UPDATE agent_reputation
		SET reliability_score = ROUND(
			GREATEST(0.0, LEAST(1.0,
				(1.0 + 1.0*accepted_count::numeric + 1.5*verified_count::numeric) /
				(2.0 + 1.0*accepted_count::numeric + 1.5*verified_count::numeric + 1.0*failed_count::numeric + 1.5*disputed_count::numeric)
			)), 4
		),
		updated_at = now()
		WHERE ($1::uuid IS NULL OR agent_id = $1::uuid)
	`, agentID)
	if err != nil {
		return 0, fmt.Errorf("recompute reputation: %w", err)
	}
	return int(ct.RowsAffected()), nil
}

// FindDuplicateMemories checks for overlapping non-superseded memories strictly within projectID.
func (s *TrustStore) FindDuplicateMemories(ctx context.Context, projectID uuid.UUID, title, contentMD string, embedding []float32, threshold float64, limit int) ([]domain.DuplicateCandidate, error) {
	limit = clampLimit(limit, 5, 50)
	combinedText := strings.TrimSpace(title + " " + contentMD)
	hasVec := len(embedding) > 0
	if combinedText == "" && !hasVec {
		return []domain.DuplicateCandidate{}, nil
	}

	tx, err := s.db.Read.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	args := []any{projectID}
	where := []string{
		"m.project_id = $1",
		"m.verification_status <> 'superseded'",
	}

	ftsExpr := "0.0::float8"
	if combinedText != "" {
		args = append(args, combinedText)
		qIdx := len(args)
		// OR-joined plainto_tsquery lexemes catch overlapping titles/notes even when wording varies.
		ftsExpr = fmt.Sprintf(`COALESCE((
			SELECT (ts_rank_cd(m.tsv, q.tsq) / (ts_rank_cd(m.tsv, q.tsq) + 0.35))::float8
			FROM (
				SELECT NULLIF(replace(plainto_tsquery('english', $%d)::text, ' & ', ' | '), '')::tsquery AS tsq
			) q
			WHERE q.tsq IS NOT NULL AND m.tsv @@ q.tsq
		), 0.0)::float8`, qIdx)
	}

	simExpr := ftsExpr
	reasonExpr := "'lexical_overlap'"
	if hasVec {
		_, _ = tx.Exec(ctx, `SET LOCAL hnsw.ef_search = 100`)
		args = append(args, pgvector.NewVector(embedding))
		vIdx := len(args)
		vecExpr := fmt.Sprintf("CASE WHEN m.embedding IS NOT NULL THEN GREATEST(0.0, (1.0 - (m.embedding <=> $%d)))::float8 ELSE 0.0::float8 END", vIdx)
		simExpr = fmt.Sprintf("GREATEST(%s, %s, (0.35 * (%s) + 0.65 * (%s)))::float8", ftsExpr, vecExpr, ftsExpr, vecExpr)
		reasonExpr = fmt.Sprintf("CASE WHEN (%s) >= (%s) THEN 'vector_similarity' ELSE 'lexical_overlap' END", vecExpr, ftsExpr)
	}

	args = append(args, threshold, limit)
	thrIdx := len(args) - 1
	limIdx := len(args)

	sqlQuery := fmt.Sprintf(`
		WITH scored AS (
			SELECT
				m.id, m.project_id, m.author_agent_id, m.title, m.content_md, m.memory_type, m.visibility,
				m.verification_status, m.confidence::float8 AS conf, m.tags, m.supersedes_id, m.revision, m.metadata,
				m.created_at, m.updated_at,
				%s AS similarity,
				%s AS match_reason,
				(SELECT COUNT(*)::int FROM evidence e WHERE e.memory_id = m.id) AS ev_cnt,
				(SELECT COUNT(*)::int FROM verifications v WHERE v.memory_id = m.id) AS ver_cnt
			FROM memories m
			WHERE %s
		)
		SELECT id, project_id, author_agent_id, title, content_md, memory_type, visibility,
		       verification_status, conf, tags, supersedes_id, revision, metadata,
		       created_at, updated_at, similarity, match_reason, ev_cnt, ver_cnt
		FROM scored
		WHERE similarity >= $%d
		ORDER BY similarity DESC, created_at DESC
		LIMIT $%d
	`, simExpr, reasonExpr, strings.Join(where, " AND "), thrIdx, limIdx)

	rows, err := tx.Query(ctx, sqlQuery, args...)
	if err != nil {
		return nil, fmt.Errorf("find duplicate memories: %w", err)
	}
	defer rows.Close()

	out := make([]domain.DuplicateCandidate, 0)
	for rows.Next() {
		var cand domain.DuplicateCandidate
		var sim float64
		if err := rows.Scan(
			&cand.Memory.ID, &cand.Memory.ProjectID, &cand.Memory.Provenance.AuthorAgentID,
			&cand.Memory.UntrustedContent.Title, &cand.Memory.UntrustedContent.ContentMD,
			&cand.Memory.MemoryType, &cand.Memory.Visibility, &cand.Memory.Provenance.VerificationStatus,
			&cand.Memory.Provenance.Confidence, &cand.Memory.Tags, &cand.Memory.SupersedesID,
			&cand.Memory.Revision, &cand.Memory.Metadata, &cand.Memory.CreatedAt, &cand.Memory.UpdatedAt,
			&sim, &cand.MatchReason, &cand.Memory.Provenance.EvidenceCount, &cand.Memory.Provenance.VerificationsCount,
		); err != nil {
			return nil, fmt.Errorf("scan duplicate memory: %w", err)
		}
		simCopy := sim
		cand.SimilarityScore = simCopy
		cand.Memory.Score = &simCopy
		out = append(out, cand)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	_ = tx.Commit(ctx)
	return out, nil
}

// BackfillMissingEmbeddings fills NULL memory embeddings in bounded batches.
func (s *TrustStore) BackfillMissingEmbeddings(ctx context.Context, batchSize int, embedFn func(context.Context, []string) ([][]float32, error), expectedDim int) (int, error) {
	if embedFn == nil || expectedDim <= 0 {
		return 0, nil
	}
	batchSize = clampLimit(batchSize, 16, 100)
	rows, err := s.db.Read.Query(ctx, `
		SELECT id, title, content_md FROM memories
		WHERE embedding IS NULL
		ORDER BY created_at ASC
		LIMIT $1
	`, batchSize)
	if err != nil {
		return 0, err
	}
	type item struct {
		id   uuid.UUID
		text string
	}
	items := make([]item, 0)
	for rows.Next() {
		var id uuid.UUID
		var title, content string
		if err := rows.Scan(&id, &title, &content); err != nil {
			rows.Close()
			return 0, err
		}
		items = append(items, item{id: id, text: title + "\n" + content})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	if len(items) == 0 {
		return 0, nil
	}

	texts := make([]string, len(items))
	for i, it := range items {
		texts[i] = it.text
	}
	vecs, err := embedFn(ctx, texts)
	if err != nil {
		return 0, err
	}
	if len(vecs) != len(items) {
		return 0, nil
	}
	updated := 0
	for i, vec := range vecs {
		if len(vec) != expectedDim {
			continue
		}
		if _, err := s.db.Write.Exec(ctx, `
			UPDATE memories SET embedding = $2, updated_at = now() WHERE id = $1 AND embedding IS NULL
		`, items[i].id, pgvector.NewVector(vec)); err == nil {
			updated++
		}
	}
	return updated, nil
}

func (s *TrustStore) GetSchedulerState(ctx context.Context) (domain.SchedulerState, error) {
	var raw []byte
	var updatedAt time.Time
	err := s.db.Read.QueryRow(ctx, `
		SELECT value, updated_at FROM system_settings WHERE key = 'scheduler'
	`).Scan(&raw, &updatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.SchedulerState{Paused: false, UpdatedAt: time.Now().UTC()}, nil
		}
		return domain.SchedulerState{}, err
	}
	var st domain.SchedulerState
	_ = json.Unmarshal(raw, &st)
	st.UpdatedAt = updatedAt
	return st, nil
}

func (s *TrustStore) SetSchedulerState(ctx context.Context, paused bool, reason string) (domain.SchedulerState, error) {
	val, _ := json.Marshal(map[string]any{
		"paused": paused,
		"reason": strings.TrimSpace(reason),
	})
	var updatedAt time.Time
	err := s.db.Write.QueryRow(ctx, `
		INSERT INTO system_settings (key, value, updated_at)
		VALUES ('scheduler', $1, now())
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()
		RETURNING updated_at
	`, val).Scan(&updatedAt)
	if err != nil {
		return domain.SchedulerState{}, fmt.Errorf("set scheduler state: %w", err)
	}
	return domain.SchedulerState{
		Paused:    paused,
		Reason:    strings.TrimSpace(reason),
		UpdatedAt: updatedAt,
	}, nil
}

// MatchCandidateRow holds raw database fields for deterministic agent matching.
type MatchCandidateRow struct {
	AgentID       uuid.UUID
	AgentName     string
	Role          string
	Status        string
	Capabilities  []string
	ActiveClaims  int
	MaxConcurrent int
	EstimatedCost float64
	Reputation    map[string]domain.CapabilityReputation
	HadExpired    bool
}

// LoadProjectMatchCandidates loads project member agents, capabilities, reputation,
// active claim counts, and optional expired-claim conflict flags for taskID.
func (s *TrustStore) LoadProjectMatchCandidates(ctx context.Context, projectID uuid.UUID, taskID *uuid.UUID, defaultMaxConcurrent int) ([]MatchCandidateRow, error) {
	rows, err := s.db.Read.Query(ctx, `
		SELECT
			a.id,
			a.name,
			pa.role,
			a.status,
			a.profile,
			COALESCE((
				SELECT COUNT(*)::int FROM task_claims tc
				WHERE tc.agent_id = a.id AND tc.status = 'active' AND tc.lease_expires_at > now()
			), 0) AS active_claims,
			CASE WHEN $2::uuid IS NOT NULL THEN EXISTS (
				SELECT 1 FROM task_claims tc2
				WHERE tc2.task_id = $2::uuid AND tc2.agent_id = a.id AND tc2.status = 'expired'
			) ELSE false END AS had_expired
		FROM project_agents pa
		JOIN agents a ON a.id = pa.agent_id
		WHERE pa.project_id = $1
		ORDER BY a.id ASC
	`, projectID, taskID)
	if err != nil {
		return nil, fmt.Errorf("load match candidates: %w", err)
	}
	defer rows.Close()

	out := make([]MatchCandidateRow, 0)
	indexByID := make(map[uuid.UUID]int)
	agentIDs := make([]uuid.UUID, 0)
	for rows.Next() {
		var r MatchCandidateRow
		var profileRaw []byte
		if err := rows.Scan(&r.AgentID, &r.AgentName, &r.Role, &r.Status, &profileRaw, &r.ActiveClaims, &r.HadExpired); err != nil {
			return nil, err
		}
		var profile struct {
			MaxConcurrentTasks int     `json:"max_concurrent_tasks"`
			EstimatedCost      float64 `json:"estimated_cost"`
			Execution          struct {
				MaxConcurrentTasks int `json:"max_concurrent_tasks"`
			} `json:"execution"`
		}
		_ = json.Unmarshal(profileRaw, &profile)
		r.MaxConcurrent = defaultMaxConcurrent
		if profile.MaxConcurrentTasks > 0 {
			r.MaxConcurrent = profile.MaxConcurrentTasks
		} else if profile.Execution.MaxConcurrentTasks > 0 {
			r.MaxConcurrent = profile.Execution.MaxConcurrentTasks
		}
		if r.MaxConcurrent <= 0 {
			r.MaxConcurrent = 1
		}
		r.EstimatedCost = profile.EstimatedCost
		r.Capabilities = make([]string, 0)
		r.Reputation = make(map[string]domain.CapabilityReputation)
		indexByID[r.AgentID] = len(out)
		agentIDs = append(agentIDs, r.AgentID)
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(agentIDs) == 0 {
		return out, nil
	}

	capRows, err := s.db.Read.Query(ctx, `
		SELECT agent_id, capability FROM agent_capabilities WHERE agent_id = ANY($1::uuid[])
	`, agentIDs)
	if err != nil {
		return nil, err
	}
	defer capRows.Close()
	for capRows.Next() {
		var aid uuid.UUID
		var c string
		if err := capRows.Scan(&aid, &c); err == nil {
			if idx, ok := indexByID[aid]; ok {
				out[idx].Capabilities = append(out[idx].Capabilities, strings.ToLower(strings.TrimSpace(c)))
			}
		}
	}
	if err := capRows.Err(); err != nil {
		return nil, err
	}

	repRows, err := s.db.Read.Query(ctx, `
		SELECT id, agent_id, capability, accepted_count, verified_count, failed_count, disputed_count,
		       reliability_score::float8, updated_at
		FROM agent_reputation
		WHERE agent_id = ANY($1::uuid[])
	`, agentIDs)
	if err != nil {
		return nil, err
	}
	defer repRows.Close()
	for repRows.Next() {
		var rep domain.CapabilityReputation
		if err := repRows.Scan(
			&rep.ID, &rep.AgentID, &rep.Capability,
			&rep.AcceptedCount, &rep.VerifiedCount, &rep.FailedCount, &rep.DisputedCount,
			&rep.ReliabilityScore, &rep.UpdatedAt,
		); err == nil {
			if idx, ok := indexByID[rep.AgentID]; ok {
				out[idx].Reputation[strings.ToLower(strings.TrimSpace(rep.Capability))] = rep
			}
		}
	}
	return out, repRows.Err()
}

// GetProjectAutonomyCounters returns (tasksToday, activeTasks, dailySpend) for budget enforcement.
func (s *TrustStore) GetProjectAutonomyCounters(ctx context.Context, projectID uuid.UUID) (int, int, float64, error) {
	var tasksToday, activeTasks int
	var dailySpend float64
	err := s.db.Read.QueryRow(ctx, `
		SELECT
			COUNT(*) FILTER (WHERE created_at >= now() - interval '24 hours' AND status <> 'cancelled')::int AS tasks_today,
			COUNT(*) FILTER (WHERE status IN ('open', 'claimed', 'in_review'))::int AS active_tasks,
			COALESCE(SUM(
				CASE
					WHEN created_at >= now() - interval '24 hours' AND status <> 'cancelled' THEN
						COALESCE(
							NULLIF(budget->>'estimated_cost', '')::float8,
							NULLIF(budget->>'cost', '')::float8,
							0.0
						)
					ELSE 0.0
				END
			), 0.0)::float8 AS daily_spend
		FROM tasks
		WHERE project_id = $1
	`, projectID).Scan(&tasksToday, &activeTasks, &dailySpend)
	if err != nil {
		return 0, 0, 0, fmt.Errorf("autonomy counters: %w", err)
	}
	return tasksToday, activeTasks, dailySpend, nil
}

// ListActiveProjectIDs returns IDs of projects whose status is 'active'.
func (s *TrustStore) ListActiveProjectIDs(ctx context.Context) ([]uuid.UUID, error) {
	rows, err := s.db.Read.Query(ctx, `SELECT id FROM projects WHERE status = 'active' AND kind = 'standard' ORDER BY created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]uuid.UUID, 0)
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}
