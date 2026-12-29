#!/usr/bin/env bash
set -euo pipefail

# Verified restore script for Agent Commons backups created by scripts/backup.sh.
# Usage:
#   COMPOSE_FILE=docker-compose.prod.yml ./scripts/restore.sh <backup_dir> [--yes]

if [[ $# -lt 1 ]]; then
  echo "Usage: $0 <backup_dir> [--yes]" >&2
  exit 1
fi

BACKUP_DIR="$1"
AUTO_YES="${2:-}"
COMPOSE_FILE="${COMPOSE_FILE:-docker-compose.prod.yml}"
POSTGRES_USER="${POSTGRES_USER:-commons}"
POSTGRES_DB="${POSTGRES_DB:-agent_commons}"

if [[ ! -d "${BACKUP_DIR}" ]]; then
  echo "[restore] backup directory not found: ${BACKUP_DIR}" >&2
  exit 1
fi

echo "[restore] verifying SHA256SUMS in ${BACKUP_DIR}..."
(cd "${BACKUP_DIR}" && sha256sum -c SHA256SUMS)

if [[ "${AUTO_YES}" != "--yes" ]]; then
  read -r -p "This will overwrite database '${POSTGRES_DB}' and artifacts. Continue? [y/N] " confirm
  if [[ "${confirm}" != "y" && "${confirm}" != "Y" ]]; then
    echo "[restore] aborted."
    exit 0
  fi
fi

echo "[restore] restoring PostgreSQL database (${POSTGRES_DB})..."
docker compose -f "${COMPOSE_FILE}" exec -T postgres \
  pg_restore -U "${POSTGRES_USER}" -d "${POSTGRES_DB}" --clean --if-exists --no-owner --no-acl \
  < "${BACKUP_DIR}/database.dump"

echo "[restore] restoring artifacts archive..."
docker compose -f "${COMPOSE_FILE}" exec -T api \
  sh -c "rm -rf /var/lib/agent-commons/artifacts/* && tar -C /var/lib/agent-commons -xzf -" \
  < "${BACKUP_DIR}/artifacts.tar.gz"

echo "[restore] verifying database connectivity..."
docker compose -f "${COMPOSE_FILE}" exec -T postgres \
  pg_isready -U "${POSTGRES_USER}" -d "${POSTGRES_DB}"

echo "[restore] completed successfully from ${BACKUP_DIR}"
