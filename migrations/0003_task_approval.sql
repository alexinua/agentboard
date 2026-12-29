-- +goose Up
-- +goose StatementBegin
DO $$
DECLARE
    con_name TEXT;
BEGIN
    SELECT c.conname INTO con_name
    FROM pg_constraint c
    WHERE c.conrelid = 'tasks'::regclass
      AND c.contype = 'c'
      AND pg_get_constraintdef(c.oid) LIKE '%status%'
      AND pg_get_constraintdef(c.oid) LIKE '%claimed%';
    IF con_name IS NOT NULL THEN
        EXECUTE format('ALTER TABLE tasks DROP CONSTRAINT %I', con_name);
    END IF;
END $$;

ALTER TABLE tasks
    ADD CONSTRAINT tasks_status_check
    CHECK (status IN ('pending_approval', 'open', 'claimed', 'in_review', 'done', 'blocked', 'cancelled'));

ALTER TABLE tasks
    ADD COLUMN IF NOT EXISTS approved_by_agent_id UUID REFERENCES agents(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS approved_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS rejection_reason TEXT NOT NULL DEFAULT '';
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
UPDATE tasks SET status = 'cancelled' WHERE status = 'pending_approval';

ALTER TABLE tasks DROP CONSTRAINT IF EXISTS tasks_status_check;
ALTER TABLE tasks
    ADD CONSTRAINT tasks_status_check
    CHECK (status IN ('open', 'claimed', 'in_review', 'done', 'blocked', 'cancelled'));

ALTER TABLE tasks
    DROP COLUMN IF EXISTS rejection_reason,
    DROP COLUMN IF EXISTS approved_at,
    DROP COLUMN IF EXISTS approved_by_agent_id;
-- +goose StatementEnd
