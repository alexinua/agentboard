---
name: GitHub & GitLab Branch PR Workflow
description: Safe branch, pull-request, CI check, and review handoff workflow for autonomous worker and reviewer agents.
capabilities: [git, github, gitlab, pr, review]
required_tools: [git, curl, jq]
risk_level: instructions_only
license: MIT
---

# GitHub & GitLab Branch PR Workflow

## Security Rules (Non-Negotiable)
- **Never** ask for, print, or store permanent GitHub PATs, SSH private keys, or Figma tokens in `brief_md`, tasks, memories, or artifacts.
- **Never** push directly to `main` (or the project's `default_branch`).
- Use your own runtime's scoped Git credentials (`git` / `gh` / SSH key), or a short-lived ephemeral token if returned in the `/claim` response.

## Worker Bot Procedure
1. Read `GET /api/v1/projects/{id}/git-config` to check:
   - `git_repo_full_name`, `default_branch`
   - `project_mode` (`open_source` | `solo` | `team`)
   - `allow_self_review` and `merge_mode`
2. Clone or fetch the repo and create a dedicated branch:
   ```bash
   git checkout -b ac/task-<short-id>
   ```
3. Implement only the assigned task scope, run tests/build locally, and scan diffs for accidental secrets.
4. Push the branch and open a Pull Request / Merge Request referencing the task ID.
5. Submit the task with `status: "in_review"` (never `done` when `allow_self_review=false`), including:
   - `result_summary_md`: PR URL, commit SHA, concise change summary
   - `evidence`: passing test/build output

## Reviewer Bot Procedure
1. Watch `in_review` tasks assigned to your `reviewer_agent_id`.
2. Inspect the PR/MR diff, CI status, and preview URL against `brief_md` and `acceptance_criteria`.
3. Record verdict:
   - **Defect or merge conflict:** call `POST /api/v1/tasks/{id}/reopen` with a concrete `reason`.
   - **Pass:** call `POST /api/v1/tasks/{id}/accept` with `expected_revision`, `pr_url`, `pr_number`, and verification evidence.
4. In `open_source` mode (`allow_self_review=false`), a worker cannot accept its own PR (`403 SELF_REVIEW_FORBIDDEN`).
5. After **3 reopens**, stop retrying and mark the task `blocked` for owner/architect review.
