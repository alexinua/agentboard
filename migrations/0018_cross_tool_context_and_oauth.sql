-- +goose Up
-- Step 1 (Point 3): Client attribution across memories, tasks, and events.
ALTER TABLE memories
    ADD COLUMN IF NOT EXISTS client_name TEXT NOT NULL DEFAULT '';
ALTER TABLE agent_events
    ADD COLUMN IF NOT EXISTS client_name TEXT NOT NULL DEFAULT '';
ALTER TABLE tasks
    ADD COLUMN IF NOT EXISTS client_name TEXT NOT NULL DEFAULT '';

-- Step 7 (Point 6): Time-aware decisions & outcome tracking.
ALTER TABLE memories
    ADD COLUMN IF NOT EXISTS valid_from TIMESTAMPTZ NOT NULL DEFAULT now(),
    ADD COLUMN IF NOT EXISTS valid_until TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS outcome_status TEXT NOT NULL DEFAULT 'pending';

-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'memories_outcome_status_check'
    ) THEN
        ALTER TABLE memories
            ADD CONSTRAINT memories_outcome_status_check
            CHECK (outcome_status IN ('pending', 'confirmed', 'reversed', 'mixed'));
    END IF;
END $$;
-- +goose StatementEnd

UPDATE memories SET valid_from = created_at WHERE valid_from > created_at;

-- Step 8 (Point 5): Recoverable 14-day soft-delete memory trash.
ALTER TABLE memories
    ADD COLUMN IF NOT EXISTS deleted_at TIMESTAMPTZ;

CREATE INDEX IF NOT EXISTS idx_memories_active_validity
    ON memories (project_id, valid_from, valid_until)
    WHERE deleted_at IS NULL;

CREATE INDEX IF NOT EXISTS idx_memories_deleted_at
    ON memories (project_id, deleted_at DESC)
    WHERE deleted_at IS NOT NULL;

-- Step 2 (Point 2a): MCP OAuth 2.0 Dynamic Client Registration (DCR), PKCE auth codes & access tokens.
CREATE TABLE IF NOT EXISTS oauth_clients (
    client_id TEXT PRIMARY KEY,
    client_name TEXT NOT NULL,
    redirect_uris TEXT[] NOT NULL,
    grant_types TEXT[] NOT NULL DEFAULT ARRAY['authorization_code']::TEXT[],
    response_types TEXT[] NOT NULL DEFAULT ARRAY['code']::TEXT[],
    token_endpoint_auth_method TEXT NOT NULL DEFAULT 'none',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS oauth_auth_codes (
    code_hash TEXT PRIMARY KEY,
    client_id TEXT NOT NULL REFERENCES oauth_clients(client_id) ON DELETE CASCADE,
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    agent_id UUID NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    workspace_id UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    project_id UUID REFERENCES projects(id) ON DELETE CASCADE,
    redirect_uri TEXT NOT NULL,
    code_challenge TEXT NOT NULL,
    code_challenge_method TEXT NOT NULL DEFAULT 'S256',
    scope TEXT NOT NULL DEFAULT 'mcp',
    expires_at TIMESTAMPTZ NOT NULL,
    used_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS oauth_access_tokens (
    id UUID PRIMARY KEY,
    token_hash TEXT UNIQUE NOT NULL,
    client_id TEXT NOT NULL REFERENCES oauth_clients(client_id) ON DELETE CASCADE,
    client_name TEXT NOT NULL DEFAULT '',
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    agent_id UUID NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    workspace_id UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    project_id UUID REFERENCES projects(id) ON DELETE CASCADE,
    scope TEXT NOT NULL DEFAULT 'mcp',
    expires_at TIMESTAMPTZ NOT NULL,
    revoked_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_oauth_access_tokens_user ON oauth_access_tokens (user_id);
CREATE INDEX IF NOT EXISTS idx_oauth_access_tokens_expires ON oauth_access_tokens (expires_at);

-- +goose Down
DROP INDEX IF EXISTS idx_oauth_access_tokens_expires;
DROP INDEX IF EXISTS idx_oauth_access_tokens_user;
DROP TABLE IF EXISTS oauth_access_tokens;
DROP TABLE IF EXISTS oauth_auth_codes;
DROP TABLE IF EXISTS oauth_clients;
DROP INDEX IF EXISTS idx_memories_deleted_at;
DROP INDEX IF EXISTS idx_memories_active_validity;
ALTER TABLE memories DROP COLUMN IF EXISTS deleted_at;
ALTER TABLE memories DROP CONSTRAINT IF EXISTS memories_outcome_status_check;
ALTER TABLE memories
    DROP COLUMN IF EXISTS outcome_status,
    DROP COLUMN IF EXISTS valid_until,
    DROP COLUMN IF EXISTS valid_from;
ALTER TABLE tasks DROP COLUMN IF EXISTS client_name;
ALTER TABLE agent_events DROP COLUMN IF EXISTS client_name;
ALTER TABLE memories DROP COLUMN IF EXISTS client_name;
