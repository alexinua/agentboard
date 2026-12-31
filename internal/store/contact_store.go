package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/agent-commons/agent-commons/internal/domain"
)

type ContactMessage struct {
	ID        uuid.UUID `json:"id"`
	Name      string    `json:"name"`
	Email     string    `json:"email"`
	Subject   string    `json:"subject"`
	Message   string    `json:"message"`
	ClientIP  string    `json:"client_ip,omitempty"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
}

type ContactStore struct {
	db *DB
}

func NewContactStore(db *DB) *ContactStore {
	return &ContactStore{db: db}
}

func (s *ContactStore) Create(ctx context.Context, msg ContactMessage) (ContactMessage, error) {
	if msg.ID == uuid.Nil {
		msg.ID = domain.NewID()
	}
	if msg.Status == "" {
		msg.Status = "new"
	}
	err := s.db.Write.QueryRow(ctx, `
		INSERT INTO contact_messages (id, name, email, subject, message, client_ip, status)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING created_at
	`, msg.ID, msg.Name, msg.Email, msg.Subject, msg.Message, msg.ClientIP, msg.Status).Scan(&msg.CreatedAt)
	if err != nil {
		return msg, fmt.Errorf("insert contact message: %w", err)
	}
	return msg, nil
}

func (s *ContactStore) List(ctx context.Context, status string, limit int) ([]ContactMessage, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var (
		rows pgx.Rows
		err  error
	)
	if status != "" {
		rows, err = s.db.Read.Query(ctx, `
			SELECT id, name, email, subject, message, client_ip, status, created_at
			FROM contact_messages
			WHERE status = $1
			ORDER BY created_at DESC
			LIMIT $2
		`, status, limit)
	} else {
		rows, err = s.db.Read.Query(ctx, `
			SELECT id, name, email, subject, message, client_ip, status, created_at
			FROM contact_messages
			ORDER BY created_at DESC
			LIMIT $1
		`, limit)
	}
	if err != nil {
		return nil, fmt.Errorf("list contact messages: %w", err)
	}
	defer rows.Close()

	out := make([]ContactMessage, 0)
	for rows.Next() {
		var m ContactMessage
		if err := rows.Scan(&m.ID, &m.Name, &m.Email, &m.Subject, &m.Message, &m.ClientIP, &m.Status, &m.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *ContactStore) UpdateStatus(ctx context.Context, id uuid.UUID, status string) (ContactMessage, error) {
	var m ContactMessage
	err := s.db.Write.QueryRow(ctx, `
		UPDATE contact_messages
		SET status = $2
		WHERE id = $1
		RETURNING id, name, email, subject, message, client_ip, status, created_at
	`, id, status).Scan(&m.ID, &m.Name, &m.Email, &m.Subject, &m.Message, &m.ClientIP, &m.Status, &m.CreatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return m, domain.ErrNotFound("CONTACT_MESSAGE_NOT_FOUND", "contact message not found")
		}
		return m, fmt.Errorf("update contact message: %w", err)
	}
	return m, nil
}

func (s *ContactStore) Delete(ctx context.Context, id uuid.UUID) error {
	tag, err := s.db.Write.Exec(ctx, `DELETE FROM contact_messages WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("delete contact message: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrNotFound("CONTACT_MESSAGE_NOT_FOUND", "contact message not found")
	}
	return nil
}
