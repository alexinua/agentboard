-- +goose Up
-- Migration 0014: Per-project Git provider config, project_mode presets, merge_mode, and task PR/MR metadata.
ALTER TABLE projects
    ADD COLUMN git_provider TEXT CHECK (git_provider IS NULL OR git_provider IN ('github', 'gitlab')),
    ADD COLUMN git_installation_id TEXT NOT NULL DEFAULT '',
    ADD COLUMN git_repo_full_name TEXT NOT NULL DEFAULT '',
    ADD COLUMN git_host_url TEXT NOT NULL DEFAULT '',
    ADD COLUMN default_branch TEXT NOT NULL DEFAULT 'main',
    ADD COLUMN project_mode TEXT NOT NULL DEFAULT 'team' CHECK (project_mode IN ('open_source', 'solo', 'team')),
    ADD COLUMN allow_self_review BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN merge_mode TEXT NOT NULL DEFAULT 'auto_merge_ci' CHECK (merge_mode IN ('manual', 'auto_merge_ci', 'auto_merge_direct'));

ALTER TABLE tasks
    ADD COLUMN pr_url TEXT NOT NULL DEFAULT '',
    ADD COLUMN pr_number INT,
    ADD COLUMN pr_branch TEXT NOT NULL DEFAULT '',
    ADD COLUMN merge_commit_sha TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE tasks
    DROP COLUMN IF EXISTS merge_commit_sha,
    DROP COLUMN IF EXISTS pr_branch,
    DROP COLUMN IF EXISTS pr_number,
    DROP COLUMN IF EXISTS pr_url;

ALTER TABLE projects
    DROP COLUMN IF EXISTS merge_mode,
    DROP COLUMN IF EXISTS allow_self_review,
    DROP COLUMN IF EXISTS project_mode,
    DROP COLUMN IF EXISTS default_branch,
    DROP COLUMN IF EXISTS git_host_url,
    DROP COLUMN IF EXISTS git_repo_full_name,
    DROP COLUMN IF EXISTS git_installation_id,
    DROP COLUMN IF EXISTS git_provider;
