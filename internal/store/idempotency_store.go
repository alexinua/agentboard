package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

type IdempotencyRecord struct {
	ActorScope   string
	Key          string
	Method       string
	Path         string
	RequestHash  string
	StatusCode   int
	ResponseBody json.RawMessage
}

type IdempotencyStore struct {
	db *DB
}

func NewIdempotencyStore(db *DB) *IdempotencyStore {
	return &IdempotencyStore{db: db}
}

func (s *IdempotencyStore) Lookup(ctx context.Context, actorScope, key string) (IdempotencyRecord, bool, error) {
	var r IdempotencyRecord
	err := s.db.Read.QueryRow(ctx, `
		SELECT actor_scope, key, method, path, request_hash, status_code, response_body
		FROM idempotency_keys
		WHERE actor_scope = $1 AND key = $2 AND expires_at > now()
	`, actorScope, key).Scan(&r.ActorScope, &r.Key, &r.Method, &r.Path, &r.RequestHash, &r.StatusCode, &r.ResponseBody)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return r, false, nil
		}
		return r, false, err
	}
	return r, true, nil
}

func (s *IdempotencyStore) Save(ctx context.Context, r IdempotencyRecord) error {
	if len(r.ResponseBody) == 0 || !json.Valid(r.ResponseBody) {
		return nil
	}
	expiresAt := time.Now().UTC().Add(24 * time.Hour)
	_, err := s.db.Write.Exec(ctx, `
		INSERT INTO idempotency_keys (actor_scope, key, method, path, request_hash, status_code, response_body, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		ON CONFLICT (actor_scope, key) DO NOTHING
	`, r.ActorScope, r.Key, r.Method, r.Path, r.RequestHash, r.StatusCode, r.ResponseBody, expiresAt)
	return err
}
