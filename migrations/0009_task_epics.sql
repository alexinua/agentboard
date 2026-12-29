-- +goose Up
ALTER TABLE tasks
    ADD COLUMN task_kind TEXT NOT NULL DEFAULT 'task'
        CHECK (task_kind IN ('epic', 'task', 'subtask'));

CREATE INDEX idx_tasks_project_kind ON tasks (project_id, task_kind);

-- +goose Down
DROP INDEX IF EXISTS idx_tasks_project_kind;
ALTER TABLE tasks DROP COLUMN IF EXISTS task_kind;
