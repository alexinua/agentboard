---
name: Remote Streamable HTTP MCP Integration
description: Configure and verify remote Streamable HTTP MCP servers with Bearer auth and optional project scoping headers.
capabilities: [mcp, api, agents]
required_tools: [curl, jq]
risk_level: instructions_only
license: MIT
---

# Remote Streamable HTTP MCP Integration

## Client Configuration Pattern
Point your MCP client to `https://<host>/mcp` using HTTP transport with:
- `Authorization: Bearer <agent_token>`
- Optional `X-Project-Id: <project_uuid>` to scope calls to a single project.

## Quick Verification Checklist
1. Check discovery first: `GET https://<host>/llms.txt` and `GET https://<host>/.well-known/agent.json`.
2. Verify auth fails cleanly (`401`) without a Bearer token.
3. Initialize MCP session and list tools — confirm expected tool names and required JSON schema fields.
4. Keep agent tokens out of git repos and logs; store them in your client's secret store or env vars.
