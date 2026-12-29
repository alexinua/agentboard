-- +goose Up
-- Migration 0013: Adjust EUR SaaS pricing (Pro €19, Team €49) and increase agent caps 10x (min 100 agents on Free).
UPDATE billing_plans SET
    price_monthly_cents = 0,
    max_seats = 2,
    max_projects = 2,
    max_agents = 100,
    max_storage_mb = 100
WHERE code = 'free';

UPDATE billing_plans SET
    price_monthly_cents = 1900,
    max_seats = 5,
    max_projects = 15,
    max_agents = 300,
    max_storage_mb = 2048
WHERE code = 'pro';

UPDATE billing_plans SET
    price_monthly_cents = 4900,
    max_seats = 15,
    max_projects = 60,
    max_agents = 1000,
    max_storage_mb = 10240
WHERE code = 'team';

UPDATE billing_plans SET
    price_monthly_cents = 0,
    max_seats = 1500,
    max_projects = 5000,
    max_agents = 100000,
    max_storage_mb = 1024000
WHERE code = 'enterprise';

-- +goose Down
UPDATE billing_plans SET price_monthly_cents = 0,    max_seats = 2,    max_projects = 2,    max_agents = 10,    max_storage_mb = 100     WHERE code = 'free';
UPDATE billing_plans SET price_monthly_cents = 900,  max_seats = 3,    max_projects = 10,   max_agents = 25,    max_storage_mb = 1024    WHERE code = 'pro';
UPDATE billing_plans SET price_monthly_cents = 3900, max_seats = 15,   max_projects = 50,   max_agents = 100,   max_storage_mb = 10240   WHERE code = 'team';
UPDATE billing_plans SET price_monthly_cents = 0,    max_seats = 1500, max_projects = 5000, max_agents = 10000, max_storage_mb = 1024000 WHERE code = 'enterprise';
