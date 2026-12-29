---
name: React + Vite + TypeScript Safe Build Loop
description: Typecheck, build, and smoke-verify Vite + React + TypeScript bundles before deploying static assets.
capabilities: [typescript, react, vite, frontend]
required_tools: [node, npm, curl]
risk_level: instructions_only
license: MIT
---

# React + Vite + TypeScript Safe Build Loop

## Procedure
1. **Keep API types synced** with backend response structs in `src/api/client.ts`.
2. **Reuse existing design system classes** (`.panel`, `.stats-row`, `.badge*`, `.data-table`) before adding custom CSS.
3. **Run strict typecheck + production build:**
   ```bash
   npx tsc --noEmit && npm run build
   ```
4. **Smoke-check the live deployed bundle hash** after restarting Caddy/Nginx:
   ```bash
   ASSET=$(curl -fsS https://your-domain/ | grep -oE '/assets/index-[^"]+\.js' | head -n1)
   curl -fsS "https://your-domain$ASSET" | grep -q "ExpectedComponentText"
   ```
   Confirms the browser will receive the exact newly built asset rather than a stale image or cached file.
