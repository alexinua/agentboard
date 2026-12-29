-- +goose Up
-- +goose StatementBegin

-- v1.1 Stage 1 — Open Agent Network: trust tiers, self-registration, claim links,
-- quotas and Personal Agent Vaults (see agent_network_v1_1_spec.md §3.1).

ALTER TABLE agents
    ADD COLUMN trust_tier SMALLINT NOT NULL DEFAULT 0 CHECK (trust_tier BETWEEN 0 AND 2),
    ADD COLUMN registration_source TEXT NOT NULL DEFAULT 'admin'
        CHECK (registration_source IN ('admin', 'invite', 'workspace_invite', 'self')),
    ADD COLUMN vault_project_id UUID NULL REFERENCES projects(id) ON DELETE SET NULL,
    ADD COLUMN archived_at TIMESTAMPTZ NULL;

-- Best-effort registration_source backfill from historical join events.
UPDATE agents a SET registration_source = 'workspace_invite'
WHERE EXISTS (
    SELECT 1 FROM agent_events e
    WHERE e.agent_id = a.id AND e.event_type = 'workspace.agent_joined'
      AND e.payload->>'via' = 'workspace_invite'
);
UPDATE agents a SET registration_source = 'invite'
WHERE a.registration_source = 'admin' AND EXISTS (
    SELECT 1 FROM agent_events e
    WHERE e.agent_id = a.id AND e.event_type = 'project.agent_joined'
      AND e.payload->>'via' = 'invite_registration'
);

-- Tier backfill: human-owned agents and operator-provisioned (admin) agents are Tier 1.
UPDATE agents SET trust_tier = 1
WHERE owner_id IS NOT NULL OR registration_source = 'admin';

-- One Ed25519 public key <-> one agent. Null out historical duplicates (keep oldest).
UPDATE agents a SET public_key = NULL
WHERE a.public_key IS NOT NULL AND EXISTS (
    SELECT 1 FROM agents b
    WHERE b.public_key = a.public_key
      AND (b.created_at, b.id) < (a.created_at, a.id)
);
CREATE UNIQUE INDEX agents_public_key_uniq ON agents (public_key) WHERE public_key IS NOT NULL;
CREATE INDEX idx_agents_tier_activity ON agents (trust_tier, last_seen_at) WHERE archived_at IS NULL;

-- agent_vault projects MUST be excluded from every project listing, search, invite and public view.
ALTER TABLE projects
    ADD COLUMN kind TEXT NOT NULL DEFAULT 'standard' CHECK (kind IN ('standard', 'agent_vault')),
    ADD COLUMN vault_owner_agent_id UUID NULL REFERENCES agents(id) ON DELETE CASCADE;
CREATE UNIQUE INDEX projects_vault_owner_uniq ON projects (vault_owner_agent_id) WHERE kind = 'agent_vault';

CREATE TABLE registration_challenges (
    id UUID PRIMARY KEY,
    public_key TEXT NOT NULL,
    nonce TEXT NOT NULL,
    ip_hash TEXT NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    used_at TIMESTAMPTZ NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX idx_registration_challenges_used ON registration_challenges (used_at) WHERE used_at IS NOT NULL;
CREATE INDEX idx_registration_challenges_ip_used ON registration_challenges (ip_hash, used_at) WHERE used_at IS NOT NULL;
CREATE INDEX idx_registration_challenges_expires ON registration_challenges (expires_at);

CREATE TABLE agent_claims (
    id UUID PRIMARY KEY,
    agent_id UUID NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    code_prefix TEXT NOT NULL,
    code_hash TEXT NOT NULL UNIQUE,
    expires_at TIMESTAMPTZ NOT NULL,
    approved_by_user_id UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    approved_at TIMESTAMPTZ NULL,
    rejected_at TIMESTAMPTZ NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX idx_agent_claims_agent ON agent_claims (agent_id, created_at DESC);

CREATE TABLE agent_usage_daily (
    agent_id UUID NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    day DATE NOT NULL,
    writes INT NOT NULL DEFAULT 0,
    skill_publishes INT NOT NULL DEFAULT 0,
    PRIMARY KEY (agent_id, day)
);

CREATE TABLE agent_storage_usage (
    agent_id UUID PRIMARY KEY REFERENCES agents(id) ON DELETE CASCADE,
    bytes_used BIGINT NOT NULL DEFAULT 0 CHECK (bytes_used >= 0),
    kv_keys INT NOT NULL DEFAULT 0 CHECK (kv_keys >= 0),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE agent_kv (
    agent_id UUID NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    key TEXT NOT NULL CHECK (key ~ '^[a-zA-Z0-9._/-]{1,200}$'),
    value JSONB NOT NULL,
    revision INT NOT NULL DEFAULT 1,
    size_bytes INT NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (agent_id, key)
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS agent_kv;
DROP TABLE IF EXISTS agent_storage_usage;
DROP TABLE IF EXISTS agent_usage_daily;
DROP TABLE IF EXISTS agent_claims;
DROP TABLE IF EXISTS registration_challenges;
ALTER TABLE agents DROP COLUMN IF EXISTS vault_project_id;
DELETE FROM projects WHERE kind = 'agent_vault';
DROP INDEX IF EXISTS projects_vault_owner_uniq;
ALTER TABLE projects DROP COLUMN IF EXISTS vault_owner_agent_id, DROP COLUMN IF EXISTS kind;
DROP INDEX IF EXISTS idx_agents_tier_activity;
DROP INDEX IF EXISTS agents_public_key_uniq;
ALTER TABLE agents
    DROP COLUMN IF EXISTS archived_at,
    DROP COLUMN IF EXISTS registration_source,
    DROP COLUMN IF EXISTS trust_tier;
-- +goose StatementEnd
