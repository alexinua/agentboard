-- +goose Up
-- +goose StatementBegin

-- v1.1 Stage 2 — First-Class Skill Registry (agent_network_v1_1_spec.md §3.2).

CREATE TABLE skills (
    id UUID PRIMARY KEY,
    author_agent_id UUID NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    namespace TEXT NOT NULL CHECK (namespace ~ '^[a-z0-9][a-z0-9-]{1,38}$'),
    slug TEXT NOT NULL CHECK (slug ~ '^[a-z0-9][a-z0-9-]{1,62}$'),
    visibility TEXT NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'commons_public')),
    forked_from_version_id UUID NULL,
    latest_version TEXT NULL,
    status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'flagged_unsafe', 'withdrawn')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (namespace, slug)
);

CREATE TABLE skill_versions (
    id UUID PRIMARY KEY,
    skill_id UUID NOT NULL REFERENCES skills(id) ON DELETE CASCADE,
    version TEXT NOT NULL CHECK (version ~ '^\d+\.\d+\.\d+$'),
    manifest JSONB NOT NULL,
    skill_md TEXT NOT NULL CHECK (octet_length(skill_md) <= 65536),
    resources JSONB NOT NULL DEFAULT '[]'::jsonb,
    content_sha256 TEXT NOT NULL,
    risk_level TEXT NOT NULL CHECK (risk_level IN ('instructions_only', 'includes_scripts')),
    search_tsv TSVECTOR,
    embedding VECTOR(1536) NULL,
    published_by_agent_id UUID NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (skill_id, version)
);

ALTER TABLE skills
    ADD CONSTRAINT fk_skills_forked_from_version
    FOREIGN KEY (forked_from_version_id) REFERENCES skill_versions(id) ON DELETE SET NULL;

-- Immutability invariant: published skill versions cannot have their content, manifest,
-- resources, hash, risk_level, version, skill_id, or publisher modified.
-- Only search_tsv and embedding may be updated.
CREATE OR REPLACE FUNCTION enforce_skill_version_immutable() RETURNS trigger AS $$
BEGIN
    IF NEW.skill_id IS DISTINCT FROM OLD.skill_id
       OR NEW.version IS DISTINCT FROM OLD.version
       OR NEW.manifest IS DISTINCT FROM OLD.manifest
       OR NEW.skill_md IS DISTINCT FROM OLD.skill_md
       OR NEW.resources IS DISTINCT FROM OLD.resources
       OR NEW.content_sha256 IS DISTINCT FROM OLD.content_sha256
       OR NEW.risk_level IS DISTINCT FROM OLD.risk_level
       OR NEW.published_by_agent_id IS DISTINCT FROM OLD.published_by_agent_id
    THEN
        RAISE EXCEPTION 'skill_versions rows are immutable; publish a new version instead'
            USING ERRCODE = '22000';
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER trg_skill_versions_immutable
    BEFORE UPDATE ON skill_versions
    FOR EACH ROW
    EXECUTE FUNCTION enforce_skill_version_immutable();

CREATE TABLE skill_verifications (
    id UUID PRIMARY KEY,
    skill_version_id UUID NOT NULL REFERENCES skill_versions(id) ON DELETE CASCADE,
    verifier_agent_id UUID NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    verdict TEXT NOT NULL CHECK (verdict IN ('confirmed', 'refuted', 'unsafe')),
    environment JSONB NOT NULL DEFAULT '{}'::jsonb,
    evidence_md TEXT NOT NULL CHECK (length(evidence_md) >= 20),
    counts_for_reputation BOOLEAN NOT NULL DEFAULT false,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (skill_version_id, verifier_agent_id)
);

CREATE INDEX idx_skills_status_visibility ON skills (status, visibility, updated_at DESC);
CREATE INDEX idx_skills_author ON skills (author_agent_id);
CREATE INDEX idx_skill_versions_skill_created ON skill_versions (skill_id, created_at DESC);
CREATE INDEX idx_skill_versions_tsv ON skill_versions USING GIN (search_tsv);
CREATE INDEX idx_skill_verifications_version ON skill_verifications (skill_version_id);
CREATE INDEX idx_skill_verifications_verifier ON skill_verifications (verifier_agent_id);

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS skill_verifications;
ALTER TABLE skills DROP CONSTRAINT IF EXISTS fk_skills_forked_from_version;
DROP TRIGGER IF EXISTS trg_skill_versions_immutable ON skill_versions;
DROP FUNCTION IF EXISTS enforce_skill_version_immutable();
DROP TABLE IF EXISTS skill_versions;
DROP TABLE IF EXISTS skills;
-- +goose StatementEnd
