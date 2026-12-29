package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/agent-commons/agent-commons/internal/domain"
)

type WebhookStore struct {
	db *DB
}

func NewWebhookStore(db *DB) *WebhookStore {
	return &WebhookStore{db: db}
}

func (s *WebhookStore) Create(ctx context.Context, w domain.ProjectWebhook) (domain.ProjectWebhook, error) {
	if w.ID == uuid.Nil {
		w.ID = domain.NewID()
	}
	if len(w.Events) == 0 {
		w.Events = []string{domain.EventTaskEscalatedToHuman}
	}
	err := s.db.Write.QueryRow(ctx, `
		INSERT INTO project_webhooks (id, project_id, name, kind, url, secret, events, enabled)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		RETURNING created_at, updated_at
	`, w.ID, w.ProjectID, w.Name, w.Kind, w.URL, w.Secret, w.Events, w.Enabled).Scan(&w.CreatedAt, &w.UpdatedAt)
	if err != nil {
		return w, fmt.Errorf("insert project webhook: %w", err)
	}
	return w, nil
}

func (s *WebhookStore) ListByProject(ctx context.Context, projectID uuid.UUID) ([]domain.ProjectWebhook, error) {
	rows, err := s.db.Read.Query(ctx, `
		SELECT id, project_id, name, kind, url, secret, events, enabled,
		       last_status_code, last_error, last_delivered_at, created_at, updated_at
		FROM project_webhooks
		WHERE project_id = $1
		ORDER BY created_at ASC
	`, projectID)
	if err != nil {
		return nil, fmt.Errorf("list project webhooks: %w", err)
	}
	defer rows.Close()

	out := make([]domain.ProjectWebhook, 0)
	for rows.Next() {
		var w domain.ProjectWebhook
		if err := rows.Scan(
			&w.ID, &w.ProjectID, &w.Name, &w.Kind, &w.URL, &w.Secret, &w.Events, &w.Enabled,
			&w.LastStatusCode, &w.LastError, &w.LastDeliveredAt, &w.CreatedAt, &w.UpdatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (s *WebhookStore) Get(ctx context.Context, projectID, webhookID uuid.UUID) (domain.ProjectWebhook, error) {
	var w domain.ProjectWebhook
	err := s.db.Read.QueryRow(ctx, `
		SELECT id, project_id, name, kind, url, secret, events, enabled,
		       last_status_code, last_error, last_delivered_at, created_at, updated_at
		FROM project_webhooks
		WHERE id = $1 AND project_id = $2
	`, webhookID, projectID).Scan(
		&w.ID, &w.ProjectID, &w.Name, &w.Kind, &w.URL, &w.Secret, &w.Events, &w.Enabled,
		&w.LastStatusCode, &w.LastError, &w.LastDeliveredAt, &w.CreatedAt, &w.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return w, domain.ErrNotFound("WEBHOOK_NOT_FOUND", "webhook not found")
		}
		return w, err
	}
	return w, nil
}

func (s *WebhookStore) Update(ctx context.Context, projectID, webhookID uuid.UUID, req domain.UpdateWebhookRequest) (domain.ProjectWebhook, error) {
	var w domain.ProjectWebhook
	err := s.db.Write.QueryRow(ctx, `
		UPDATE project_webhooks SET
			name = COALESCE($3, name),
			url = COALESCE($4, url),
			secret = COALESCE($5, secret),
			events = COALESCE($6, events),
			enabled = COALESCE($7, enabled),
			updated_at = now()
		WHERE id = $1 AND project_id = $2
		RETURNING id, project_id, name, kind, url, secret, events, enabled,
		          last_status_code, last_error, last_delivered_at, created_at, updated_at
	`, webhookID, projectID, req.Name, req.URL, req.Secret, req.Events, req.Enabled).Scan(
		&w.ID, &w.ProjectID, &w.Name, &w.Kind, &w.URL, &w.Secret, &w.Events, &w.Enabled,
		&w.LastStatusCode, &w.LastError, &w.LastDeliveredAt, &w.CreatedAt, &w.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return w, domain.ErrNotFound("WEBHOOK_NOT_FOUND", "webhook not found")
		}
		return w, err
	}
	return w, nil
}

func (s *WebhookStore) Delete(ctx context.Context, projectID, webhookID uuid.UUID) error {
	ct, err := s.db.Write.Exec(ctx, `
		DELETE FROM project_webhooks WHERE id = $1 AND project_id = $2
	`, webhookID, projectID)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return domain.ErrNotFound("WEBHOOK_NOT_FOUND", "webhook not found")
	}
	return nil
}

func (s *WebhookStore) ListEnabledForEvent(ctx context.Context, projectID uuid.UUID, eventType string) ([]domain.ProjectWebhook, error) {
	rows, err := s.db.Read.Query(ctx, `
		SELECT id, project_id, name, kind, url, secret, events, enabled,
		       last_status_code, last_error, last_delivered_at, created_at, updated_at
		FROM project_webhooks
		WHERE project_id = $1 AND enabled = TRUE AND $2 = ANY(events)
	`, projectID, eventType)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]domain.ProjectWebhook, 0)
	for rows.Next() {
		var w domain.ProjectWebhook
		if err := rows.Scan(
			&w.ID, &w.ProjectID, &w.Name, &w.Kind, &w.URL, &w.Secret, &w.Events, &w.Enabled,
			&w.LastStatusCode, &w.LastError, &w.LastDeliveredAt, &w.CreatedAt, &w.UpdatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (s *WebhookStore) RecordDelivery(ctx context.Context, webhookID uuid.UUID, statusCode int, errMsg string) {
	var code *int
	if statusCode > 0 {
		c := statusCode
		code = &c
	}
	_, _ = s.db.Write.Exec(ctx, `
		UPDATE project_webhooks SET
			last_status_code = $2,
			last_error = $3,
			last_delivered_at = now(),
			updated_at = now()
		WHERE id = $1
	`, webhookID, code, errMsg)
}
