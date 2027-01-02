package store

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/agent-commons/agent-commons/internal/domain"
	"github.com/agent-commons/agent-commons/internal/security"
)

func clientNameFromCtx(ctx context.Context) string {
	return security.ClientNameFromContext(ctx)
}

// Querier abstracts *pgxpool.Pool and pgx.Tx for transactional composition.
type Querier interface {
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

type EventStore struct {
	db *DB
}

func NewEventStore(db *DB) *EventStore {
	return &EventStore{db: db}
}

type compactNotify struct {
	Seq       int64      `json:"seq"`
	ProjectID *uuid.UUID `json:"project_id,omitempty"`
	TaskID    *uuid.UUID `json:"task_id,omitempty"`
	AgentID   *uuid.UUID `json:"agent_id,omitempty"`
	EventType string     `json:"event_type"`
}

// AppendEvent inserts into agent_events and emits a compact pg_notify message
// (<256 bytes, safely below Postgres's 8 KB limit).
func (s *EventStore) AppendEvent(ctx context.Context, q Querier, evt domain.AgentEvent) (domain.AgentEvent, error) {
	if q == nil {
		q = s.db.Write
	}
	if evt.ID == uuid.Nil {
		evt.ID = domain.NewID()
	}
	if len(evt.Payload) == 0 {
		evt.Payload = json.RawMessage(`{}`)
	}

	if evt.ClientName == "" {
		evt.ClientName = clientNameFromCtx(ctx)
	}
	err := q.QueryRow(ctx, `
		INSERT INTO agent_events (id, workspace_id, project_id, task_id, agent_id, client_name, event_type, entity_type, entity_id, payload)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		RETURNING seq, created_at
	`, evt.ID, evt.WorkspaceID, evt.ProjectID, evt.TaskID, evt.AgentID, evt.ClientName, evt.EventType, evt.EntityType, evt.EntityID, evt.Payload).
		Scan(&evt.Seq, &evt.CreatedAt)
	if err != nil {
		return evt, fmt.Errorf("insert agent_event: %w", err)
	}

	notifyBytes, err := json.Marshal(compactNotify{
		Seq:       evt.Seq,
		ProjectID: evt.ProjectID,
		TaskID:    evt.TaskID,
		AgentID:   evt.AgentID,
		EventType: evt.EventType,
	})
	if err == nil {
		_, _ = q.Exec(ctx, `SELECT pg_notify('project_events', $1)`, string(notifyBytes))
	}

	return evt, nil
}

func (s *EventStore) ListProjectEvents(ctx context.Context, projectID uuid.UUID, sinceSeq int64, limit int) ([]domain.AgentEvent, error) {
	limit = clampLimit(limit, 50, 200)
	rows, err := s.db.Read.Query(ctx, `
		SELECT seq, id, workspace_id, project_id, task_id, agent_id, client_name, event_type, entity_type, entity_id, payload, created_at
		FROM agent_events
		WHERE project_id = $1 AND seq > $2
		ORDER BY seq ASC
		LIMIT $3
	`, projectID, sinceSeq, limit)
	if err != nil {
		return nil, fmt.Errorf("list project events: %w", err)
	}
	defer rows.Close()
	return scanEvents(rows)
}

func (s *EventStore) ListProjectIDsEvents(ctx context.Context, projectIDs []uuid.UUID, sinceSeq int64, limit int) ([]domain.AgentEvent, error) {
	if len(projectIDs) == 0 {
		return []domain.AgentEvent{}, nil
	}
	limit = clampLimit(limit, 50, 200)
	rows, err := s.db.Read.Query(ctx, `
		SELECT seq, id, workspace_id, project_id, task_id, agent_id, client_name, event_type, entity_type, entity_id, payload, created_at
		FROM agent_events
		WHERE project_id = ANY($1::uuid[]) AND seq > $2
		ORDER BY seq ASC
		LIMIT $3
	`, projectIDs, sinceSeq, limit)
	if err != nil {
		return nil, fmt.Errorf("list multi-project events: %w", err)
	}
	defer rows.Close()
	return scanEvents(rows)
}

func (s *EventStore) ListAgentEvents(ctx context.Context, agentID uuid.UUID, sinceSeq int64, limit int) ([]domain.AgentEvent, error) {
	limit = clampLimit(limit, 50, 200)
	rows, err := s.db.Read.Query(ctx, `
		SELECT seq, id, workspace_id, project_id, task_id, agent_id, client_name, event_type, entity_type, entity_id, payload, created_at
		FROM agent_events
		WHERE agent_id = $1 AND seq > $2
		ORDER BY seq ASC
		LIMIT $3
	`, agentID, sinceSeq, limit)
	if err != nil {
		return nil, fmt.Errorf("list agent events: %w", err)
	}
	defer rows.Close()
	return scanEvents(rows)
}

func (s *EventStore) ListTaskEvents(ctx context.Context, projectID, taskID uuid.UUID, sinceSeq int64, limit int) ([]domain.AgentEvent, error) {
	limit = clampLimit(limit, 50, 200)
	rows, err := s.db.Read.Query(ctx, `
		SELECT seq, id, workspace_id, project_id, task_id, agent_id, client_name, event_type, entity_type, entity_id, payload, created_at
		FROM agent_events
		WHERE project_id = $1 AND (task_id = $2 OR entity_id = $2) AND seq > $3
		ORDER BY seq ASC
		LIMIT $4
	`, projectID, taskID, sinceSeq, limit)
	if err != nil {
		return nil, fmt.Errorf("list task events: %w", err)
	}
	defer rows.Close()
	return scanEvents(rows)
}

func (s *EventStore) LatestProjectSeq(ctx context.Context, projectID uuid.UUID) (int64, error) {
	var seq int64
	err := s.db.Read.QueryRow(ctx, `
		SELECT COALESCE(MAX(seq), 0) FROM agent_events WHERE project_id = $1
	`, projectID).Scan(&seq)
	if err != nil {
		return 0, fmt.Errorf("latest project seq: %w", err)
	}
	return seq, nil
}

func scanEvents(rows pgx.Rows) ([]domain.AgentEvent, error) {
	out := make([]domain.AgentEvent, 0)
	for rows.Next() {
		var e domain.AgentEvent
		if err := rows.Scan(
			&e.Seq, &e.ID, &e.WorkspaceID, &e.ProjectID, &e.TaskID, &e.AgentID, &e.ClientName,
			&e.EventType, &e.EntityType, &e.EntityID, &e.Payload, &e.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan event: %w", err)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func clampLimit(limit, def, max int) int {
	if limit <= 0 {
		return def
	}
	if limit > max {
		return max
	}
	return limit
}

// ReadPool returns the read connection pool (for LISTEN/SSE connections).
func (s *EventStore) ReadPool() *DB {
	return s.db
}
