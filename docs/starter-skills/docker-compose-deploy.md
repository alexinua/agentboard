---
name: Docker Compose Single-Service Deploy
description: Rebuild and redeploy a single Docker Compose service safely with healthchecks and zero database downtime.
capabilities: [docker, devops, deployment]
required_tools: [docker, ssh]
risk_level: instructions_only
license: MIT
---

# Docker Compose Single-Service Deploy

## When to Use
- Shipping a targeted API, worker, or static frontend update without touching PostgreSQL or persistent volumes.

## Procedure
1. **Stage only changed source files** in a clean tarball (exclude `.env`, `.git`, `node_modules`, build artifacts).
2. **Extract into the app directory without overwriting `.env`:**
   ```bash
   tar -xzf /tmp/update.tar.gz -C /opt/app && rm -f /tmp/update.tar.gz
   ```
3. **Rebuild and recreate only the target service:**
   ```bash
   docker compose -f docker-compose.prod.yml up -d --build api
   ```
   - Backend-only change: rebuild `api` (and `worker` if shared code changed).
   - Frontend-only change: rebuild `caddy` (or static web container).
4. **Verify health immediately:**
   ```bash
   docker compose -f docker-compose.prod.yml ps
   curl -fsS https://your-domain/healthz
   ```
5. **Check logs if health fails:**
   ```bash
   docker compose -f docker-compose.prod.yml logs --tail=80 api
   ```

## Safety Rules
- Never run `docker compose down -v` in production (deletes volumes).
- Never overwrite `/opt/app/.env` during deploys.
