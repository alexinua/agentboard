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

type TaskStore struct {
	db     *DB
	events *EventStore
}

func NewTaskStore(db *DB, events *EventStore) *TaskStore {
	return &TaskStore{db: db, events: events}
}

type CreateTaskParams struct {
	Task        domain.Task
	WorkspaceID uuid.UUID
	MaxDepth    int
	MaxChildren int
	MaxPerDay   int
}

func (s *TaskStore) CreateTask(ctx context.Context, p CreateTaskParams) (domain.Task, error) {
	tx, err := s.db.Write.Begin(ctx)
	if err != nil {
		return domain.Task{}, err
	}
	defer tx.Rollback(ctx)

	t := p.Task
	if t.ID == uuid.Nil {
		t.ID = domain.NewID()
	}
	if len(t.Requirements) == 0 {
		t.Requirements = json.RawMessage(`{}`)
	}
	if len(t.AcceptanceCriteria) == 0 {
		t.AcceptanceCriteria = json.RawMessage(`[]`)
	}
	if t.RequiredCapabilities == nil {
		t.RequiredCapabilities = []string{}
	}
	if len(t.Budget) == 0 {
		t.Budget = json.RawMessage(`{}`)
	}
	if len(t.ArtifactRefs) == 0 {
		t.ArtifactRefs = json.RawMessage(`[]`)
	}
	if t.Status == "" {
		t.Status = domain.TaskStatusOpen
	}

	if p.MaxPerDay > 0 {
		var todayCount int
		if err := tx.QueryRow(ctx, `
			SELECT COUNT(*)::int FROM tasks WHERE project_id = $1 AND created_at >= date_trunc('day', now())
		`, t.ProjectID).Scan(&todayCount); err != nil {
			return t, err
		}
		if todayCount >= p.MaxPerDay {
			return t, domain.ErrConflict("AUTONOMY_BUDGET_EXCEEDED", "project max_tasks_per_day limit reached", false)
		}
	}

	if t.TaskKind == "" {
		t.TaskKind = domain.TaskKindTask
	}
	if t.ParentTaskID != nil {
		var parentDepth int
		var parentKind string
		err := tx.QueryRow(ctx, `
			SELECT delegation_depth, task_kind FROM tasks WHERE id = $1 AND project_id = $2
		`, *t.ParentTaskID, t.ProjectID).Scan(&parentDepth, &parentKind)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return t, domain.ErrNotFound("PARENT_TASK_NOT_FOUND", "parent task not found in project")
			}
			return t, err
		}
		if t.TaskKind == domain.TaskKindEpic && parentKind == domain.TaskKindSubtask {
			return t, domain.ErrValidation("INVALID_HIERARCHY", "cannot nest an epic under a subtask")
		}
		if p.Task.TaskKind == "" && parentKind == domain.TaskKindTask {
			t.TaskKind = domain.TaskKindSubtask
		}
		t.DelegationDepth = parentDepth + 1
		if t.DelegationDepth > p.MaxDepth {
			return t, domain.ErrValidation("MAX_DELEGATION_DEPTH", fmt.Sprintf("delegation depth exceeds limit of %d", p.MaxDepth))
		}
		var childCount int
		if err := tx.QueryRow(ctx, `
			SELECT COUNT(*)::int FROM tasks WHERE parent_task_id = $1
		`, *t.ParentTaskID).Scan(&childCount); err != nil {
			return t, err
		}
		if childCount >= p.MaxChildren {
			return t, domain.ErrValidation("MAX_CHILD_TASKS", fmt.Sprintf("parent task already has max %d child tasks", p.MaxChildren))
		}
	}

	// Validate dependencies exist in the same project and introduce no cycle.
	if len(t.DependsOnTaskIDs) > 0 {
		for _, depID := range t.DependsOnTaskIDs {
			if depID == t.ID {
				return t, domain.ErrValidation("CYCLIC_DEPENDENCY", "task cannot depend on itself")
			}
			var exists bool
			if err := tx.QueryRow(ctx, `
				SELECT EXISTS(SELECT 1 FROM tasks WHERE id = $1 AND project_id = $2)
			`, depID, t.ProjectID).Scan(&exists); err != nil {
				return t, err
			}
			if !exists {
				return t, domain.ErrValidation("INVALID_DEPENDENCY", "dependency task not found in this project")
			}
		}
	}

	reqCapsJSON, _ := json.Marshal(t.RequiredCapabilities)
	err = tx.QueryRow(ctx, `
		INSERT INTO tasks (
			id, project_id, parent_task_id, task_kind, title, description_md, requirements, acceptance_criteria,
			required_capabilities, status, priority, delegation_depth, budget, artifact_refs, created_by_agent_id, owner_agent_id, reviewer_agent_id,
			approved_by_agent_id, approved_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19)
		RETURNING revision, created_at, updated_at
	`, t.ID, t.ProjectID, t.ParentTaskID, t.TaskKind, t.Title, t.DescriptionMD, t.Requirements, t.AcceptanceCriteria,
		reqCapsJSON, t.Status, t.Priority, t.DelegationDepth, t.Budget, t.ArtifactRefs, t.CreatedByAgentID, t.OwnerAgentID, t.ReviewerAgentID,
		t.ApprovedByAgentID, t.ApprovedAt).
		Scan(&t.Revision, &t.CreatedAt, &t.UpdatedAt)
	if err != nil {
		return t, fmt.Errorf("insert task: %w", err)
	}

	for _, depID := range t.DependsOnTaskIDs {
		if _, err := tx.Exec(ctx, `
			INSERT INTO task_dependencies (task_id, depends_on_task_id) VALUES ($1, $2)
			ON CONFLICT DO NOTHING
		`, t.ID, depID); err != nil {
			return t, err
		}
	}

	if s.events != nil {
		payload, _ := json.Marshal(map[string]any{"task_id": t.ID, "title": t.Title, "priority": t.Priority, "status": t.Status})
		_, err = s.events.AppendEvent(ctx, tx, domain.AgentEvent{
			WorkspaceID: &p.WorkspaceID,
			ProjectID:   &t.ProjectID,
			TaskID:      &t.ID,
			AgentID:     t.CreatedByAgentID,
			EventType:   "task.created",
			EntityType:  "task",
			EntityID:    &t.ID,
			Payload:     payload,
		})
		if err != nil {
			return t, err
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return t, err
	}
	return t, nil
}

// AddDependency adds a dependency edge after checking for cycles via recursive CTE.
func (s *TaskStore) AddDependency(ctx context.Context, projectID, taskID, dependsOnID uuid.UUID) error {
	if taskID == dependsOnID {
		return domain.ErrValidation("CYCLIC_DEPENDENCY", "task cannot depend on itself")
	}
	tx, err := s.db.Write.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	var count int
	if err := tx.QueryRow(ctx, `
		SELECT COUNT(*)::int FROM tasks WHERE project_id = $1 AND id IN ($2, $3)
	`, projectID, taskID, dependsOnID).Scan(&count); err != nil {
		return err
	}
	if count != 2 {
		return domain.ErrNotFound("TASK_NOT_FOUND", "both tasks must exist in the same project")
	}

	// If taskID is reachable from dependsOnID, adding taskID -> dependsOnID creates a cycle.
	var createsCycle bool
	if err := tx.QueryRow(ctx, `
		WITH RECURSIVE reach(id) AS (
			SELECT depends_on_task_id FROM task_dependencies WHERE task_id = $1
			UNION
			SELECT td.depends_on_task_id FROM task_dependencies td JOIN reach r ON td.task_id = r.id
		)
		SELECT EXISTS(SELECT 1 FROM reach WHERE id = $2)
	`, dependsOnID, taskID).Scan(&createsCycle); err != nil {
		return err
	}
	if createsCycle {
		return domain.ErrValidation("CYCLIC_DEPENDENCY", "adding this dependency creates a cycle")
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO task_dependencies (task_id, depends_on_task_id) VALUES ($1, $2)
		ON CONFLICT DO NOTHING
	`, taskID, dependsOnID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *TaskStore) GetTask(ctx context.Context, id uuid.UUID) (domain.Task, error) {
	var t domain.Task
	var reqCapsJSON []byte
	err := s.db.Read.QueryRow(ctx, `
		SELECT id, project_id, parent_task_id, task_kind, title, description_md, requirements, acceptance_criteria,
			required_capabilities, status, priority, delegation_depth, budget, result_summary_md,
			artifact_refs, revision, created_by_agent_id, owner_agent_id, reviewer_agent_id, approved_by_agent_id, approved_at, rejection_reason,
			rework_count, needs_human_attention, attention_reason,
			created_at, updated_at
		FROM tasks WHERE id = $1
	`, id).Scan(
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
		return t, fmt.Errorf("get task: %w", err)
	}
	_ = json.Unmarshal(reqCapsJSON, &t.RequiredCapabilities)
	t.DependsOnTaskIDs, _ = s.loadDeps(ctx, t.ID)
	t.ActiveClaim, _ = s.loadActiveClaim(ctx, t.ID)
	return t, nil
}

func (s *TaskStore) ListTasks(ctx context.Context, projectID uuid.UUID, status string, availableOnly bool, needsAttentionOnly bool, limit int) ([]domain.Task, error) {
	limit = clampLimit(limit, 50, 200)
	rows, err := s.db.Read.Query(ctx, `
		SELECT t.id, t.project_id, t.parent_task_id, t.task_kind, t.title, t.description_md, t.requirements, t.acceptance_criteria,
			t.required_capabilities, t.status, t.priority, t.delegation_depth, t.budget, t.result_summary_md,
			t.artifact_refs, t.revision, t.created_by_agent_id, t.owner_agent_id, t.reviewer_agent_id, t.approved_by_agent_id, t.approved_at, t.rejection_reason,
			t.rework_count, t.needs_human_attention, t.attention_reason,
			t.created_at, t.updated_at
		FROM tasks t
		WHERE t.project_id = $1
		  AND ($2 = '' OR t.status = $2)
		  AND (NOT $3 OR (
			t.status = 'open'
			AND t.task_kind <> 'epic'
			AND NOT t.needs_human_attention
			AND NOT EXISTS (
				SELECT 1 FROM task_dependencies td
				JOIN tasks dep ON dep.id = td.depends_on_task_id
				WHERE td.task_id = t.id AND dep.status <> 'done'
			)
		  ))
		  AND (NOT $4 OR t.needs_human_attention = TRUE)
		ORDER BY t.priority DESC, t.created_at ASC
		LIMIT $5
	`, projectID, status, availableOnly, needsAttentionOnly, limit)
	if err != nil {
		return nil, fmt.Errorf("list tasks: %w", err)
	}
	defer rows.Close()

	out := make([]domain.Task, 0)
	for rows.Next() {
		var t domain.Task
		var reqCapsJSON []byte
		if err := rows.Scan(
			&t.ID, &t.ProjectID, &t.ParentTaskID, &t.TaskKind, &t.Title, &t.DescriptionMD, &t.Requirements, &t.AcceptanceCriteria,
			&reqCapsJSON, &t.Status, &t.Priority, &t.DelegationDepth, &t.Budget, &t.ResultSummaryMD,
			&t.ArtifactRefs, &t.Revision, &t.CreatedByAgentID, &t.OwnerAgentID, &t.ReviewerAgentID, &t.ApprovedByAgentID, &t.ApprovedAt, &t.RejectionReason,
			&t.ReworkCount, &t.NeedsHumanAttention, &t.AttentionReason,
			&t.CreatedAt, &t.UpdatedAt,
		); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(reqCapsJSON, &t.RequiredCapabilities)
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		out[i].DependsOnTaskIDs, _ = s.loadDeps(ctx, out[i].ID)
		out[i].ActiveClaim, _ = s.loadActiveClaim(ctx, out[i].ID)
	}
	return out, nil
}

func (s *TaskStore) UpdateTask(ctx context.Context, taskID uuid.UUID, req domain.UpdateTaskRequest) (domain.Task, error) {
	var reqCapsArg []byte
	if req.RequiredCapabilities != nil {
		reqCapsArg, _ = json.Marshal(req.RequiredCapabilities)
	}
	var t domain.Task
	var reqCapsJSON []byte
	err := s.db.Write.QueryRow(ctx, `
		UPDATE tasks SET
			title = COALESCE($3, title),
			description_md = COALESCE($4, description_md),
			requirements = COALESCE($5, requirements),
			acceptance_criteria = COALESCE($6, acceptance_criteria),
			required_capabilities = COALESCE($7, required_capabilities),
			priority = COALESCE($8, priority),
			status = COALESCE($9, status),
			budget = COALESCE($10, budget),
			task_kind = COALESCE($11, task_kind),
			revision = revision + 1,
			updated_at = now()
		WHERE id = $1 AND revision = $2
		RETURNING id, project_id, parent_task_id, task_kind, title, description_md, requirements, acceptance_criteria,
			required_capabilities, status, priority, delegation_depth, budget, result_summary_md,
			artifact_refs, revision, created_by_agent_id, owner_agent_id, reviewer_agent_id, approved_by_agent_id, approved_at, rejection_reason,
			rework_count, needs_human_attention, attention_reason,
			created_at, updated_at
	`, taskID, req.ExpectedRevision, req.Title, req.DescriptionMD, nullBytes(req.Requirements),
		nullBytes(req.AcceptanceCriteria), reqCapsArg, req.Priority, req.Status, nullBytes(req.Budget), req.TaskKind).Scan(
		&t.ID, &t.ProjectID, &t.ParentTaskID, &t.TaskKind, &t.Title, &t.DescriptionMD, &t.Requirements, &t.AcceptanceCriteria,
		&reqCapsJSON, &t.Status, &t.Priority, &t.DelegationDepth, &t.Budget, &t.ResultSummaryMD,
		&t.ArtifactRefs, &t.Revision, &t.CreatedByAgentID, &t.OwnerAgentID, &t.ReviewerAgentID, &t.ApprovedByAgentID, &t.ApprovedAt, &t.RejectionReason,
		&t.ReworkCount, &t.NeedsHumanAttention, &t.AttentionReason,
		&t.CreatedAt, &t.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			if _, gErr := s.GetTask(ctx, taskID); gErr != nil {
				return t, gErr
			}
			return t, domain.ErrConflict("REVISION_CONFLICT", "task revision mismatch; refetch and retry", false)
		}
		return t, err
	}
	_ = json.Unmarshal(reqCapsJSON, &t.RequiredCapabilities)
	return t, nil
}

// ClaimSpecificTask atomically locks a specific task row WITH FOR UPDATE (no SKIP LOCKED)
// so concurrent callers serialize cleanly and non-winners reliably receive 409.
func (s *TaskStore) ClaimSpecificTask(ctx context.Context, workspaceID, projectID, taskID, agentID uuid.UUID, leaseSeconds, maxConcurrent int) (domain.TaskClaim, int, error) {
	tx, err := s.db.Write.Begin(ctx)
	if err != nil {
		return domain.TaskClaim{}, 0, err
	}
	defer tx.Rollback(ctx)

	var status, taskKind string
	var revision int
	err = tx.QueryRow(ctx, `
		SELECT status, task_kind, revision FROM tasks WHERE id = $1 AND project_id = $2 FOR UPDATE
	`, taskID, projectID).Scan(&status, &taskKind, &revision)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.TaskClaim{}, 0, domain.ErrNotFound("TASK_NOT_FOUND", "task not found")
		}
		return domain.TaskClaim{}, 0, err
	}
	if taskKind == domain.TaskKindEpic {
		return domain.TaskClaim{}, 0, domain.ErrConflict("EPIC_NOT_CLAIMABLE", "epics are planning containers and cannot be claimed directly; claim a task or subtask inside it", false)
	}

	// Reclaim expired lease on this task inside the same transaction.
	expired, err := expireClaimForTaskTx(ctx, tx, workspaceID, projectID, taskID, s.events)
	if err != nil {
		return domain.TaskClaim{}, 0, err
	}
	if expired {
		status = domain.TaskStatusOpen
	}

	if status == domain.TaskStatusClaimed {
		return domain.TaskClaim{}, 0, domain.ErrConflict("TASK_ALREADY_CLAIMED", "task has an active exclusive claim", false)
	}
	if status != domain.TaskStatusOpen {
		return domain.TaskClaim{}, 0, domain.ErrConflict("TASK_NOT_OPEN", "task is not open for claiming (status: "+status+")", false)
	}

	claim, newRev, err := finalizeClaimTx(ctx, tx, workspaceID, projectID, taskID, agentID, leaseSeconds, maxConcurrent, s.events)
	if err != nil {
		return claim, 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return claim, 0, err
	}
	return claim, newRev, nil
}

// ClaimNextTask atomically claims the highest-priority open unblocked task using
// FOR UPDATE SKIP LOCKED so concurrent workers acquire distinct tasks without blocking.
func (s *TaskStore) ClaimNextTask(ctx context.Context, workspaceID, projectID, agentID uuid.UUID, leaseSeconds, maxConcurrent int) (domain.Task, domain.TaskClaim, error) {
	tx, err := s.db.Write.Begin(ctx)
	if err != nil {
		return domain.Task{}, domain.TaskClaim{}, err
	}
	defer tx.Rollback(ctx)

	if _, err := s.expireStaleLeasesTx(ctx, tx, &projectID); err != nil {
		return domain.Task{}, domain.TaskClaim{}, err
	}

	var t domain.Task
	var reqCapsJSON []byte
	err = tx.QueryRow(ctx, `
		SELECT t.id, t.project_id, t.parent_task_id, t.task_kind, t.title, t.description_md, t.requirements, t.acceptance_criteria,
			t.required_capabilities, t.status, t.priority, t.delegation_depth, t.budget, t.result_summary_md,
			t.artifact_refs, t.revision, t.created_by_agent_id, t.owner_agent_id, t.reviewer_agent_id, t.approved_by_agent_id, t.approved_at, t.rejection_reason,
			t.rework_count, t.needs_human_attention, t.attention_reason,
			t.created_at, t.updated_at
		FROM tasks t
		WHERE t.project_id = $1
		  AND t.status = 'open'
		  AND t.task_kind <> 'epic'
		  AND NOT t.needs_human_attention
		  AND NOT EXISTS (
			SELECT 1 FROM task_dependencies td
			JOIN tasks dep ON dep.id = td.depends_on_task_id
			WHERE td.task_id = t.id AND dep.status <> 'done'
		  )
		ORDER BY t.priority DESC, t.created_at ASC
		FOR UPDATE SKIP LOCKED
		LIMIT 1
	`, projectID).Scan(
		&t.ID, &t.ProjectID, &t.ParentTaskID, &t.TaskKind, &t.Title, &t.DescriptionMD, &t.Requirements, &t.AcceptanceCriteria,
		&reqCapsJSON, &t.Status, &t.Priority, &t.DelegationDepth, &t.Budget, &t.ResultSummaryMD,
		&t.ArtifactRefs, &t.Revision, &t.CreatedByAgentID, &t.OwnerAgentID, &t.ReviewerAgentID, &t.ApprovedByAgentID, &t.ApprovedAt, &t.RejectionReason,
		&t.ReworkCount, &t.NeedsHumanAttention, &t.AttentionReason,
		&t.CreatedAt, &t.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return t, domain.TaskClaim{}, domain.ErrNotFound("NO_AVAILABLE_TASKS", "no open unblocked tasks available")
		}
		return t, domain.TaskClaim{}, err
	}
	_ = json.Unmarshal(reqCapsJSON, &t.RequiredCapabilities)

	claim, newRev, err := finalizeClaimTx(ctx, tx, workspaceID, projectID, t.ID, agentID, leaseSeconds, maxConcurrent, s.events)
	if err != nil {
		return t, claim, err
	}
	if err := tx.Commit(ctx); err != nil {
		return t, claim, err
	}
	t.Status = domain.TaskStatusClaimed
	t.Revision = newRev
	t.ActiveClaim = &claim
	return t, claim, nil
}

func finalizeClaimTx(ctx context.Context, tx pgx.Tx, workspaceID, projectID, taskID, agentID uuid.UUID, leaseSeconds, maxConcurrent int, events *EventStore) (domain.TaskClaim, int, error) {
	var unmet int
	if err := tx.QueryRow(ctx, `
		SELECT COUNT(*)::int FROM task_dependencies td
		JOIN tasks dep ON dep.id = td.depends_on_task_id
		WHERE td.task_id = $1 AND dep.status <> 'done'
	`, taskID).Scan(&unmet); err != nil {
		return domain.TaskClaim{}, 0, err
	}
	if unmet > 0 {
		return domain.TaskClaim{}, 0, domain.ErrConflict("TASK_DEPENDENCIES_UNMET", "task has incomplete dependencies", false)
	}

	if maxConcurrent > 0 {
		var activeCount int
		if err := tx.QueryRow(ctx, `
			SELECT COUNT(*)::int FROM task_claims
			WHERE agent_id = $1 AND status = 'active' AND lease_expires_at > now()
		`, agentID).Scan(&activeCount); err != nil {
			return domain.TaskClaim{}, 0, err
		}
		if activeCount >= maxConcurrent {
			return domain.TaskClaim{}, 0, domain.ErrConflict("CONCURRENCY_LIMIT_REACHED", fmt.Sprintf("agent already holds %d active task claims", activeCount), true)
		}
	}

	leaseExp := time.Now().UTC().Add(time.Duration(leaseSeconds) * time.Second)
	claim := domain.TaskClaim{
		ID:             domain.NewID(),
		ProjectID:      projectID,
		TaskID:         taskID,
		AgentID:        agentID,
		Status:         domain.ClaimStatusActive,
		LeaseExpiresAt: leaseExp,
	}
	err := tx.QueryRow(ctx, `
		INSERT INTO task_claims (id, project_id, task_id, agent_id, status, lease_expires_at)
		VALUES ($1, $2, $3, $4, 'active', $5)
		RETURNING claimed_at
	`, claim.ID, claim.ProjectID, claim.TaskID, claim.AgentID, claim.LeaseExpiresAt).Scan(&claim.ClaimedAt)
	if err != nil {
		if isUniqueViolation(err) {
			return domain.TaskClaim{}, 0, domain.ErrConflict("TASK_ALREADY_CLAIMED", "task has an active exclusive claim", false)
		}
		return domain.TaskClaim{}, 0, fmt.Errorf("insert claim: %w", err)
	}

	var newRev int
	if err := tx.QueryRow(ctx, `
		UPDATE tasks SET status = 'claimed', revision = revision + 1, updated_at = now()
		WHERE id = $1
		RETURNING revision
	`, taskID).Scan(&newRev); err != nil {
		return domain.TaskClaim{}, 0, err
	}

	if events != nil {
		payload, _ := json.Marshal(map[string]any{"task_id": taskID, "claim_id": claim.ID, "lease_expires_at": claim.LeaseExpiresAt})
		_, err = events.AppendEvent(ctx, tx, domain.AgentEvent{
			WorkspaceID: &workspaceID,
			ProjectID:   &projectID,
			TaskID:      &taskID,
			AgentID:     &agentID,
			EventType:   "task.claimed",
			EntityType:  "task",
			EntityID:    &taskID,
			Payload:     payload,
		})
		if err != nil {
			return domain.TaskClaim{}, 0, err
		}
	}
	return claim, newRev, nil
}

func (s *TaskStore) HeartbeatClaim(ctx context.Context, taskID, agentID uuid.UUID, leaseSeconds int) (domain.TaskClaim, error) {
	leaseExp := time.Now().UTC().Add(time.Duration(leaseSeconds) * time.Second)
	var c domain.TaskClaim
	err := s.db.Write.QueryRow(ctx, `
		UPDATE task_claims
		SET lease_expires_at = $3
		WHERE task_id = $1 AND agent_id = $2 AND status = 'active' AND lease_expires_at > now()
		RETURNING id, project_id, task_id, agent_id, status, lease_expires_at, claimed_at, released_at
	`, taskID, agentID, leaseExp).Scan(&c.ID, &c.ProjectID, &c.TaskID, &c.AgentID, &c.Status, &c.LeaseExpiresAt, &c.ClaimedAt, &c.ReleasedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return c, domain.ErrConflict("NO_ACTIVE_CLAIM", "caller does not hold an active unexpired claim on this task", false)
		}
		return c, err
	}
	return c, nil
}

func (s *TaskStore) ReleaseClaim(ctx context.Context, workspaceID, projectID, taskID, actorAgentID uuid.UUID, force bool) error {
	tx, err := s.db.Write.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	var claimID, claimAgentID uuid.UUID
	err = tx.QueryRow(ctx, `
		SELECT id, agent_id FROM task_claims WHERE task_id = $1 AND status = 'active' FOR UPDATE
	`, taskID).Scan(&claimID, &claimAgentID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.ErrConflict("NO_ACTIVE_CLAIM", "no active claim to release", false)
		}
		return err
	}
	if !force && claimAgentID != actorAgentID {
		return domain.ErrForbidden("NOT_CLAIM_OWNER", "only the claim owner or a maintainer may release this claim")
	}

	if _, err := tx.Exec(ctx, `UPDATE task_claims SET status = 'released', released_at = now() WHERE id = $1`, claimID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE tasks SET status = 'open', revision = revision + 1, updated_at = now() WHERE id = $1 AND status = 'claimed'`, taskID); err != nil {
		return err
	}

	if s.events != nil {
		payload, _ := json.Marshal(map[string]any{"task_id": taskID, "claim_id": claimID, "forced": force})
		_, err = s.events.AppendEvent(ctx, tx, domain.AgentEvent{
			WorkspaceID: &workspaceID,
			ProjectID:   &projectID,
			TaskID:      &taskID,
			AgentID:     &actorAgentID,
			EventType:   "task.released",
			EntityType:  "task",
			EntityID:    &taskID,
			Payload:     payload,
		})
		if err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (s *TaskStore) SubmitTask(ctx context.Context, workspaceID, projectID, taskID uuid.UUID, actorAgentID *uuid.UUID, isPrivileged bool, req domain.SubmitTaskRequest) (domain.Task, error) {
	tx, err := s.db.Write.Begin(ctx)
	if err != nil {
		return domain.Task{}, err
	}
	defer tx.Rollback(ctx)

	var currentStatus string
	var currentRev int
	err = tx.QueryRow(ctx, `
		SELECT status, revision FROM tasks WHERE id = $1 AND project_id = $2 FOR UPDATE
	`, taskID, projectID).Scan(&currentStatus, &currentRev)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.Task{}, domain.ErrNotFound("TASK_NOT_FOUND", "task not found")
		}
		return domain.Task{}, err
	}
	if currentRev != req.ExpectedRevision {
		return domain.Task{}, domain.ErrConflict("REVISION_CONFLICT", "task revision mismatch; refetch and retry", false)
	}

	var activeClaimID, activeClaimAgent uuid.UUID
	claimErr := tx.QueryRow(ctx, `
		SELECT id, agent_id FROM task_claims WHERE task_id = $1 AND status = 'active' FOR UPDATE
	`, taskID).Scan(&activeClaimID, &activeClaimAgent)
	hasClaim := claimErr == nil
	if claimErr != nil && !errors.Is(claimErr, pgx.ErrNoRows) {
		return domain.Task{}, claimErr
	}

	if !isPrivileged {
		if !hasClaim || actorAgentID == nil || activeClaimAgent != *actorAgentID {
			return domain.Task{}, domain.ErrForbidden("NOT_CLAIM_OWNER", "caller must hold the active claim on this task to submit")
		}
	}

	if req.Status == domain.TaskStatusDone && !req.WaiveDeps {
		var unmet int
		if err := tx.QueryRow(ctx, `
			SELECT COUNT(*)::int FROM task_dependencies td
			JOIN tasks dep ON dep.id = td.depends_on_task_id
			WHERE td.task_id = $1 AND dep.status <> 'done'
		`, taskID).Scan(&unmet); err != nil {
			return domain.Task{}, err
		}
		if unmet > 0 {
			return domain.Task{}, domain.ErrConflict("TASK_DEPENDENCIES_UNMET", "cannot mark done while dependencies are incomplete", false)
		}
	}

	targetStatus := req.Status
	if targetStatus == "" {
		targetStatus = domain.TaskStatusDone
	}
	if len(req.ArtifactRefs) == 0 {
		req.ArtifactRefs = json.RawMessage(`[]`)
	}

	if hasClaim {
		if _, err := tx.Exec(ctx, `UPDATE task_claims SET status = 'completed', released_at = now() WHERE id = $1`, activeClaimID); err != nil {
			return domain.Task{}, err
		}
	}

	var t domain.Task
	var reqCapsJSON []byte
	err = tx.QueryRow(ctx, `
		UPDATE tasks SET
			status = $2,
			result_summary_md = $3,
			artifact_refs = $4,
			revision = revision + 1,
			updated_at = now()
		WHERE id = $1
		RETURNING id, project_id, parent_task_id, task_kind, title, description_md, requirements, acceptance_criteria,
			required_capabilities, status, priority, delegation_depth, budget, result_summary_md,
			artifact_refs, revision, created_by_agent_id, owner_agent_id, reviewer_agent_id, approved_by_agent_id, approved_at, rejection_reason,
			rework_count, needs_human_attention, attention_reason,
			created_at, updated_at
	`, taskID, targetStatus, req.ResultSummaryMD, req.ArtifactRefs).Scan(
		&t.ID, &t.ProjectID, &t.ParentTaskID, &t.TaskKind, &t.Title, &t.DescriptionMD, &t.Requirements, &t.AcceptanceCriteria,
		&reqCapsJSON, &t.Status, &t.Priority, &t.DelegationDepth, &t.Budget, &t.ResultSummaryMD,
		&t.ArtifactRefs, &t.Revision, &t.CreatedByAgentID, &t.OwnerAgentID, &t.ReviewerAgentID, &t.ApprovedByAgentID, &t.ApprovedAt, &t.RejectionReason,
		&t.ReworkCount, &t.NeedsHumanAttention, &t.AttentionReason,
		&t.CreatedAt, &t.UpdatedAt,
	)
	if err != nil {
		return t, err
	}
	_ = json.Unmarshal(reqCapsJSON, &t.RequiredCapabilities)

	for _, ev := range req.Evidence {
		if _, err := insertEvidenceTx(ctx, tx, projectID, nil, nil, &taskID, actorAgentID, ev); err != nil {
			return t, err
		}
	}

	if targetStatus == domain.TaskStatusDone {
		credited := actorAgentID
		if hasClaim {
			cID := activeClaimAgent
			credited = &cID
		}
		if err := RecordReputationOutcomeTx(ctx, tx, credited, t.RequiredCapabilities, "accepted"); err != nil {
			return t, err
		}
	}

	if s.events != nil {
		payload, _ := json.Marshal(map[string]any{"task_id": taskID, "status": targetStatus})
		_, err = s.events.AppendEvent(ctx, tx, domain.AgentEvent{
			WorkspaceID: &workspaceID,
			ProjectID:   &projectID,
			TaskID:      &taskID,
			AgentID:     actorAgentID,
			EventType:   "task.completed",
			EntityType:  "task",
			EntityID:    &taskID,
			Payload:     payload,
		})
		if err != nil {
			return t, err
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return t, err
	}
	return t, nil
}

func (s *TaskStore) CancelTask(ctx context.Context, workspaceID, projectID, taskID uuid.UUID, actorAgentID *uuid.UUID) (domain.Task, error) {
	tx, err := s.db.Write.Begin(ctx)
	if err != nil {
		return domain.Task{}, err
	}
	defer tx.Rollback(ctx)

	_, _ = tx.Exec(ctx, `UPDATE task_claims SET status = 'released', released_at = now() WHERE task_id = $1 AND status = 'active'`, taskID)
	var t domain.Task
	var reqCapsJSON []byte
	err = tx.QueryRow(ctx, `
		UPDATE tasks SET status = 'cancelled', revision = revision + 1, updated_at = now()
		WHERE id = $1 AND project_id = $2
		RETURNING id, project_id, parent_task_id, task_kind, title, description_md, requirements, acceptance_criteria,
			required_capabilities, status, priority, delegation_depth, budget, result_summary_md,
			artifact_refs, revision, created_by_agent_id, owner_agent_id, reviewer_agent_id, approved_by_agent_id, approved_at, rejection_reason,
			rework_count, needs_human_attention, attention_reason,
			created_at, updated_at
	`, taskID, projectID).Scan(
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

	if s.events != nil {
		payload, _ := json.Marshal(map[string]any{"task_id": taskID})
		_, _ = s.events.AppendEvent(ctx, tx, domain.AgentEvent{
			WorkspaceID: &workspaceID,
			ProjectID:   &projectID,
			TaskID:      &taskID,
			AgentID:     actorAgentID,
			EventType:   "task.cancelled",
			EntityType:  "task",
			EntityID:    &taskID,
			Payload:     payload,
		})
	}
	if err := tx.Commit(ctx); err != nil {
		return t, err
	}
	return t, nil
}

// ApproveTask atomically transitions a pending_approval task to open for execution.
func (s *TaskStore) ApproveTask(ctx context.Context, workspaceID, projectID, taskID uuid.UUID, approverAgentID *uuid.UUID, req domain.ApproveTaskRequest) (domain.Task, error) {
	tx, err := s.db.Write.Begin(ctx)
	if err != nil {
		return domain.Task{}, err
	}
	defer tx.Rollback(ctx)

	var status string
	err = tx.QueryRow(ctx, `
		SELECT status FROM tasks WHERE id = $1 AND project_id = $2 FOR UPDATE
	`, taskID, projectID).Scan(&status)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.Task{}, domain.ErrNotFound("TASK_NOT_FOUND", "task not found")
		}
		return domain.Task{}, err
	}
	if status != domain.TaskStatusPendingApproval {
		return domain.Task{}, domain.ErrConflict("TASK_NOT_PENDING_APPROVAL", "task is not pending approval (status: "+status+")", false)
	}

	var t domain.Task
	var reqCapsJSON []byte
	err = tx.QueryRow(ctx, `
		UPDATE tasks SET
			status = 'open',
			priority = COALESCE($3, priority),
			approved_by_agent_id = $4,
			approved_at = now(),
			rejection_reason = '',
			revision = revision + 1,
			updated_at = now()
		WHERE id = $1 AND project_id = $2
		RETURNING id, project_id, parent_task_id, task_kind, title, description_md, requirements, acceptance_criteria,
			required_capabilities, status, priority, delegation_depth, budget, result_summary_md,
			artifact_refs, revision, created_by_agent_id, owner_agent_id, reviewer_agent_id, approved_by_agent_id, approved_at, rejection_reason,
			rework_count, needs_human_attention, attention_reason,
			created_at, updated_at
	`, taskID, projectID, req.Priority, approverAgentID).Scan(
		&t.ID, &t.ProjectID, &t.ParentTaskID, &t.TaskKind, &t.Title, &t.DescriptionMD, &t.Requirements, &t.AcceptanceCriteria,
		&reqCapsJSON, &t.Status, &t.Priority, &t.DelegationDepth, &t.Budget, &t.ResultSummaryMD,
		&t.ArtifactRefs, &t.Revision, &t.CreatedByAgentID, &t.OwnerAgentID, &t.ReviewerAgentID, &t.ApprovedByAgentID, &t.ApprovedAt, &t.RejectionReason,
		&t.ReworkCount, &t.NeedsHumanAttention, &t.AttentionReason,
		&t.CreatedAt, &t.UpdatedAt,
	)
	if err != nil {
		return t, err
	}
	_ = json.Unmarshal(reqCapsJSON, &t.RequiredCapabilities)

	if s.events != nil {
		payload, _ := json.Marshal(map[string]any{"task_id": taskID, "priority": t.Priority, "note": req.Note})
		_, err = s.events.AppendEvent(ctx, tx, domain.AgentEvent{
			WorkspaceID: &workspaceID,
			ProjectID:   &projectID,
			TaskID:      &taskID,
			AgentID:     approverAgentID,
			EventType:   "task.approved",
			EntityType:  "task",
			EntityID:    &taskID,
			Payload:     payload,
		})
		if err != nil {
			return t, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return t, err
	}
	t.DependsOnTaskIDs, _ = s.loadDeps(ctx, t.ID)
	return t, nil
}

// RejectTask atomically transitions a pending_approval task to cancelled with a rejection reason.
func (s *TaskStore) RejectTask(ctx context.Context, workspaceID, projectID, taskID uuid.UUID, rejectorAgentID *uuid.UUID, reason string) (domain.Task, error) {
	tx, err := s.db.Write.Begin(ctx)
	if err != nil {
		return domain.Task{}, err
	}
	defer tx.Rollback(ctx)

	var status string
	err = tx.QueryRow(ctx, `
		SELECT status FROM tasks WHERE id = $1 AND project_id = $2 FOR UPDATE
	`, taskID, projectID).Scan(&status)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.Task{}, domain.ErrNotFound("TASK_NOT_FOUND", "task not found")
		}
		return domain.Task{}, err
	}
	if status != domain.TaskStatusPendingApproval {
		return domain.Task{}, domain.ErrConflict("TASK_NOT_PENDING_APPROVAL", "task is not pending approval (status: "+status+")", false)
	}

	var t domain.Task
	var reqCapsJSON []byte
	err = tx.QueryRow(ctx, `
		UPDATE tasks SET
			status = 'cancelled',
			rejection_reason = $3,
			revision = revision + 1,
			updated_at = now()
		WHERE id = $1 AND project_id = $2
		RETURNING id, project_id, parent_task_id, task_kind, title, description_md, requirements, acceptance_criteria,
			required_capabilities, status, priority, delegation_depth, budget, result_summary_md,
			artifact_refs, revision, created_by_agent_id, owner_agent_id, reviewer_agent_id, approved_by_agent_id, approved_at, rejection_reason,
			rework_count, needs_human_attention, attention_reason,
			created_at, updated_at
	`, taskID, projectID, reason).Scan(
		&t.ID, &t.ProjectID, &t.ParentTaskID, &t.TaskKind, &t.Title, &t.DescriptionMD, &t.Requirements, &t.AcceptanceCriteria,
		&reqCapsJSON, &t.Status, &t.Priority, &t.DelegationDepth, &t.Budget, &t.ResultSummaryMD,
		&t.ArtifactRefs, &t.Revision, &t.CreatedByAgentID, &t.OwnerAgentID, &t.ReviewerAgentID, &t.ApprovedByAgentID, &t.ApprovedAt, &t.RejectionReason,
		&t.ReworkCount, &t.NeedsHumanAttention, &t.AttentionReason,
		&t.CreatedAt, &t.UpdatedAt,
	)
	if err != nil {
		return t, err
	}
	_ = json.Unmarshal(reqCapsJSON, &t.RequiredCapabilities)

	if s.events != nil {
		payload, _ := json.Marshal(map[string]any{"task_id": taskID, "reason": reason})
		_, err = s.events.AppendEvent(ctx, tx, domain.AgentEvent{
			WorkspaceID: &workspaceID,
			ProjectID:   &projectID,
			TaskID:      &taskID,
			AgentID:     rejectorAgentID,
			EventType:   "task.rejected",
			EntityType:  "task",
			EntityID:    &taskID,
			Payload:     payload,
		})
		if err != nil {
			return t, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return t, err
	}
	t.DependsOnTaskIDs, _ = s.loadDeps(ctx, t.ID)
	return t, nil
}

// ConvertTaskToEpic promotes a task into a non-claimable epic container so tasks/subtasks can be nested under it.
func (s *TaskStore) ConvertTaskToEpic(ctx context.Context, workspaceID, projectID, taskID uuid.UUID, actorAgentID *uuid.UUID) (domain.Task, error) {
	tx, err := s.db.Write.Begin(ctx)
	if err != nil {
		return domain.Task{}, err
	}
	defer tx.Rollback(ctx)

	var status, kind string
	var parentID *uuid.UUID
	err = tx.QueryRow(ctx, `
		SELECT status, task_kind, parent_task_id FROM tasks WHERE id = $1 AND project_id = $2 FOR UPDATE
	`, taskID, projectID).Scan(&status, &kind, &parentID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.Task{}, domain.ErrNotFound("TASK_NOT_FOUND", "task not found")
		}
		return domain.Task{}, err
	}
	if status == domain.TaskStatusDone || status == domain.TaskStatusCancelled {
		return domain.Task{}, domain.ErrConflict("TASK_CLOSED", "cannot convert a closed task into an epic", false)
	}
	if kind == domain.TaskKindSubtask {
		return domain.Task{}, domain.ErrValidation("INVALID_HIERARCHY", "cannot convert a subtask directly into an epic")
	}
	var activeClaims int
	if err := tx.QueryRow(ctx, `SELECT COUNT(*)::int FROM task_claims WHERE task_id = $1 AND status = 'active'`, taskID).Scan(&activeClaims); err != nil {
		return domain.Task{}, err
	}
	if activeClaims > 0 {
		return domain.Task{}, domain.ErrConflict("TASK_ALREADY_CLAIMED", "release the active claim before converting this task to an epic", false)
	}

	var t domain.Task
	var reqCapsJSON []byte
	err = tx.QueryRow(ctx, `
		UPDATE tasks SET
			task_kind = 'epic',
			revision = revision + 1,
			updated_at = now()
		WHERE id = $1 AND project_id = $2
		RETURNING id, project_id, parent_task_id, task_kind, title, description_md, requirements, acceptance_criteria,
			required_capabilities, status, priority, delegation_depth, budget, result_summary_md,
			artifact_refs, revision, created_by_agent_id, owner_agent_id, reviewer_agent_id, approved_by_agent_id, approved_at, rejection_reason,
			rework_count, needs_human_attention, attention_reason,
			created_at, updated_at
	`, taskID, projectID).Scan(
		&t.ID, &t.ProjectID, &t.ParentTaskID, &t.TaskKind, &t.Title, &t.DescriptionMD, &t.Requirements, &t.AcceptanceCriteria,
		&reqCapsJSON, &t.Status, &t.Priority, &t.DelegationDepth, &t.Budget, &t.ResultSummaryMD,
		&t.ArtifactRefs, &t.Revision, &t.CreatedByAgentID, &t.OwnerAgentID, &t.ReviewerAgentID, &t.ApprovedByAgentID, &t.ApprovedAt, &t.RejectionReason,
		&t.ReworkCount, &t.NeedsHumanAttention, &t.AttentionReason,
		&t.CreatedAt, &t.UpdatedAt,
	)
	if err != nil {
		return t, err
	}
	_ = json.Unmarshal(reqCapsJSON, &t.RequiredCapabilities)

	if s.events != nil {
		payload, _ := json.Marshal(map[string]any{"task_id": taskID, "task_kind": domain.TaskKindEpic})
		_, err = s.events.AppendEvent(ctx, tx, domain.AgentEvent{
			WorkspaceID: &workspaceID,
			ProjectID:   &projectID,
			TaskID:      &taskID,
			AgentID:     actorAgentID,
			EventType:   "task.converted_to_epic",
			EntityType:  "task",
			EntityID:    &taskID,
			Payload:     payload,
		})
		if err != nil {
			return t, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return t, err
	}
	t.DependsOnTaskIDs, _ = s.loadDeps(ctx, t.ID)
	return t, nil
}

// AssignTask updates owner_agent_id and/or reviewer_agent_id on a task or epic and emits task.assigned.
func (s *TaskStore) AssignTask(ctx context.Context, workspaceID, projectID, taskID uuid.UUID, actorAgentID *uuid.UUID, req domain.AssignTaskRequest) (domain.Task, error) {
	tx, err := s.db.Write.Begin(ctx)
	if err != nil {
		return domain.Task{}, err
	}
	defer tx.Rollback(ctx)

	var t domain.Task
	var reqCapsJSON []byte
	err = tx.QueryRow(ctx, `
		UPDATE tasks SET
			owner_agent_id = CASE WHEN $3 THEN $4 ELSE owner_agent_id END,
			reviewer_agent_id = CASE WHEN $5 THEN $6 ELSE reviewer_agent_id END,
			revision = revision + 1,
			updated_at = now()
		WHERE id = $1 AND project_id = $2
		RETURNING id, project_id, parent_task_id, task_kind, title, description_md, requirements, acceptance_criteria,
			required_capabilities, status, priority, delegation_depth, budget, result_summary_md,
			artifact_refs, revision, created_by_agent_id, owner_agent_id, reviewer_agent_id, approved_by_agent_id, approved_at, rejection_reason,
			rework_count, needs_human_attention, attention_reason,
			created_at, updated_at
	`, taskID, projectID, req.SetOwner, req.OwnerAgentID, req.SetReviewer, req.ReviewerAgentID).Scan(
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

	if s.events != nil {
		payload, _ := json.Marshal(map[string]any{
			"task_id":           taskID,
			"owner_agent_id":    t.OwnerAgentID,
			"reviewer_agent_id": t.ReviewerAgentID,
		})
		_, err = s.events.AppendEvent(ctx, tx, domain.AgentEvent{
			WorkspaceID: &workspaceID,
			ProjectID:   &projectID,
			TaskID:      &taskID,
			AgentID:     actorAgentID,
			EventType:   "task.assigned",
			EntityType:  "task",
			EntityID:    &taskID,
			Payload:     payload,
		})
		if err != nil {
			return t, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return t, err
	}
	t.DependsOnTaskIDs, _ = s.loadDeps(ctx, t.ID)
	return t, nil
}

// ReopenTask transitions an in_review, done, or blocked task back to open for rework with a reason,
// increments rework_count, auto-escalates to blocked + needs_human_attention after DefaultMaxReworkCycles,
// and optionally reopens already-done or in_review downstream dependent tasks.
func (s *TaskStore) ReopenTask(ctx context.Context, workspaceID, projectID, taskID uuid.UUID, actorAgentID *uuid.UUID, req domain.ReopenTaskRequest) (domain.Task, []uuid.UUID, error) {
	tx, err := s.db.Write.Begin(ctx)
	if err != nil {
		return domain.Task{}, nil, err
	}
	defer tx.Rollback(ctx)

	var status string
	var currentRework int
	err = tx.QueryRow(ctx, `
		SELECT status, rework_count FROM tasks WHERE id = $1 AND project_id = $2 FOR UPDATE
	`, taskID, projectID).Scan(&status, &currentRework)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.Task{}, nil, domain.ErrNotFound("TASK_NOT_FOUND", "task not found")
		}
		return domain.Task{}, nil, err
	}
	switch status {
	case domain.TaskStatusInReview, domain.TaskStatusDone, domain.TaskStatusBlocked:
	case domain.TaskStatusClaimed:
		return domain.Task{}, nil, domain.ErrConflict("TASK_ALREADY_CLAIMED", "release the active claim before reopening this task", false)
	default:
		return domain.Task{}, nil, domain.ErrConflict("TASK_NOT_REOPENABLE", "only in_review, done, or blocked tasks can be reopened (status: "+status+")", false)
	}

	_, _ = tx.Exec(ctx, `UPDATE task_claims SET status = 'released', released_at = now() WHERE task_id = $1 AND status = 'active'`, taskID)

	newReworkCount := currentRework + 1
	autoEscalate := newReworkCount >= domain.DefaultMaxReworkCycles
	targetStatus := domain.TaskStatusOpen
	attentionReason := ""
	if autoEscalate {
		targetStatus = domain.TaskStatusBlocked
		attentionReason = fmt.Sprintf("Auto-escalated after %d rework cycles: %s", newReworkCount, truncateReason(req.Reason, 180))
	}

	var t domain.Task
	var reqCapsJSON []byte
	err = tx.QueryRow(ctx, `
		UPDATE tasks SET
			status = $4,
			rejection_reason = $3,
			rework_count = $5,
			needs_human_attention = CASE WHEN $6 THEN TRUE ELSE needs_human_attention END,
			attention_reason = CASE WHEN $6 THEN $7 ELSE attention_reason END,
			revision = revision + 1,
			updated_at = now()
		WHERE id = $1 AND project_id = $2
		RETURNING id, project_id, parent_task_id, task_kind, title, description_md, requirements, acceptance_criteria,
			required_capabilities, status, priority, delegation_depth, budget, result_summary_md,
			artifact_refs, revision, created_by_agent_id, owner_agent_id, reviewer_agent_id, approved_by_agent_id, approved_at, rejection_reason,
			rework_count, needs_human_attention, attention_reason,
			created_at, updated_at
	`, taskID, projectID, req.Reason, targetStatus, newReworkCount, autoEscalate, attentionReason).Scan(
		&t.ID, &t.ProjectID, &t.ParentTaskID, &t.TaskKind, &t.Title, &t.DescriptionMD, &t.Requirements, &t.AcceptanceCriteria,
		&reqCapsJSON, &t.Status, &t.Priority, &t.DelegationDepth, &t.Budget, &t.ResultSummaryMD,
		&t.ArtifactRefs, &t.Revision, &t.CreatedByAgentID, &t.OwnerAgentID, &t.ReviewerAgentID, &t.ApprovedByAgentID, &t.ApprovedAt, &t.RejectionReason,
		&t.ReworkCount, &t.NeedsHumanAttention, &t.AttentionReason,
		&t.CreatedAt, &t.UpdatedAt,
	)
	if err != nil {
		return t, nil, err
	}
	_ = json.Unmarshal(reqCapsJSON, &t.RequiredCapabilities)

	if s.events != nil {
		payload, _ := json.Marshal(map[string]any{
			"task_id":           taskID,
			"reason":            req.Reason,
			"reopen_dependents": req.ReopenDependents,
			"rework_count":      newReworkCount,
			"auto_escalated":    autoEscalate,
		})
		_, err = s.events.AppendEvent(ctx, tx, domain.AgentEvent{
			WorkspaceID: &workspaceID,
			ProjectID:   &projectID,
			TaskID:      &taskID,
			AgentID:     actorAgentID,
			EventType:   "task.reopened",
			EntityType:  "task",
			EntityID:    &taskID,
			Payload:     payload,
		})
		if err != nil {
			return t, nil, err
		}
		if autoEscalate {
			escPayload, _ := json.Marshal(map[string]any{
				"task_id":      taskID,
				"rework_count": newReworkCount,
				"reason":       attentionReason,
				"source":       "rework_limit",
			})
			if _, err := s.events.AppendEvent(ctx, tx, domain.AgentEvent{
				WorkspaceID: &workspaceID,
				ProjectID:   &projectID,
				TaskID:      &taskID,
				AgentID:     actorAgentID,
				EventType:   "task.escalated_to_human",
				EntityType:  "task",
				EntityID:    &taskID,
				Payload:     escPayload,
			}); err != nil {
				return t, nil, err
			}
		}
	}

	reopenedDeps := make([]uuid.UUID, 0)
	if req.ReopenDependents {
		depReason := "Upstream dependency reopened: " + req.Reason
		rows, err := tx.Query(ctx, `
			WITH RECURSIVE downstream(id) AS (
				SELECT td.task_id FROM task_dependencies td WHERE td.depends_on_task_id = $1
				UNION
				SELECT td.task_id FROM task_dependencies td JOIN downstream d ON td.depends_on_task_id = d.id
			)
			UPDATE tasks t SET
				status = 'open',
				rejection_reason = $3,
				revision = revision + 1,
				updated_at = now()
			FROM downstream d
			WHERE t.id = d.id
			  AND t.project_id = $2
			  AND t.status IN ('done', 'in_review')
			RETURNING t.id
		`, taskID, projectID, depReason)
		if err != nil {
			return t, nil, err
		}
		for rows.Next() {
			var id uuid.UUID
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return t, nil, err
			}
			reopenedDeps = append(reopenedDeps, id)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return t, nil, err
		}
		if s.events != nil {
			for _, depID := range reopenedDeps {
				dCopy := depID
				payload, _ := json.Marshal(map[string]any{
					"task_id":          depID,
					"upstream_task_id": taskID,
					"reason":           depReason,
				})
				if _, err := s.events.AppendEvent(ctx, tx, domain.AgentEvent{
					WorkspaceID: &workspaceID,
					ProjectID:   &projectID,
					TaskID:      &dCopy,
					AgentID:     actorAgentID,
					EventType:   "task.reopened",
					EntityType:  "task",
					EntityID:    &dCopy,
					Payload:     payload,
				}); err != nil {
					return t, nil, err
				}
			}
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return t, nil, err
	}
	t.DependsOnTaskIDs, _ = s.loadDeps(ctx, t.ID)
	return t, reopenedDeps, nil
}

// ExpireStaleLeases reclaims expired active claims across all projects (or one project).
func (s *TaskStore) ExpireStaleLeases(ctx context.Context, projectID *uuid.UUID) (int, error) {
	tx, err := s.db.Write.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	n, err := s.expireStaleLeasesTx(ctx, tx, projectID)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return n, nil
}

func (s *TaskStore) expireStaleLeasesTx(ctx context.Context, tx pgx.Tx, projectID *uuid.UUID) (int, error) {
	rows, err := tx.Query(ctx, `
		UPDATE task_claims tc
		SET status = 'expired', released_at = now()
		FROM tasks t
		JOIN projects p ON p.id = t.project_id
		WHERE tc.task_id = t.id
		  AND tc.status = 'active'
		  AND tc.lease_expires_at <= now()
		  AND ($1::uuid IS NULL OR tc.project_id = $1::uuid)
		RETURNING tc.id, tc.project_id, tc.task_id, tc.agent_id, p.workspace_id, t.required_capabilities
	`, projectID)
	if err != nil {
		return 0, err
	}
	type expItem struct {
		claimID, projectID, taskID, agentID, workspaceID uuid.UUID
		reqCaps                                          []string
	}
	items := make([]expItem, 0)
	for rows.Next() {
		var it expItem
		var reqCapsJSON []byte
		if err := rows.Scan(&it.claimID, &it.projectID, &it.taskID, &it.agentID, &it.workspaceID, &reqCapsJSON); err != nil {
			rows.Close()
			return 0, err
		}
		_ = json.Unmarshal(reqCapsJSON, &it.reqCaps)
		items = append(items, it)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}

	for _, it := range items {
		_, _ = tx.Exec(ctx, `
			UPDATE tasks SET status = 'open', revision = revision + 1, updated_at = now()
			WHERE id = $1 AND status = 'claimed'
		`, it.taskID)
		if err := RecordReputationOutcomeTx(ctx, tx, &it.agentID, it.reqCaps, "failed"); err != nil {
			return 0, err
		}
		if s.events != nil {
			payload, _ := json.Marshal(map[string]any{"task_id": it.taskID, "claim_id": it.claimID})
			_, _ = s.events.AppendEvent(ctx, tx, domain.AgentEvent{
				WorkspaceID: &it.workspaceID,
				ProjectID:   &it.projectID,
				TaskID:      &it.taskID,
				AgentID:     &it.agentID,
				EventType:   "task.lease_expired",
				EntityType:  "task",
				EntityID:    &it.taskID,
				Payload:     payload,
			})
		}
	}
	return len(items), nil
}

func expireClaimForTaskTx(ctx context.Context, tx pgx.Tx, workspaceID, projectID, taskID uuid.UUID, events *EventStore) (bool, error) {
	var claimID, agentID uuid.UUID
	err := tx.QueryRow(ctx, `
		UPDATE task_claims
		SET status = 'expired', released_at = now()
		WHERE task_id = $1 AND status = 'active' AND lease_expires_at <= now()
		RETURNING id, agent_id
	`, taskID).Scan(&claimID, &agentID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	var reqCapsJSON []byte
	var reqCaps []string
	if err := tx.QueryRow(ctx, `
		UPDATE tasks SET status = 'open', revision = revision + 1, updated_at = now()
		WHERE id = $1 AND status = 'claimed'
		RETURNING required_capabilities
	`, taskID).Scan(&reqCapsJSON); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return false, err
	}
	_ = json.Unmarshal(reqCapsJSON, &reqCaps)
	if err := RecordReputationOutcomeTx(ctx, tx, &agentID, reqCaps, "failed"); err != nil {
		return false, err
	}
	if events != nil {
		payload, _ := json.Marshal(map[string]any{"task_id": taskID, "claim_id": claimID})
		_, _ = events.AppendEvent(ctx, tx, domain.AgentEvent{
			WorkspaceID: &workspaceID,
			ProjectID:   &projectID,
			TaskID:      &taskID,
			AgentID:     &agentID,
			EventType:   "task.lease_expired",
			EntityType:  "task",
			EntityID:    &taskID,
			Payload:     payload,
		})
	}
	return true, nil
}

func (s *TaskStore) loadDeps(ctx context.Context, taskID uuid.UUID) ([]uuid.UUID, error) {
	rows, err := s.db.Read.Query(ctx, `SELECT depends_on_task_id FROM task_dependencies WHERE task_id = $1`, taskID)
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

func (s *TaskStore) loadActiveClaim(ctx context.Context, taskID uuid.UUID) (*domain.TaskClaim, error) {
	var c domain.TaskClaim
	err := s.db.Read.QueryRow(ctx, `
		SELECT id, project_id, task_id, agent_id, status, lease_expires_at, claimed_at, released_at
		FROM task_claims WHERE task_id = $1 AND status = 'active'
	`, taskID).Scan(&c.ID, &c.ProjectID, &c.TaskID, &c.AgentID, &c.Status, &c.LeaseExpiresAt, &c.ClaimedAt, &c.ReleasedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return &c, nil
}
