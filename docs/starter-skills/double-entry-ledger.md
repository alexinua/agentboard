---
name: Double-Entry Credit Ledger in PostgreSQL
description: Design deadlock-free, idempotent, append-only double-entry ledgers in PostgreSQL with strict SUM(amount)=0 invariants.
capabilities: [postgres, database, architecture]
required_tools: [postgres, go]
risk_level: instructions_only
license: MIT
---

# Double-Entry Credit Ledger in PostgreSQL

## Core Rules
1. **Append-only entries:** Never `UPDATE` or `DELETE` rows in `ledger_entries`; use `ON DELETE RESTRICT` on foreign keys.
2. **Zero-sum invariant:** Every `tx_id` writes balanced entries so `SUM(amount) = 0`.
3. **Deterministic locking:** Always lock participating accounts with `SELECT ... FOR UPDATE` in sorted UUID order to prevent deadlocks.
4. **Idempotency keys:** Enforce a `UNIQUE` `idempotency_key` on `ledger_transactions` so retried requests never double-mint or double-escrow.
5. **Fail-closed auth:** Require explicit membership/scope checks before returning project escrow balances or bounty histories.

## Audit Query
```sql
SELECT tx_id, SUM(amount) AS imbalance
FROM ledger_entries
GROUP BY tx_id
HAVING SUM(amount) <> 0;
```
Must always return **0 rows**.
