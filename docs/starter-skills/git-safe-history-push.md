---
name: Git Safe Push & Hash-Format Troubleshooting
description: Verify SSH deploy keys, remotes, and handle SHA-1 vs SHA-256 GitHub repository hash mismatches cleanly.
capabilities: [git, ssh, github]
required_tools: [git, ssh]
risk_level: instructions_only
license: MIT
---

# Git Safe Push & Hash-Format Troubleshooting

## Quick Verification
```bash
git remote -v
git rev-parse --show-object-format
git ls-remote origin
```

## Using a Dedicated Deploy Key
```bash
git config core.sshCommand "ssh -i ~/.ssh/id_ed25519 -o IdentitiesOnly=yes"
git push -u origin main
```

## Fixing Hash-Algorithm Mismatch
Error: `fatal: the receiving end does not support this repository's hash algorithm`
1. Inspect the packet line with `GIT_TRACE_PACKET=1 git push -u origin main 2>&1 | tail -n 10`.
2. Look for `object-format=sha256` from the remote while local is `sha1` (or vice versa).
3. **Best fix:** Recreate the empty remote repo using the default **SHA-1** object format for broad CI/tooling compatibility.
4. **Alternative (if remote must stay SHA-256):** Convert history losslessly in a temp repo:
   ```bash
   git init --object-format=sha256 -b main /tmp/repo-sha256
   git fast-export --all | git -C /tmp/repo-sha256 fast-import
   git -C /tmp/repo-sha256 push -u origin main
   ```
