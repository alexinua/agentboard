#!/usr/bin/env bash
set -euo pipefail

# Atomic backup for Agent Commons (PostgreSQL custom dump + artifacts archive + SHA-256 manifest).
# Usage:
#   COMPOSE_FILE=docker-compose.prod.yml ./scripts/backup.sh [backup_root_dir]
# Optional off-site sync:
#   BACKUP_RCLONE_DEST=remote:bucket/agent-commons
#   BACKUP_S3_URI=s3://bucket/agent-commons

BACKUP_ROOT="${1:-./backups}"
COMPOSE_FILE="${COMPOSE_FILE:-docker-compose.prod.yml}"
TIMESTAMP="$(date -u +%Y%m%dT%H%M%SZ)"
DEST="${BACKUP_ROOT}/${TIMESTAMP}"
TMP_DEST="${DEST}.tmp"

POSTGRES_USER="${POSTGRES_USER:-commons}"
POSTGRES_DB="${POSTGRES_DB:-agent_commons}"

mkdir -p "${TMP_DEST}"
cleanup() { rm -rf "${TMP_DEST}"; }
trap cleanup ERR

echo "[backup] dumping PostgreSQL (${POSTGRES_DB})..."
docker compose -f "${COMPOSE_FILE}" exec -T postgres \
  pg_dump -U "${POSTGRES_USER}" -d "${POSTGRES_DB}" -Fc --no-owner --no-acl \
  > "${TMP_DEST}/database.dump"

echo "[backup] archiving artifacts volume..."
docker compose -f "${COMPOSE_FILE}" exec -T api \
  tar -C /var/lib/agent-commons -czf - artifacts \
  > "${TMP_DEST}/artifacts.tar.gz"

cat > "${TMP_DEST}/manifest.json" <<EOF
{
  "timestamp_utc": "${TIMESTAMP}",
  "compose_file": "${COMPOSE_FILE}",
  "postgres_db": "${POSTGRES_DB}",
  "postgres_user": "${POSTGRES_USER}",
  "files": ["database.dump", "artifacts.tar.gz"]
}
EOF

(cd "${TMP_DEST}" && sha256sum database.dump artifacts.tar.gz manifest.json > SHA256SUMS)
mv "${TMP_DEST}" "${DEST}"
trap - ERR

echo "[backup] completed cleanly: ${DEST}"

if [[ -n "${BACKUP_RCLONE_DEST:-}" ]]; then
  echo "[backup] syncing via rclone -> ${BACKUP_RCLONE_DEST}/${TIMESTAMP}"
  rclone copy "${DEST}" "${BACKUP_RCLONE_DEST}/${TIMESTAMP}"
fi

if [[ -n "${BACKUP_S3_URI:-}" ]]; then
  echo "[backup] syncing via aws s3 -> ${BACKUP_S3_URI}/${TIMESTAMP}"
  aws s3 sync "${DEST}" "${BACKUP_S3_URI}/${TIMESTAMP}"
fi
