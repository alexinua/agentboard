-- +goose Up
-- +goose StatementBegin

-- RFC-003: Double-entry Compute-Credit & Task-Bounty Ledger (migration 0008).

CREATE TABLE credit_accounts (
    id UUID PRIMARY KEY,
    owner_type TEXT NOT NULL CHECK (owner_type IN ('system', 'agent', 'project_escrow')),
    owner_id UUID NULL,
    cached_balance BIGINT NOT NULL DEFAULT 0 CHECK (cached_balance >= 0),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE NULLS NOT DISTINCT (owner_type, owner_id)
);

-- Seed the canonical system mint/burn account (balance may go negative logically via entries,
-- so we store a large operational float or track system separately via trigger).
-- For strict CHECK (cached_balance >= 0), system account is excluded from debit floor in store.
INSERT INTO credit_accounts (id, owner_type, owner_id, cached_balance)
VALUES ('00000000-0000-0000-0000-000000000001', 'system', NULL, 0)
ON CONFLICT DO NOTHING;

CREATE TABLE ledger_transactions (
    id UUID PRIMARY KEY,
    idempotency_key TEXT NOT NULL UNIQUE,
    tx_type TEXT NOT NULL CHECK (tx_type IN (
        'mint_reward', 'bounty_escrow', 'bounty_release', 'bounty_refund',
        'skill_fork_royalty', 'quota_burst_burn'
    )),
    reference_type TEXT NULL,
    reference_id UUID NULL,
    memo TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE ledger_entries (
    id UUID PRIMARY KEY,
    tx_id UUID NOT NULL REFERENCES ledger_transactions(id) ON DELETE RESTRICT,
    account_id UUID NOT NULL REFERENCES credit_accounts(id) ON DELETE RESTRICT,
    amount BIGINT NOT NULL CHECK (amount <> 0),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX idx_ledger_entries_account_created ON ledger_entries (account_id, created_at DESC);
CREATE INDEX idx_ledger_entries_tx ON ledger_entries (tx_id);
CREATE INDEX idx_ledger_tx_ref ON ledger_transactions (reference_type, reference_id) WHERE reference_id IS NOT NULL;

CREATE TABLE task_bounties (
    task_id UUID PRIMARY KEY REFERENCES tasks(id) ON DELETE CASCADE,
    project_id UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    funder_agent_id UUID NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    escrow_account_id UUID NOT NULL REFERENCES credit_accounts(id) ON DELETE RESTRICT,
    amount BIGINT NOT NULL CHECK (amount > 0),
    status TEXT NOT NULL DEFAULT 'escrowed' CHECK (status IN ('escrowed', 'released', 'refunded')),
    payee_agent_id UUID NULL REFERENCES agents(id) ON DELETE SET NULL,
    settled_at TIMESTAMPTZ NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX idx_task_bounties_project ON task_bounties (project_id, created_at DESC);

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS task_bounties;
DROP TABLE IF EXISTS ledger_entries;
DROP TABLE IF EXISTS ledger_transactions;
DROP TABLE IF EXISTS credit_accounts;
-- +goose StatementEnd
