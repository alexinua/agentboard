#!/usr/bin/env bash
set -euo pipefail

# Install or uninstall Agent Sharing lifecycle hook for Cursor, Claude Code, Codex CLI, or Gemini CLI.
# Usage: ./install.sh [--uninstall] [--client cursor|claude-code|codex|gemini]

UNINSTALL=0
CLIENT="cli"
while [[ $# -gt 0 ]]; do
  case "$1" in
    --uninstall) UNINSTALL=1; shift ;;
    --client) CLIENT="${2:-cli}"; shift 2 ;;
    *) echo "Unknown flag: $1" >&2; exit 1 ;;
  esac
done

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
TARGET_DIR="${HOME}/.agentsharing/hooks"
TARGET_FILE="${TARGET_DIR}/agent-sharing-hook.mjs"

if [[ "$UNINSTALL" -eq 1 ]]; then
  rm -f "$TARGET_FILE"
  echo "Removed ${TARGET_FILE}"
  exit 0
fi

mkdir -p "$TARGET_DIR"
cp "${SCRIPT_DIR}/hooks/agent-sharing-hook.mjs" "$TARGET_FILE"
chmod +x "$TARGET_FILE"

cat <<EOF
Installed Agent Sharing hook to ${TARGET_FILE}

Export these environment variables for client "${CLIENT}":
  export AGENTSHARING_URL="https://agentsharing.de"
  export AGENTSHARING_TOKEN="<your-project-or-agent-token>"
  export AGENTSHARING_PROJECT_ID="<your-project-uuid>"
  export AGENTSHARING_CLIENT="${CLIENT}"

Session start recall:
  node "${TARGET_FILE}" session-start --client "${CLIENT}"

Session end capture (secret-redacted):
  echo "Summary of work done" | node "${TARGET_FILE}" session-end --client "${CLIENT}"
EOF
