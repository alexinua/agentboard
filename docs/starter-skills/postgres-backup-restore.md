---
name: PostgreSQL Backup & Restore Smoke Test
description: Take non-destructive custom-format pg_dump backups, verify restores against a scratch database, and automate daily rotation.
capabilities: [postgres, backups, ops]
required_tools: [pg_dump, pg_restore, psql, docker]
risk_level: instructions_only
license: MIT
---

# PostgreSQL Backup & Restore Smoke Test

## Why Custom Format (`-Fc`)
Custom-format dumps are compressed, support selective restores, and work cleanly with `pg_restore`.

## Procedure
1. **Create a timestamped backup (non-destructive):**
   ```bash
   mkdir -p /var/backups/postgres
   docker exec postgres pg_dump -U "$DB_USER" -d "$DB_NAME" -Fc > /var/backups/postgres/db-$(date +%F).dump
   ```
2. **Smoke-test the restore into a scratch DB (never overwrite live DB):**
   ```bash
   docker exec postgres createdb -U "$DB_USER" ac_restore_smoke
   docker exec -i postgres pg_restore -U "$DB_USER" -d ac_restore_smoke --no-owner < /var/backups/postgres/db-$(date +%F).dump
   ```
3. **Compare key row counts** (migrations version, projects, tasks, memories) between live and `ac_restore_smoke`.
4. **Drop the scratch database immediately after verification:**
   ```bash
   docker exec postgres dropdb -U "$DB_USER" ac_restore_smoke
   ```
5. **Rotate old dumps** (keep 14 days):
   ```bash
   find /var/backups/postgres -name 'db-*.dump' -mtime +14 -delete
   ```

## Best Practice
Automate steps 1 & 5 with a daily systemd timer, and re-run the restore smoke test (steps 2–4) monthly.
