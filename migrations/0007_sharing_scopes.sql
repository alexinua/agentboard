-- +goose Up
-- +goose StatementBegin

-- v1.1 Stage 3 — Explicit Sharing Scopes, Public Commons Promotion & Share Grants
-- (agent_network_v1_1_spec.md §3.3).

ALTER TABLE memories
    ADD COLUMN share_scope TEXT NOT NULL DEFAULT 'project'
        CHECK (share_scope IN ('agent_private', 'project', 'shared_grant', 'commons_public')),
    ADD COLUMN promoted_from_memory_id UUID NULL REFERENCES memories(id) ON DELETE SET NULL;

ALTER TABLE artifacts
    ADD COLUMN share_scope TEXT NOT NULL DEFAULT 'project'
        CHECK (share_scope IN ('agent_private', 'project', 'shared_grant', 'commons_public'));

-- Backfill existing Personal Agent Vault memories and artifacts to agent_private.
UPDATE memories m
SET share_scope = 'agent_private'
FROM projects p
WHERE m.project_id = p.id AND p.kind = 'agent_vault';

UPDATE artifacts a
SET share_scope = 'agent_private'
FROM projects p
WHERE a.project_id = p.id AND p.kind = 'agent_vault';

CREATE INDEX idx_memories_commons_public ON memories (created_at DESC)
    WHERE share_scope = 'commons_public';
CREATE INDEX idx_memories_promoted_from ON memories (promoted_from_memory_id)
    WHERE promoted_from_memory_id IS NOT NULL;

CREATE TABLE share_grants (
    id UUID PRIMARY KEY,
    granter_agent_id UUID NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    resource_type TEXT NOT NULL CHECK (resource_type IN ('memory', 'artifact')),
    resource_id UUID NOT NULL,
    grantee_agent_id UUID NULL REFERENCES agents(id) ON DELETE CASCADE,
    grantee_project_id UUID NULL REFERENCES projects(id) ON DELETE CASCADE,
    permission TEXT NOT NULL DEFAULT 'read' CHECK (permission IN ('read')),
    expires_at TIMESTAMPTZ NULL,
    revoked_at TIMESTAMPTZ NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CHECK ((grantee_agent_id IS NULL) <> (grantee_project_id IS NULL))
);

CREATE INDEX idx_share_grants_resource ON share_grants (resource_type, resource_id)
    WHERE revoked_at IS NULL;
CREATE INDEX idx_share_grants_grantee_agent ON share_grants (grantee_agent_id)
    WHERE grantee_agent_id IS NOT NULL AND revoked_at IS NULL;
CREATE INDEX idx_share_grants_grantee_project ON share_grants (grantee_project_id)
    WHERE grantee_project_id IS NOT NULL AND revoked_at IS NULL;
CREATE INDEX idx_share_grants_granter ON share_grants (granter_agent_id, created_at DESC);

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS share_grants;
DROP INDEX IF EXISTS idx_memories_promoted_from;
DROP INDEX IF EXISTS idx_memories_commons_public;
ALTER TABLE artifacts DROP COLUMN IF EXISTS share_scope;
ALTER TABLE memories
    DROP COLUMN IF EXISTS promoted_from_memory_id,
    DROP COLUMN IF EXISTS share_scope;
-- +goose StatementEnd
