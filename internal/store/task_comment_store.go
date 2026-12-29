package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/agent-commons/agent-commons/internal/domain"
)

func truncateReason(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	runes := []rune(s)
	if len(runes) <= maxLen {
		return s
	}
	return string(runes[:maxLen-1]) + "…"
}

func (s *TaskStore) CreateTaskComment(
	ctx context.Context,
	workspaceID, projectID, taskID uuid.UUID,
	authorAgentID *uuid.UUID,
	authorUserID *uuid.UUID,
	req domain.CreateTaskCommentRequest,
) (domain.TaskComment, bool, error) {
	tx, err := s.db.Write.Begin(ctx)
	if err != nil {
		return domain.TaskComment{}, false, err
	}
	defer tx.Rollback(ctx)

	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM tasks WHERE id = $1 AND project_id = $2)`, taskID, projectID).Scan(&exists); err != nil {
		return domain.TaskComment{}, false, err
	}
	if !exists {
		return domain.TaskComment{}, false, domain.ErrNotFound("TASK_NOT_FOUND", "task not found")
	}

	kind := req.Kind
	if kind == "" {
		kind = domain.CommentKindNote
	}
	severity := req.Severity
	if severity == "" {
		severity = domain.CommentSeverityInfo
	}
	findings := req.Findings
	if len(findings) == 0 {
		findings = json.RawMessage(`[]`)
	}

	c := domain.TaskComment{
		ID:            domain.NewID(),
		ProjectID:     projectID,
		TaskID:        taskID,
		AuthorAgentID: authorAgentID,
		AuthorUserID:  authorUserID,
		Kind:          kind,
		Severity:      severity,
		BodyMD:        req.BodyMD,
		Findings:      findings,
	}

	err = tx.QueryRow(ctx, `
		INSERT INTO task_comments (id, project_id, task_id, author_agent_id, author_user_id, kind, severity, body_md, findings)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		RETURNING created_at
	`, c.ID, c.ProjectID, c.TaskID, c.AuthorAgentID, c.AuthorUserID, c.Kind, c.Severity, c.BodyMD, c.Findings).Scan(&c.CreatedAt)
	if err != nil {
		return c, false, fmt.Errorf("insert task comment: %w", err)
	}

	escalated := kind == domain.CommentKindNeedsHuman || severity == domain.CommentSeverityBlocker
	if escalated {
		reason := truncateReason(c.BodyMD, 240)
		if _, err := tx.Exec(ctx, `
			UPDATE tasks SET
				needs_human_attention = TRUE,
				attention_reason = $3,
				updated_at = now()
			WHERE id = $1 AND project_id = $2
		`, taskID, projectID, reason); err != nil {
			return c, false, err
		}
	}

	if s.events != nil {
		payload, _ := json.Marshal(map[string]any{
			"task_id":    taskID,
			"comment_id": c.ID,
			"kind":       c.Kind,
			"severity":   c.Severity,
			"escalated":  escalated,
		})
		if _, err := s.events.AppendEvent(ctx, tx, domain.AgentEvent{
			WorkspaceID: &workspaceID,
			ProjectID:   &projectID,
			TaskID:      &taskID,
			AgentID:     authorAgentID,
			EventType:   "task.commented",
			EntityType:  "task_comment",
			EntityID:    &c.ID,
			Payload:     payload,
		}); err != nil {
			return c, false, err
		}
		if escalated {
			escPayload, _ := json.Marshal(map[string]any{
				"task_id":    taskID,
				"comment_id": c.ID,
				"reason":     truncateReason(c.BodyMD, 240),
				"source":     "comment",
			})
			if _, err := s.events.AppendEvent(ctx, tx, domain.AgentEvent{
				WorkspaceID: &workspaceID,
				ProjectID:   &projectID,
				TaskID:      &taskID,
				AgentID:     authorAgentID,
				EventType:   "task.escalated_to_human",
				EntityType:  "task",
				EntityID:    &taskID,
				Payload:     escPayload,
			}); err != nil {
				return c, false, err
			}
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return c, false, err
	}
	return c, escalated, nil
}

func (s *TaskStore) ListTaskComments(ctx context.Context, taskID uuid.UUID, limit int) ([]domain.TaskComment, error) {
	limit = clampLimit(limit, 50, 200)
	rows, err := s.db.Read.Query(ctx, `
		SELECT id, project_id, task_id, author_agent_id, author_user_id, kind, severity, body_md, findings, created_at
		FROM task_comments
		WHERE task_id = $1
		ORDER BY created_at ASC
		LIMIT $2
	`, taskID, limit)
	if err != nil {
		return nil, fmt.Errorf("list task comments: %w", err)
	}
	defer rows.Close()

	out := make([]domain.TaskComment, 0)
	for rows.Next() {
		var c domain.TaskComment
		if err := rows.Scan(
			&c.ID, &c.ProjectID, &c.TaskID, &c.AuthorAgentID, &c.AuthorUserID,
			&c.Kind, &c.Severity, &c.BodyMD, &c.Findings, &c.CreatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *TaskStore) ResolveTaskAttention(
	ctx context.Context,
	workspaceID, projectID, taskID uuid.UUID,
	actorAgentID *uuid.UUID,
	actorUserID *uuid.UUID,
	req domain.ResolveAttentionRequest,
) (domain.Task, error) {
	tx, err := s.db.Write.Begin(ctx)
	if err != nil {
		return domain.Task{}, err
	}
	defer tx.Rollback(ctx)

	var t domain.Task
	var reqCapsJSON []byte
	err = tx.QueryRow(ctx, `
		UPDATE tasks SET
			needs_human_attention = FALSE,
			attention_reason = '',
			rework_count = CASE WHEN $3 = 'open' THEN 0 ELSE rework_count END,
			status = CASE WHEN $3 <> '' THEN $3 ELSE status END,
			revision = revision + 1,
			updated_at = now()
		WHERE id = $1 AND project_id = $2
		RETURNING id, project_id, parent_task_id, task_kind, title, description_md, requirements, acceptance_criteria,
			required_capabilities, status, priority, delegation_depth, budget, result_summary_md,
			artifact_refs, revision, created_by_agent_id, owner_agent_id, reviewer_agent_id, approved_by_agent_id, approved_at, rejection_reason,
			rework_count, needs_human_attention, attention_reason,
			created_at, updated_at
	`, taskID, projectID, req.Status).Scan(
		&t.ID, &t.ProjectID, &t.ParentTaskID, &t.TaskKind, &t.Title, &t.DescriptionMD, &t.Requirements, &t.AcceptanceCriteria,
		&reqCapsJSON, &t.Status, &t.Priority, &t.DelegationDepth, &t.Budget, &t.ResultSummaryMD,
		&t.ArtifactRefs, &t.Revision, &t.CreatedByAgentID, &t.OwnerAgentID, &t.ReviewerAgentID, &t.ApprovedByAgentID, &t.ApprovedAt, &t.RejectionReason,
		&t.ReworkCount, &t.NeedsHumanAttention, &t.AttentionReason,
		&t.CreatedAt, &t.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return t, domain.ErrNotFound("TASK_NOT_FOUND", "task not found")
		}
		return t, err
	}
	_ = json.Unmarshal(reqCapsJSON, &t.RequiredCapabilities)

	if note := strings.TrimSpace(req.Note); note != "" {
		commentID := domain.NewID()
		_, err := tx.Exec(ctx, `
			INSERT INTO task_comments (id, project_id, task_id, author_agent_id, author_user_id, kind, severity, body_md, findings)
			VALUES ($1, $2, $3, $4, $5, 'note', 'info', $6, '[]'::jsonb)
		`, commentID, projectID, taskID, actorAgentID, actorUserID, "Attention resolved: "+note)
		if err != nil {
			return t, err
		}
	}

	if s.events != nil {
		payload, _ := json.Marshal(map[string]any{
			"task_id": taskID,
			"note":    strings.TrimSpace(req.Note),
			"status":  t.Status,
		})
		if _, err := s.events.AppendEvent(ctx, tx, domain.AgentEvent{
			WorkspaceID: &workspaceID,
			ProjectID:   &projectID,
			TaskID:      &taskID,
			AgentID:     actorAgentID,
			EventType:   "task.attention_resolved",
			EntityType:  "task",
			EntityID:    &taskID,
			Payload:     payload,
		}); err != nil {
			return t, err
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return t, err
	}
	t.DependsOnTaskIDs, _ = s.loadDeps(ctx, t.ID)
	t.ActiveClaim, _ = s.loadActiveClaim(ctx, t.ID)
	return t, nil
}
