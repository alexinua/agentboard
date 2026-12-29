-- +goose Up
ALTER TABLE tasks
    ADD COLUMN owner_agent_id UUID REFERENCES agents(id) ON DELETE SET NULL,
    ADD COLUMN reviewer_agent_id UUID REFERENCES agents(id) ON DELETE SET NULL;

CREATE INDEX idx_tasks_owner_agent ON tasks (project_id, owner_agent_id) WHERE owner_agent_id IS NOT NULL;
CREATE INDEX idx_tasks_reviewer_agent ON tasks (project_id, reviewer_agent_id) WHERE reviewer_agent_id IS NOT NULL;

-- +goose Down
DROP INDEX IF EXISTS idx_tasks_reviewer_agent;
DROP INDEX IF EXISTS idx_tasks_owner_agent;
ALTER TABLE tasks
    DROP COLUMN IF EXISTS reviewer_agent_id,
    DROP COLUMN IF EXISTS owner_agent_id;
