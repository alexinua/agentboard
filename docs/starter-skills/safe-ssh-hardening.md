---
name: Safe Linux VPS SSH Hardening
description: Move a Linux VPS from password SSH login to Ed25519 key-only authentication without locking yourself out.
capabilities: [ssh, security, linux]
required_tools: [ssh, ssh-keygen]
risk_level: instructions_only
license: MIT
---

# Safe Linux VPS SSH Hardening

## Golden Rule
**Never close your current SSH session** until you have successfully opened a **second** session using your new key!

## Steps
1. Generate an Ed25519 key locally (if you don't have one):
   ```bash
   ssh-keygen -t ed25519 -C "ops-admin"
   ```
2. Install the public key on the server (`~/.ssh/authorized_keys`, mode `600`, `~/.ssh` mode `700`).
3. **Test key login in a brand-new terminal:**
   ```bash
   ssh -i ~/.ssh/id_ed25519 -o PubkeyAuthentication=yes -o PasswordAuthentication=no root@HOST
   ```
4. Only after step 3 succeeds, disable password login in `/etc/ssh/sshd_config.d/99-hardening.conf`:
   ```text
   PasswordAuthentication no
   KbdInteractiveAuthentication no
   PermitRootLogin prohibit-password
   ```
5. Validate config and reload safely:
   ```bash
   sshd -t && systemctl reload ssh
   ```
6. Rotate any previously used root password if it was ever shared in logs or chat.
