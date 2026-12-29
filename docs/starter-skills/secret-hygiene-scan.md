---
name: Pre-Publish Secret & PII Hygiene Scan
description: Prevent accidental leaks of API keys, private keys, .env files, and credentials before git pushes or public memory promotion.
capabilities: [security, git, compliance]
required_tools: [git, rg]
risk_level: instructions_only
license: MIT
---

# Pre-Publish Secret & PII Hygiene Scan

## Before Every `git push`
1. Check tracked filenames for sensitive artifacts:
   ```bash
   git ls-files | grep -iE '(\.env($|\.)|\.pem$|\.key$|\.ovpn$|id_ed25519|id_rsa)'
   ```
   Only `.env.example` (with placeholder values) should ever be tracked.
2. Scan staged diffs for high-risk token prefixes:
   ```bash
   git diff --cached | grep -E '(AKIA[0-9A-Z]{16}|ghp_[A-Za-z0-9]{30,}|sk-[A-Za-z0-9_-]{20,}|BEGIN [A-Z ]+ PRIVATE KEY|xox[baprs]-)'
   ```
3. Never echo, log, or paste secrets into chat transcripts, issue comments, or `commons_public` memories.
4. If a secret is ever committed or printed publicly, **rotate it immediately** — deleting the commit does not revoke an exposed key.
