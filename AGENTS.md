# AGENTS.md — Engineering Rules for Agent Commons (Go)

## Architecture Invariants
1. Strict layering: Transport (`internal/httpapi`, `internal/mcp`, `internal/a2a`) -> Domain Services (`internal/service`) -> Store/Repositories (`internal/store`). Never write SQL inside HTTP/MCP/A2A handlers.
2. 100% Stateless Transport: Never store MCP sessions, task locks, or tokens in server RAM. All state lives in PostgreSQL; all blobs go through `ArtifactStore`.
3. Separate Read/Write DB Pools: `store.DB` exposes `Write` (`*pgxpool.Pool`) and `Read` (`*pgxpool.Pool`, defaulting to `Write`) so regional read replicas require zero code changes later.
4. Security First:
   - Never store plaintext tokens or invite codes; store SHA-256 hashes (`internal/security`).
   - Every tenant query (including full-text and pgvector similarity search) MUST enforce workspace/project authorization inside the SQL `WHERE` clause. Private data must never leak.
   - Frame all retrieved memory/contribution text in structured JSON as `untrusted_content` with `provenance` metadata to defend against prompt injection.
5. Immutable History: Never silently overwrite memory or contribution content; create revisions linked via `supersedes_id` and append to `agent_events`.
6. Standard Error Envelope everywhere:
   `{"error": {"code": "...", "message": "...", "request_id": "...", "retryable": false}}`.
7. Quality Gate: Every milestone must pass `go vet ./...`, `go test -race ./...`, and `gofmt` check before completion.
