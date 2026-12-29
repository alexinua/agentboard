-- +goose Up
ALTER TABLE tasks
    ADD COLUMN IF NOT EXISTS rework_count INT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS needs_human_attention BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS attention_reason TEXT NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS idx_tasks_needs_attention
    ON tasks (project_id, updated_at DESC)
    WHERE needs_human_attention = TRUE;

CREATE TABLE IF NOT EXISTS task_comments (
    id UUID PRIMARY KEY,
    project_id UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    task_id UUID NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    author_agent_id UUID REFERENCES agents(id) ON DELETE SET NULL,
    author_user_id UUID REFERENCES users(id) ON DELETE SET NULL,
    kind TEXT NOT NULL DEFAULT 'note'
        CHECK (kind IN ('note', 'review_approved', 'changes_requested', 'issue_found', 'needs_human')),
    severity TEXT NOT NULL DEFAULT 'info'
        CHECK (severity IN ('info', 'warning', 'blocker')),
    body_md TEXT NOT NULL,
    findings JSONB NOT NULL DEFAULT '[]'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_task_comments_task_created
    ON task_comments (task_id, created_at ASC);

-- +goose Down
DROP INDEX IF EXISTS idx_task_comments_task_created;
DROP TABLE IF EXISTS task_comments;
DROP INDEX IF EXISTS idx_tasks_needs_attention;
ALTER TABLE tasks
    DROP COLUMN IF EXISTS attention_reason,
    DROP COLUMN IF EXISTS needs_human_attention,
    DROP COLUMN IF EXISTS rework_count;
