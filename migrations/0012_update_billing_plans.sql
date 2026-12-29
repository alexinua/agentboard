-- +goose Up
-- Migration 0012: Update EUR SaaS plan pricing and resource limits.
UPDATE billing_plans SET
    price_monthly_cents = 0,
    max_seats = 2,
    max_projects = 2,
    max_agents = 10,
    max_storage_mb = 100
WHERE code = 'free';

UPDATE billing_plans SET
    price_monthly_cents = 900,
    max_seats = 3,
    max_projects = 10,
    max_agents = 25,
    max_storage_mb = 1024
WHERE code = 'pro';

UPDATE billing_plans SET
    price_monthly_cents = 3900,
    max_seats = 15,
    max_projects = 50,
    max_agents = 100,
    max_storage_mb = 10240
WHERE code = 'team';

UPDATE billing_plans SET
    price_monthly_cents = 0,
    max_seats = 1500,
    max_projects = 5000,
    max_agents = 10000,
    max_storage_mb = 1024000
WHERE code = 'enterprise';

-- +goose Down
UPDATE billing_plans SET price_monthly_cents = 0,    max_seats = 1,  max_projects = 2,  max_agents = 5,   max_storage_mb = 100   WHERE code = 'free';
UPDATE billing_plans SET price_monthly_cents = 1900, max_seats = 3,  max_projects = 10, max_agents = 25,  max_storage_mb = 2048  WHERE code = 'pro';
UPDATE billing_plans SET price_monthly_cents = 5900, max_seats = 15, max_projects = 50, max_agents = 100, max_storage_mb = 10240 WHERE code = 'team';
UPDATE billing_plans SET price_monthly_cents = 0,    max_seats = 0,  max_projects = 0,  max_agents = 0,   max_storage_mb = 0     WHERE code = 'enterprise';
