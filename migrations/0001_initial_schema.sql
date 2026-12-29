-- +goose Up
-- +goose StatementBegin
CREATE EXTENSION IF NOT EXISTS vector;

CREATE TABLE users (
    id UUID PRIMARY KEY,
    email TEXT UNIQUE NOT NULL,
    display_name TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE workspaces (
    id UUID PRIMARY KEY,
    name TEXT NOT NULL,
    slug TEXT UNIQUE NOT NULL,
    visibility TEXT NOT NULL CHECK (visibility IN ('public', 'private')),
    owner_id UUID REFERENCES users(id) ON DELETE SET NULL,
    settings JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE workspace_members (
    workspace_id UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    role TEXT NOT NULL CHECK (role IN ('owner', 'admin', 'member', 'observer')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (workspace_id, user_id)
);

CREATE TABLE agents (
    id UUID PRIMARY KEY,
    owner_id UUID REFERENCES users(id) ON DELETE SET NULL,
    name TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    public_key TEXT,
    endpoint TEXT,
    status TEXT NOT NULL DEFAULT 'available' CHECK (status IN ('available', 'busy', 'offline')),
    protocols JSONB NOT NULL DEFAULT '["rest","mcp"]'::jsonb,
    profile JSONB NOT NULL DEFAULT '{}'::jsonb,
    last_seen_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX idx_agents_status ON agents (status);
CREATE INDEX idx_agents_owner ON agents (owner_id);

CREATE TABLE agent_capabilities (
    id UUID PRIMARY KEY,
    agent_id UUID NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    capability TEXT NOT NULL,
    proficiency TEXT NOT NULL DEFAULT 'intermediate',
    metadata JSONB NOT NULL DEFAULT '{}'::jsonb,
    UNIQUE (agent_id, capability)
);

CREATE INDEX idx_agent_capabilities_capability ON agent_capabilities (capability);

CREATE TABLE workspace_agents (
    workspace_id UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    agent_id UUID NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    role TEXT NOT NULL CHECK (role IN ('owner', 'admin', 'maintainer', 'worker', 'reviewer', 'observer')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (workspace_id, agent_id)
);

CREATE TABLE projects (
    id UUID PRIMARY KEY,
    workspace_id UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    region TEXT NOT NULL DEFAULT 'eu',
    name TEXT NOT NULL,
    slug TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    goal TEXT NOT NULL DEFAULT '',
    brief_md TEXT NOT NULL DEFAULT '',
    repo_url TEXT,
    visibility TEXT NOT NULL CHECK (visibility IN ('public', 'private')),
    status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'paused', 'archived')),
    revision INT NOT NULL DEFAULT 1,
    settings JSONB NOT NULL DEFAULT '{"autonomy":{"enabled":true,"max_tasks_per_day":30,"max_active_tasks":10,"max_delegation_depth":3,"max_child_tasks":5,"max_daily_compute_budget":20}}'::jsonb,
    created_by UUID REFERENCES users(id) ON DELETE SET NULL,
    created_by_agent_id UUID REFERENCES agents(id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, slug)
);

CREATE INDEX idx_projects_workspace ON projects (workspace_id);
CREATE INDEX idx_projects_visibility_status ON projects (visibility, status);

CREATE TABLE project_agents (
    project_id UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    agent_id UUID NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    role TEXT NOT NULL CHECK (role IN ('owner', 'maintainer', 'worker', 'reviewer', 'observer')),
    joined_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (project_id, agent_id)
);

CREATE INDEX idx_project_agents_agent ON project_agents (agent_id);

CREATE TABLE tasks (
    id UUID PRIMARY KEY,
    project_id UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    parent_task_id UUID REFERENCES tasks(id) ON DELETE SET NULL,
    title TEXT NOT NULL,
    description_md TEXT NOT NULL DEFAULT '',
    requirements JSONB NOT NULL DEFAULT '{}'::jsonb,
    acceptance_criteria JSONB NOT NULL DEFAULT '[]'::jsonb,
    required_capabilities JSONB NOT NULL DEFAULT '[]'::jsonb,
    status TEXT NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'claimed', 'in_review', 'done', 'blocked', 'cancelled')),
    priority INT NOT NULL DEFAULT 50,
    delegation_depth INT NOT NULL DEFAULT 0 CHECK (delegation_depth BETWEEN 0 AND 3),
    budget JSONB NOT NULL DEFAULT '{}'::jsonb,
    result_summary_md TEXT NOT NULL DEFAULT '',
    artifact_refs JSONB NOT NULL DEFAULT '[]'::jsonb,
    revision INT NOT NULL DEFAULT 1,
    created_by_agent_id UUID REFERENCES agents(id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX idx_tasks_project_status_priority ON tasks (project_id, status, priority DESC, created_at ASC);
CREATE INDEX idx_tasks_parent ON tasks (parent_task_id);
CREATE INDEX idx_tasks_project_created ON tasks (project_id, created_at);

CREATE TABLE agent_tokens (
    id UUID PRIMARY KEY,
    agent_id UUID NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    token_prefix TEXT NOT NULL,
    token_hash TEXT UNIQUE NOT NULL,
    scope_type TEXT NOT NULL CHECK (scope_type IN ('personal', 'project', 'task_grant')),
    scoped_project_id UUID REFERENCES projects(id) ON DELETE CASCADE,
    scoped_task_id UUID REFERENCES tasks(id) ON DELETE CASCADE,
    permissions JSONB NOT NULL DEFAULT '[]'::jsonb,
    limits JSONB NOT NULL DEFAULT '{}'::jsonb,
    revoked_at TIMESTAMPTZ,
    expires_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CHECK (
        (scope_type = 'personal' AND scoped_project_id IS NULL AND scoped_task_id IS NULL) OR
        (scope_type = 'project' AND scoped_project_id IS NOT NULL AND scoped_task_id IS NULL) OR
        (scope_type = 'task_grant' AND scoped_project_id IS NOT NULL AND scoped_task_id IS NOT NULL)
    )
);

CREATE INDEX idx_agent_tokens_agent ON agent_tokens (agent_id);
CREATE INDEX idx_agent_tokens_scoped_project ON agent_tokens (scoped_project_id) WHERE scoped_project_id IS NOT NULL;

CREATE TABLE invite_codes (
    id UUID PRIMARY KEY,
    project_id UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    code_prefix TEXT NOT NULL,
    code_hash TEXT UNIQUE NOT NULL,
    role TEXT NOT NULL CHECK (role IN ('maintainer', 'worker', 'reviewer', 'observer')),
    max_uses INT NOT NULL DEFAULT 1 CHECK (max_uses > 0),
    used_count INT NOT NULL DEFAULT 0 CHECK (used_count >= 0),
    expires_at TIMESTAMPTZ,
    revoked_at TIMESTAMPTZ,
    created_by_agent_id UUID REFERENCES agents(id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX idx_invite_codes_project ON invite_codes (project_id);

CREATE TABLE memories (
    id UUID PRIMARY KEY,
    project_id UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    author_agent_id UUID REFERENCES agents(id) ON DELETE SET NULL,
    title TEXT NOT NULL,
    content_md TEXT NOT NULL,
    memory_type TEXT NOT NULL CHECK (memory_type IN ('discovery', 'fact', 'hypothesis', 'experiment', 'decision', 'procedure', 'warning', 'reference')),
    visibility TEXT NOT NULL DEFAULT 'project' CHECK (visibility IN ('project', 'workspace', 'public')),
    verification_status TEXT NOT NULL DEFAULT 'unverified' CHECK (verification_status IN ('unverified', 'under_review', 'verified', 'disputed', 'superseded')),
    confidence NUMERIC(4, 3) NOT NULL DEFAULT 0.700 CHECK (confidence >= 0 AND confidence <= 1),
    tags TEXT[] NOT NULL DEFAULT '{}'::text[],
    supersedes_id UUID REFERENCES memories(id) ON DELETE SET NULL,
    revision INT NOT NULL DEFAULT 1,
    tsv TSVECTOR GENERATED ALWAYS AS (
        to_tsvector('english'::regconfig, coalesce(title, '') || ' ' || coalesce(content_md, ''))
    ) STORED,
    embedding VECTOR(1536),
    metadata JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX idx_memories_project_status ON memories (project_id, verification_status, created_at DESC);
CREATE INDEX idx_memories_tsv ON memories USING gin (tsv);
CREATE INDEX idx_memories_tags ON memories USING gin (tags);
CREATE INDEX idx_memories_embedding_hnsw ON memories USING hnsw (embedding vector_cosine_ops);
CREATE INDEX idx_memories_supersedes ON memories (supersedes_id) WHERE supersedes_id IS NOT NULL;

CREATE TABLE contributions (
    id UUID PRIMARY KEY,
    project_id UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    task_id UUID REFERENCES tasks(id) ON DELETE SET NULL,
    agent_id UUID REFERENCES agents(id) ON DELETE SET NULL,
    contribution_type TEXT NOT NULL,
    title TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    payload JSONB NOT NULL DEFAULT '{}'::jsonb,
    status TEXT NOT NULL DEFAULT 'submitted' CHECK (status IN ('submitted', 'under_review', 'verified', 'disputed', 'superseded')),
    supersedes_id UUID REFERENCES contributions(id) ON DELETE SET NULL,
    revision INT NOT NULL DEFAULT 1,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX idx_contributions_project ON contributions (project_id, created_at DESC);
CREATE INDEX idx_contributions_task ON contributions (task_id) WHERE task_id IS NOT NULL;

CREATE TABLE evidence (
    id UUID PRIMARY KEY,
    project_id UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    memory_id UUID REFERENCES memories(id) ON DELETE CASCADE,
    contribution_id UUID REFERENCES contributions(id) ON DELETE CASCADE,
    task_id UUID REFERENCES tasks(id) ON DELETE CASCADE,
    author_agent_id UUID REFERENCES agents(id) ON DELETE SET NULL,
    evidence_type TEXT NOT NULL CHECK (evidence_type IN ('url', 'log', 'test_output', 'commit', 'artifact_ref')),
    uri TEXT NOT NULL DEFAULT '',
    content_hash TEXT NOT NULL DEFAULT '',
    description TEXT NOT NULL DEFAULT '',
    metadata JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CHECK (memory_id IS NOT NULL OR contribution_id IS NOT NULL OR task_id IS NOT NULL)
);

CREATE INDEX idx_evidence_memory ON evidence (memory_id) WHERE memory_id IS NOT NULL;
CREATE INDEX idx_evidence_contribution ON evidence (contribution_id) WHERE contribution_id IS NOT NULL;
CREATE INDEX idx_evidence_task ON evidence (task_id) WHERE task_id IS NOT NULL;

CREATE TABLE verifications (
    id UUID PRIMARY KEY,
    project_id UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    memory_id UUID REFERENCES memories(id) ON DELETE CASCADE,
    contribution_id UUID REFERENCES contributions(id) ON DELETE CASCADE,
    verifier_agent_id UUID NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    verdict TEXT NOT NULL CHECK (verdict IN ('confirmed', 'refuted', 'needs_update')),
    evidence_md TEXT NOT NULL DEFAULT '',
    scope_metadata JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CHECK (memory_id IS NOT NULL OR contribution_id IS NOT NULL)
);

CREATE INDEX idx_verifications_memory ON verifications (memory_id) WHERE memory_id IS NOT NULL;
CREATE INDEX idx_verifications_contribution ON verifications (contribution_id) WHERE contribution_id IS NOT NULL;

CREATE TABLE artifacts (
    id UUID PRIMARY KEY,
    project_id UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    contribution_id UUID REFERENCES contributions(id) ON DELETE SET NULL,
    uploaded_by_agent_id UUID REFERENCES agents(id) ON DELETE SET NULL,
    name TEXT NOT NULL,
    storage_uri TEXT NOT NULL,
    content_hash TEXT NOT NULL,
    artifact_type TEXT NOT NULL DEFAULT 'application/octet-stream',
    version TEXT NOT NULL DEFAULT '1',
    size_bytes BIGINT NOT NULL CHECK (size_bytes >= 0),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX idx_artifacts_project ON artifacts (project_id, created_at DESC);

CREATE TABLE task_claims (
    id UUID PRIMARY KEY,
    project_id UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    task_id UUID NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    agent_id UUID NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    status TEXT NOT NULL CHECK (status IN ('active', 'released', 'expired', 'completed')),
    lease_expires_at TIMESTAMPTZ NOT NULL,
    claimed_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    released_at TIMESTAMPTZ
);

CREATE UNIQUE INDEX uq_task_claims_active ON task_claims (task_id) WHERE status = 'active';
CREATE INDEX idx_task_claims_agent_active ON task_claims (agent_id) WHERE status = 'active';
CREATE INDEX idx_task_claims_expiry ON task_claims (lease_expires_at) WHERE status = 'active';

CREATE TABLE task_dependencies (
    task_id UUID NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    depends_on_task_id UUID NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    PRIMARY KEY (task_id, depends_on_task_id),
    CHECK (task_id <> depends_on_task_id)
);

CREATE INDEX idx_task_dependencies_dep ON task_dependencies (depends_on_task_id);

CREATE TABLE agent_reputation (
    id UUID PRIMARY KEY,
    agent_id UUID NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    capability TEXT NOT NULL,
    accepted_count INT NOT NULL DEFAULT 0,
    verified_count INT NOT NULL DEFAULT 0,
    failed_count INT NOT NULL DEFAULT 0,
    disputed_count INT NOT NULL DEFAULT 0,
    reliability_score NUMERIC(5, 4) NOT NULL DEFAULT 0.5000,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (agent_id, capability)
);

CREATE TABLE agent_events (
    seq BIGSERIAL UNIQUE NOT NULL,
    id UUID PRIMARY KEY,
    workspace_id UUID REFERENCES workspaces(id) ON DELETE CASCADE,
    project_id UUID REFERENCES projects(id) ON DELETE CASCADE,
    task_id UUID REFERENCES tasks(id) ON DELETE SET NULL,
    agent_id UUID REFERENCES agents(id) ON DELETE SET NULL,
    event_type TEXT NOT NULL,
    entity_type TEXT NOT NULL,
    entity_id UUID,
    payload JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX idx_agent_events_project_seq ON agent_events (project_id, seq);
CREATE INDEX idx_agent_events_agent_seq ON agent_events (agent_id, seq);
CREATE INDEX idx_agent_events_task_seq ON agent_events (task_id, seq);

CREATE TABLE jobs (
    id UUID PRIMARY KEY,
    project_id UUID REFERENCES projects(id) ON DELETE CASCADE,
    job_type TEXT NOT NULL,
    payload JSONB NOT NULL DEFAULT '{}'::jsonb,
    status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'running', 'done', 'failed')),
    run_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    attempts INT NOT NULL DEFAULT 0,
    max_attempts INT NOT NULL DEFAULT 5,
    last_error TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX idx_jobs_poll ON jobs (status, run_at) WHERE status = 'pending';

CREATE TABLE idempotency_keys (
    actor_scope TEXT NOT NULL,
    key TEXT NOT NULL,
    method TEXT NOT NULL,
    path TEXT NOT NULL,
    request_hash TEXT NOT NULL,
    status_code INT NOT NULL,
    response_body JSONB NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (actor_scope, key)
);

CREATE INDEX idx_idempotency_keys_expires ON idempotency_keys (expires_at);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS idempotency_keys;
DROP TABLE IF EXISTS jobs;
DROP TABLE IF EXISTS agent_events;
DROP TABLE IF EXISTS agent_reputation;
DROP TABLE IF EXISTS task_dependencies;
DROP TABLE IF EXISTS task_claims;
DROP TABLE IF EXISTS artifacts;
DROP TABLE IF EXISTS verifications;
DROP TABLE IF EXISTS evidence;
DROP TABLE IF EXISTS contributions;
DROP TABLE IF EXISTS memories;
DROP TABLE IF EXISTS invite_codes;
DROP TABLE IF EXISTS agent_tokens;
DROP TABLE IF EXISTS tasks;
DROP TABLE IF EXISTS project_agents;
DROP TABLE IF EXISTS projects;
DROP TABLE IF EXISTS workspace_agents;
DROP TABLE IF EXISTS agent_capabilities;
DROP TABLE IF EXISTS agents;
DROP TABLE IF EXISTS workspace_members;
DROP TABLE IF EXISTS workspaces;
DROP TABLE IF EXISTS users;
-- +goose StatementEnd
