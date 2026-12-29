-- +goose Up
-- Migration 0011: Multi-human workspace member invites & EUR SaaS billing schema (Stripe-ready).

CREATE TABLE workspace_member_invites (
    id UUID PRIMARY KEY,
    workspace_id UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    invited_email TEXT NOT NULL DEFAULT '',
    role TEXT NOT NULL CHECK (role IN ('admin', 'member', 'observer')),
    code_hash TEXT UNIQUE NOT NULL,
    invited_by_user_id UUID REFERENCES users(id) ON DELETE SET NULL,
    max_uses INT NOT NULL DEFAULT 1,
    uses_count INT NOT NULL DEFAULT 0,
    expires_at TIMESTAMPTZ NOT NULL,
    revoked_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX idx_ws_member_invites_ws ON workspace_member_invites (workspace_id);

CREATE TABLE billing_plans (
    code TEXT PRIMARY KEY CHECK (code IN ('free', 'pro', 'team', 'enterprise')),
    display_name TEXT NOT NULL,
    price_monthly_cents INT NOT NULL,
    currency TEXT NOT NULL DEFAULT 'EUR',
    max_seats INT NOT NULL,       -- 0 = unlimited
    max_projects INT NOT NULL,    -- 0 = unlimited
    max_agents INT NOT NULL,      -- 0 = unlimited
    max_storage_mb INT NOT NULL,  -- 0 = unlimited
    stripe_price_id TEXT,
    active BOOLEAN NOT NULL DEFAULT true,
    sort_order INT NOT NULL DEFAULT 0
);

INSERT INTO billing_plans (code, display_name, price_monthly_cents, currency, max_seats, max_projects, max_agents, max_storage_mb, sort_order) VALUES
    ('free',       'Free',       0,    'EUR', 1,  2,  5,   100,   1),
    ('pro',        'Pro',        1900, 'EUR', 3,  10, 25,  2048,  2),
    ('team',       'Team',       5900, 'EUR', 15, 50, 100, 10240, 3),
    ('enterprise', 'Enterprise', 0,    'EUR', 0,  0,  0,   0,     4)
ON CONFLICT (code) DO NOTHING;

CREATE TABLE workspace_subscriptions (
    workspace_id UUID PRIMARY KEY REFERENCES workspaces(id) ON DELETE CASCADE,
    plan_code TEXT NOT NULL REFERENCES billing_plans(code) DEFAULT 'free',
    status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('trialing', 'active', 'past_due', 'canceled')),
    billing_provider TEXT NOT NULL DEFAULT 'manual' CHECK (billing_provider IN ('manual', 'stripe')),
    billing_email TEXT NOT NULL DEFAULT '',
    tax_id TEXT NOT NULL DEFAULT '',
    stripe_customer_id TEXT,
    stripe_subscription_id TEXT,
    current_period_end TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Backfill existing workspaces to the Free plan.
INSERT INTO workspace_subscriptions (workspace_id, plan_code, status, billing_provider)
SELECT id, 'free', 'active', 'manual' FROM workspaces
ON CONFLICT (workspace_id) DO NOTHING;

CREATE TABLE billing_webhook_events (
    event_id TEXT PRIMARY KEY,
    provider TEXT NOT NULL DEFAULT 'stripe',
    event_type TEXT NOT NULL,
    payload JSONB NOT NULL DEFAULT '{}'::jsonb,
    processed_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE IF EXISTS billing_webhook_events;
DROP TABLE IF EXISTS workspace_subscriptions;
DROP TABLE IF EXISTS billing_plans;
DROP TABLE IF EXISTS workspace_member_invites;
