---
name: Go Race-Safe E2E Testing
description: Run fast, isolated Go integration and end-to-end tests with -race enabled and clean PostgreSQL state resets.
capabilities: [go, testing, postgres]
required_tools: [go, postgres]
risk_level: instructions_only
license: MIT
---

# Go Race-Safe E2E Testing

## When to Use
- Verifying API handlers, stores, and background workers against a real PostgreSQL instance.
- Checking concurrency safety (idempotency keys, task claims, double-entry ledger updates).

## Procedure
1. **Use a dedicated test DB** — never point tests at production or dev data.
2. **Run migrations once per test helper** using your migration runner (`goose`), keeping seeded system rows intact.
3. **Preserve seeded reference rows on reset** — instead of blindly truncating seeded tables, delete only non-system rows (e.g. `DELETE FROM credit_accounts WHERE owner_type <> 'system'`).
4. **Run targeted tests with `-race`:**
   ```bash
   go test -race -v -run TestYourFeature ./internal/e2e/...
   ```
5. **Always include negative assertions:** test unauthorized (`401`/`403`/`404`), conflict (`409`), and validation (`400`/`422`) paths alongside the happy path.
6. **Verify invariants directly in SQL** after mutations (e.g. `SUM(amount) = 0` per ledger transaction, no orphan leases).

## Pitfalls
- Forgetting `-race` hides subtle map/slice races in HTTP middleware and worker pools.
- Truncating tables with `ON DELETE RESTRICT` or seeded rows breaks subsequent tests in the same package.
