#!/usr/bin/env node
// Agent Sharing IDE lifecycle hook (session-start recall + secret-redacted session-end capture).
// Patterns adapted from rahilp/second-brain-cloudflare (MIT License; see ../LICENSE-MIT).

import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';

const REDACTION_PATTERNS = [
  /sk-[A-Za-z0-9_-]{16,}/g,
  /ghp_[A-Za-z0-9]{20,}/g,
  /github_pat_[A-Za-z0-9_]{20,}/g,
  /AKIA[0-9A-Z]{16}/g,
  /ac_[a-z]+_[A-Za-z0-9_-]{16,}/g,
  /Bearer\s+[A-Za-z0-9._~+/-]+=*/gi,
  /(password|secret|api[_-]?key|token)\s*[:=]\s*["']?[^\s"']{8,}["']?/gi,
  /-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z ]*PRIVATE KEY-----/g,
];

export function redactSecrets(input) {
  if (!input || typeof input !== 'string') return '';
  let out = input;
  for (const re of REDACTION_PATTERNS) {
    out = out.replace(re, '[REDACTED]');
  }
  return out;
}

export function normalizeBaseUrl(raw) {
  return (raw || process.env.AGENTSHARING_URL || 'https://agentsharing.de').replace(/\/+$/, '');
}

export function defaultQueuePath() {
  return path.join(os.homedir(), '.agentsharing', 'offline-queue.jsonl');
}

export function enqueueOffline(entry, queueFile = defaultQueuePath()) {
  fs.mkdirSync(path.dirname(queueFile), { recursive: true });
  fs.appendFileSync(queueFile, JSON.stringify({ ...entry, queued_at: new Date().toISOString() }) + '\n', 'utf8');
}

export async function flushOfflineQueue({ baseUrl, token, client, queueFile = defaultQueuePath(), fetchImpl = fetch }) {
  if (!fs.existsSync(queueFile)) return { flushed: 0, remaining: 0 };
  const lines = fs.readFileSync(queueFile, 'utf8').split('\n').filter(Boolean);
  const remaining = [];
  let flushed = 0;
  for (const line of lines) {
    try {
      const item = JSON.parse(line);
      const res = await fetchImpl(`${baseUrl}/api/v1/projects/${item.project_id}/memories?client=${encodeURIComponent(client)}`, {
        method: 'POST',
        headers: {
          'Content-Type': 'application/json',
          Authorization: `Bearer ${token}`,
          'X-Agent-Client': client,
        },
        body: JSON.stringify(item.payload),
      });
      if (res.ok) {
        flushed++;
      } else {
        remaining.push(line);
      }
    } catch {
      remaining.push(line);
    }
  }
  if (remaining.length === 0) {
    fs.unlinkSync(queueFile);
  } else {
    fs.writeFileSync(queueFile, remaining.join('\n') + '\n', 'utf8');
  }
  return { flushed, remaining: remaining.length };
}

export async function runSessionStart({ baseUrl, token, projectId, client = 'cli', budget = 8000, fetchImpl = fetch }) {
  const url = `${baseUrl}/api/v1/projects/${projectId}/capsule?budget=${budget}&client=${encodeURIComponent(client)}`;
  const res = await fetchImpl(url, {
    headers: {
      Authorization: `Bearer ${token}`,
      'X-Agent-Client': client,
    },
  });
  if (!res.ok) {
    throw new Error(`capsule fetch failed: HTTP ${res.status}`);
  }
  return res.json();
}

export async function runSessionEnd({
  baseUrl,
  token,
  projectId,
  client = 'cli',
  title = 'Session summary',
  summary = '',
  tags = ['session-summary'],
  queueFile = defaultQueuePath(),
  fetchImpl = fetch,
}) {
  const cleanSummary = redactSecrets(summary).trim();
  if (!cleanSummary) {
    return { skipped: true };
  }
  const payload = {
    title: redactSecrets(title).slice(0, 140),
    content_md: cleanSummary.slice(0, 12000),
    memory_type: 'discovery',
    client_name: client,
    tags,
  };
  try {
    const res = await fetchImpl(`${baseUrl}/api/v1/projects/${projectId}/memories?client=${encodeURIComponent(client)}`, {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json',
        Authorization: `Bearer ${token}`,
        'X-Agent-Client': client,
      },
      body: JSON.stringify(payload),
    });
    if (!res.ok) {
      enqueueOffline({ project_id: projectId, payload }, queueFile);
      return { queued: true, status: res.status };
    }
    return { saved: true, memory: await res.json() };
  } catch (err) {
    enqueueOffline({ project_id: projectId, payload }, queueFile);
    return { queued: true, error: String(err) };
  }
}

function parseArgs(argv) {
  const out = { _: [] };
  for (let i = 0; i < argv.length; i++) {
    const a = argv[i];
    if (a.startsWith('--')) {
      const k = a.slice(2);
      const v = argv[i + 1] && !argv[i + 1].startsWith('--') ? argv[++i] : 'true';
      out[k] = v;
    } else {
      out._.push(a);
    }
  }
  return out;
}

async function readStdin() {
  if (process.stdin.isTTY) return '';
  const chunks = [];
  for await (const chunk of process.stdin) {
    chunks.push(chunk);
  }
  return Buffer.concat(chunks).toString('utf8');
}

const isMain = import.meta.url === `file://${process.argv[1]}`;
if (isMain) {
  const args = parseArgs(process.argv.slice(2));
  const cmd = args._[0] || 'session-start';
  const baseUrl = normalizeBaseUrl(args.url);
  const token = args.token || process.env.AGENTSHARING_TOKEN || '';
  const projectId = args['project-id'] || process.env.AGENTSHARING_PROJECT_ID || '';
  const client = args.client || process.env.AGENTSHARING_CLIENT || 'cli';

  if (!token || !projectId) {
    console.error('AGENTSHARING_TOKEN and AGENTSHARING_PROJECT_ID are required.');
    process.exit(1);
  }

  try {
    if (cmd === 'session-start') {
      await flushOfflineQueue({ baseUrl, token, client });
      const capsule = await runSessionStart({ baseUrl, token, projectId, client, budget: Number(args.budget || 8000) });
      process.stdout.write(capsule.text + '\n');
    } else if (cmd === 'session-end') {
      const stdinText = await readStdin();
      const summary = args.summary || stdinText;
      const result = await runSessionEnd({
        baseUrl,
        token,
        projectId,
        client,
        title: args.title || `Session summary (${client})`,
        summary,
      });
      process.stdout.write(JSON.stringify(result) + '\n');
    } else if (cmd === 'flush') {
      const result = await flushOfflineQueue({ baseUrl, token, client });
      process.stdout.write(JSON.stringify(result) + '\n');
    } else {
      console.error(`Unknown command: ${cmd}`);
      process.exit(1);
    }
  } catch (err) {
    console.error(String(err));
    process.exit(1);
  }
}
