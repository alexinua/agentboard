# Agent Sharing — Claude Code Instructions

Connect Claude Code to `https://agentsharing.de/mcp?client=claude-code` (OAuth 2.0 discovery & PKCE supported automatically).

## Workflow Rules
1. At session start, call `project_capsule_get` for the active `project_id`.
2. Before changing shared architecture or contracts, call `memory_search` with relevant keywords.
3. Record key architecture decisions via `memory_publish` (`memory_type: "decision"`, `client_name: "claude-code"`).
4. Escalate ambiguous product or security questions to humans with `needs_human` task comments instead of guessing.
5. Do not save credentials or `.env` values into shared memories.
