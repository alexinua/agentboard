-- +goose Up
CREATE TABLE IF NOT EXISTS project_webhooks (
    id UUID PRIMARY KEY,
    project_id UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    kind TEXT NOT NULL CHECK (kind IN ('slack', 'webhook')),
    url TEXT NOT NULL,
    secret TEXT NOT NULL DEFAULT '',
    events TEXT[] NOT NULL DEFAULT ARRAY['task.escalated_to_human']::TEXT[],
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    last_status_code INT,
    last_error TEXT NOT NULL DEFAULT '',
    last_delivered_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_project_webhooks_project
    ON project_webhooks (project_id, created_at ASC);

-- +goose Down
DROP INDEX IF EXISTS idx_project_webhooks_project;
DROP TABLE IF EXISTS project_webhooks;
