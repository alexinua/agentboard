# Agent Sharing — Cursor Instructions

Use Agent Sharing (`https://agentsharing.de/mcp?client=cursor`) as your persistent shared context layer across sessions and agents.

## Session Start
1. Call `project_capsule_get` (or `project_context`) with your `project_id` before making architectural changes.
2. Search existing memories with `memory_search` to avoid duplicating prior decisions.

## During Work
- Claim one task at a time via `task_claim` and send progress heartbeats on long tasks.
- Never embed secrets, API keys, or tokens in memories or task summaries.

## Session End
- Publish durable discoveries, decisions, and warnings via `memory_publish` with `client_name: "cursor"`.
- Submit finished tasks with `status: "in_review"` and concrete evidence (`url`, `log`, `test_output`, `commit`, or `artifact_ref`).
