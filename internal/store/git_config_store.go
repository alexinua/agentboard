package store

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/agent-commons/agent-commons/internal/domain"
)

// GitConfigStore manages per-project Git provider config, presets, and task accept/PR metadata.
type GitConfigStore struct {
	db     *DB
	events *EventStore
}

func NewGitConfigStore(db *DB, events *EventStore) *GitConfigStore {
	return &GitConfigStore{db: db, events: events}
}

func (s *GitConfigStore) GetProjectGitConfig(ctx context.Context, projectID uuid.UUID) (domain.ProjectGitConfig, error) {
	var cfg domain.ProjectGitConfig
	err := s.db.Read.QueryRow(ctx, `
		SELECT id, git_provider, git_installation_id, git_repo_full_name, git_host_url,
		       default_branch, project_mode, allow_self_review, merge_mode
		FROM projects WHERE id = $1
	`, projectID).Scan(
		&cfg.ProjectID, &cfg.GitProvider, &cfg.GitInstallationID, &cfg.GitRepoFullName, &cfg.GitHostURL,
		&cfg.DefaultBranch, &cfg.ProjectMode, &cfg.AllowSelfReview, &cfg.MergeMode,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return cfg, domain.ErrNotFound("PROJECT_NOT_FOUND", "project not found")
		}
		return cfg, err
	}
	return cfg, nil
}

func (s *GitConfigStore) UpdateProjectGitConfig(ctx context.Context, projectID uuid.UUID, req domain.UpdateProjectGitConfigRequest) (domain.ProjectGitConfig, error) {
	var cfg domain.ProjectGitConfig
	err := s.db.Write.QueryRow(ctx, `
		UPDATE projects SET
			git_provider = CASE WHEN $2::text IS NOT NULL THEN NULLIF($2::text, '') ELSE git_provider END,
			git_installation_id = COALESCE($3, git_installation_id),
			git_repo_full_name = COALESCE($4, git_repo_full_name),
			git_host_url = COALESCE($5, git_host_url),
			default_branch = COALESCE(NULLIF($6, ''), default_branch),
			project_mode = COALESCE($7, project_mode),
			allow_self_review = COALESCE($8, allow_self_review),
			merge_mode = COALESCE($9, merge_mode),
			revision = revision + 1,
			updated_at = now()
		WHERE id = $1
		RETURNING id, git_provider, git_installation_id, git_repo_full_name, git_host_url,
		          default_branch, project_mode, allow_self_review, merge_mode
	`, projectID, req.GitProvider, req.GitInstallationID, req.GitRepoFullName, req.GitHostURL,
		req.DefaultBranch, req.ProjectMode, req.AllowSelfReview, req.MergeMode).Scan(
		&cfg.ProjectID, &cfg.GitProvider, &cfg.GitInstallationID, &cfg.GitRepoFullName, &cfg.GitHostURL,
		&cfg.DefaultBranch, &cfg.ProjectMode, &cfg.AllowSelfReview, &cfg.MergeMode,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return cfg, domain.ErrNotFound("PROJECT_NOT_FOUND", "project not found")
		}
		return cfg, err
	}
	return cfg, nil
}

// LastSubmitterAgentID returns the most recent agent who claimed or submitted a task, used to enforce allow_self_review=false.
func (s *GitConfigStore) LastSubmitterAgentID(ctx context.Context, taskID uuid.UUID) (*uuid.UUID, error) {
	var aid uuid.UUID
	err := s.db.Read.QueryRow(ctx, `
		SELECT agent_id FROM agent_events
		WHERE task_id = $1 AND event_type IN ('task.completed', 'task.claimed') AND agent_id IS NOT NULL
		ORDER BY seq DESC
		LIMIT 1
	`, taskID).Scan(&aid)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &aid, nil
}

// AcceptTask transitions an in_review task to done, stores optional PR/merge SHA metadata, and appends task.accepted.
func (s *GitConfigStore) AcceptTask(ctx context.Context, workspaceID, projectID, taskID uuid.UUID, actorAgentID *uuid.UUID, req domain.AcceptTaskRequest) (domain.Task, error) {
	tx, err := s.db.Write.Begin(ctx)
	if err != nil {
		return domain.Task{}, err
	}
	defer tx.Rollback(ctx)

	var status string
	var revision int
	err = tx.QueryRow(ctx, `
		SELECT status, revision FROM tasks WHERE id = $1 AND project_id = $2 FOR UPDATE
	`, taskID, projectID).Scan(&status, &revision)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.Task{}, domain.ErrNotFound("TASK_NOT_FOUND", "task not found")
		}
		return domain.Task{}, err
	}
	if req.ExpectedRevision > 0 && revision != req.ExpectedRevision {
		return domain.Task{}, domain.ErrConflict("REVISION_CONFLICT", "task revision mismatch; refetch and retry", false)
	}
	if status != domain.TaskStatusInReview {
		return domain.Task{}, domain.ErrConflict("TASK_NOT_IN_REVIEW", "only in_review tasks can be accepted (status: "+status+")", false)
	}

	_, _ = tx.Exec(ctx, `UPDATE task_claims SET status = 'completed', released_at = now() WHERE task_id = $1 AND status = 'active'`, taskID)

	var t domain.Task
	var reqCapsJSON []byte
	err = tx.QueryRow(ctx, `
		UPDATE tasks SET
			status = 'done',
			result_summary_md = CASE WHEN $3 <> '' THEN $3 ELSE result_summary_md END,
			pr_url = CASE WHEN $4 <> '' THEN $4 ELSE pr_url END,
			pr_number = COALESCE($5, pr_number),
			pr_branch = CASE WHEN $6 <> '' THEN $6 ELSE pr_branch END,
			merge_commit_sha = CASE WHEN $7 <> '' THEN $7 ELSE merge_commit_sha END,
			revision = revision + 1,
			updated_at = now()
		WHERE id = $1 AND project_id = $2
		RETURNING id, project_id, parent_task_id, task_kind, title, description_md, requirements, acceptance_criteria,
			required_capabilities, status, priority, delegation_depth, budget, result_summary_md,
			artifact_refs, revision, created_by_agent_id, owner_agent_id, reviewer_agent_id, approved_by_agent_id, approved_at, rejection_reason,
			rework_count, needs_human_attention, attention_reason,
			created_at, updated_at
	`, taskID, projectID, req.SummaryMD, req.PRURL, req.PRNumber, req.PRBranch, req.MergeCommitSHA).Scan(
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

	if s.events != nil {
		payload, _ := json.Marshal(map[string]any{
			"task_id":          taskID,
			"pr_url":           req.PRURL,
			"merge_commit_sha": req.MergeCommitSHA,
		})
		if _, err := s.events.AppendEvent(ctx, tx, domain.AgentEvent{
			WorkspaceID: &workspaceID,
			ProjectID:   &projectID,
			TaskID:      &taskID,
			AgentID:     actorAgentID,
			EventType:   "task.accepted",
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
	return t, nil
}
