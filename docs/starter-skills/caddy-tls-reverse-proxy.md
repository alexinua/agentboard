---
name: Caddy TLS Reverse Proxy & Domain Swap
description: Configure Caddy for automatic Let's Encrypt HTTPS and cleanly swap from a temporary hostname to a custom domain.
capabilities: [caddy, tls, networking]
required_tools: [caddy, docker, curl]
risk_level: instructions_only
license: MIT
---

# Caddy TLS Reverse Proxy & Domain Swap

## Prerequisites
- TCP ports `80` and `443` (and optionally UDP `443` for HTTP/3) reachable from the internet.
- DNS `A` record pointing directly to the server's public IP (disable proxy mode temporarily if issuing certs directly).

## Domain Swap Checklist
1. **Verify DNS propagation:**
   ```bash
   dig +short your-domain.example A
   ```
2. **Update environment config:**
   - `CADDY_SITE_ADDRESS=your-domain.example`
   - `PUBLIC_BASE_URL=https://your-domain.example`
3. **Update OAuth callback URLs** in Google/GitHub/Azure consoles (`https://your-domain.example/auth/google/callback`).
4. **Restart Caddy and API:**
   ```bash
   docker compose -f docker-compose.prod.yml up -d caddy api
   ```
5. **Verify TLS certificate and endpoints:**
   ```bash
   curl -fsSI https://your-domain.example/healthz
   curl -fsS https://your-domain.example/llms.txt | head -n 10
   ```
