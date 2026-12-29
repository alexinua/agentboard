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

type JobStore struct {
	db *DB
}

func NewJobStore(db *DB) *JobStore {
	return &JobStore{db: db}
}

func (s *JobStore) EnqueueJob(ctx context.Context, projectID *uuid.UUID, jobType string, payload any, runAt time.Time, maxAttempts int) (domain.Job, error) {
	if maxAttempts <= 0 {
		maxAttempts = 5
	}
	if runAt.IsZero() {
		runAt = time.Now().UTC()
	}
	payloadBytes := json.RawMessage(`{}`)
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return domain.Job{}, fmt.Errorf("marshal job payload: %w", err)
		}
		payloadBytes = b
	}

	j := domain.Job{
		ID:          domain.NewID(),
		ProjectID:   projectID,
		JobType:     jobType,
		Payload:     payloadBytes,
		Status:      domain.JobStatusPending,
		RunAt:       runAt,
		MaxAttempts: maxAttempts,
	}
	err := s.db.Write.QueryRow(ctx, `
		INSERT INTO jobs (id, project_id, job_type, payload, status, run_at, attempts, max_attempts)
		VALUES ($1, $2, $3, $4, 'pending', $5, 0, $6)
		RETURNING created_at, updated_at
	`, j.ID, j.ProjectID, j.JobType, j.Payload, j.RunAt, j.MaxAttempts).Scan(&j.CreatedAt, &j.UpdatedAt)
	if err != nil {
		return j, fmt.Errorf("enqueue job: %w", err)
	}
	return j, nil
}

// ClaimNextJob atomically claims one due pending job using FOR UPDATE SKIP LOCKED
// so concurrent worker processes never execute the same job simultaneously.
func (s *JobStore) ClaimNextJob(ctx context.Context) (*domain.Job, error) {
	var j domain.Job
	err := s.db.Write.QueryRow(ctx, `
		UPDATE jobs
		SET status = 'running', attempts = attempts + 1, updated_at = now()
		WHERE id = (
			SELECT id FROM jobs
			WHERE status = 'pending' AND run_at <= now()
			ORDER BY run_at ASC, created_at ASC
			FOR UPDATE SKIP LOCKED
			LIMIT 1
		)
		RETURNING id, project_id, job_type, payload, status, run_at, attempts, max_attempts, last_error, created_at, updated_at
	`).Scan(
		&j.ID, &j.ProjectID, &j.JobType, &j.Payload, &j.Status,
		&j.RunAt, &j.Attempts, &j.MaxAttempts, &j.LastError, &j.CreatedAt, &j.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("claim next job: %w", err)
	}
	return &j, nil
}

func (s *JobStore) CompleteJob(ctx context.Context, id uuid.UUID) error {
	_, err := s.db.Write.Exec(ctx, `
		UPDATE jobs SET status = 'done', last_error = '', updated_at = now() WHERE id = $1
	`, id)
	return err
}

func (s *JobStore) FailJob(ctx context.Context, job domain.Job, errMsg string, baseDelay time.Duration) error {
	if baseDelay <= 0 {
		baseDelay = 2 * time.Second
	}
	if job.Attempts >= job.MaxAttempts {
		_, err := s.db.Write.Exec(ctx, `
			UPDATE jobs SET status = 'failed', last_error = $2, updated_at = now() WHERE id = $1
		`, job.ID, errMsg)
		return err
	}
	shift := job.Attempts - 1
	if shift < 0 {
		shift = 0
	}
	if shift > 10 {
		shift = 10
	}
	delay := baseDelay * time.Duration(1<<shift)
	if delay > 5*time.Minute {
		delay = 5 * time.Minute
	}
	nextRun := time.Now().UTC().Add(delay)
	_, err := s.db.Write.Exec(ctx, `
		UPDATE jobs SET status = 'pending', run_at = $2, last_error = $3, updated_at = now() WHERE id = $1
	`, job.ID, nextRun, errMsg)
	return err
}

func (s *JobStore) GetJob(ctx context.Context, id uuid.UUID) (domain.Job, error) {
	var j domain.Job
	err := s.db.Read.QueryRow(ctx, `
		SELECT id, project_id, job_type, payload, status, run_at, attempts, max_attempts, last_error, created_at, updated_at
		FROM jobs WHERE id = $1
	`, id).Scan(
		&j.ID, &j.ProjectID, &j.JobType, &j.Payload, &j.Status,
		&j.RunAt, &j.Attempts, &j.MaxAttempts, &j.LastError, &j.CreatedAt, &j.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return j, domain.ErrNotFound("JOB_NOT_FOUND", "job not found")
		}
		return j, err
	}
	return j, nil
}
