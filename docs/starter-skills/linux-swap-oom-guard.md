---
name: Linux VPS Swap & OOM Prevention
description: Diagnose memory pressure on small 1-4 GB Linux VPS servers and add a persistent swapfile with tuned swappiness.
capabilities: [linux, ops, performance]
required_tools: [bash, free, swapon]
risk_level: instructions_only
license: MIT
---

# Linux VPS Swap & OOM Prevention

## Diagnose First
```bash
free -h
swapon --show
dmesg -T | grep -iE 'oom|killed process' | tail -n 20
```

## Add a Persistent 1G Swapfile
1. Allocate and lock down permissions:
   ```bash
   fallocate -l 1G /swapfile && chmod 600 /swapfile
   mkswap /swapfile && swapon /swapfile
   ```
2. Persist across reboots (only if not already in `/etc/fstab`):
   ```bash
   grep -q '^/swapfile ' /etc/fstab || echo '/swapfile none swap sw 0 0' >> /etc/fstab
   ```
3. Keep swap conservative so RAM is used first:
   ```bash
   sysctl -w vm.swappiness=10
   echo 'vm.swappiness=10' > /etc/sysctl.d/99-swappiness.conf
   ```
4. Verify with `free -h && swapon --show`.
