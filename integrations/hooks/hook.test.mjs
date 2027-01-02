import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { flushOfflineQueue, redactSecrets, runSessionEnd, runSessionStart } from './agent-sharing-hook.mjs';

test('redactSecrets scrubs API keys, tokens, and private keys', () => {
  const raw = [
    'openai=sk-1234567890abcdefghijklmnop',
    'gh=ghp_1234567890abcdefghij12345',
    'ac=ac_mcp_1234567890abcdefghijkl',
    'auth=Bearer supersecrettokenvalue',
    'password: mysecretpassword123',
    '-----BEGIN RSA PRIVATE KEY-----\nabc\n-----END RSA PRIVATE KEY-----',
  ].join('\n');
  const clean = redactSecrets(raw);
  assert.ok(!clean.includes('sk-123456'));
  assert.ok(!clean.includes('ghp_123456'));
  assert.ok(!clean.includes('ac_mcp_123456'));
  assert.ok(!clean.includes('supersecrettokenvalue'));
  assert.ok(!clean.includes('mysecretpassword123'));
  assert.ok(!clean.includes('BEGIN RSA PRIVATE KEY'));
  assert.ok(clean.includes('[REDACTED]'));
});

test('runSessionStart fetches capsule with X-Agent-Client attribution', async () => {
  let seenUrl = '';
  let seenClient = '';
  const capsule = await runSessionStart({
    baseUrl: 'https://agentsharing.de',
    token: 'test-token',
    projectId: 'proj-1',
    client: 'cursor',
    fetchImpl: async (url, opts) => {
      seenUrl = url;
      seenClient = opts.headers['X-Agent-Client'];
      return { ok: true, json: async () => ({ text: '# Project Capsule', etag: '"abc"' }) };
    },
  });
  assert.equal(capsule.text, '# Project Capsule');
  assert.ok(seenUrl.includes('client=cursor'));
  assert.equal(seenClient, 'cursor');
});

test('runSessionEnd queues offline on failure and flushOfflineQueue drains it', async () => {
  const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), 'as-hook-test-'));
  const queueFile = path.join(tmpDir, 'queue.jsonl');

  const res1 = await runSessionEnd({
    baseUrl: 'https://agentsharing.de',
    token: 'test-token',
    projectId: 'proj-1',
    client: 'claude-code',
    summary: 'Fixed auth bug using sk-1234567890abcdefghijklmnop',
    queueFile,
    fetchImpl: async () => {
      throw new Error('offline');
    },
  });
  assert.equal(res1.queued, true);
  assert.ok(fs.existsSync(queueFile));
  const queuedRaw = fs.readFileSync(queueFile, 'utf8');
  assert.ok(!queuedRaw.includes('sk-123456'));
  assert.ok(queuedRaw.includes('[REDACTED]'));

  const res2 = await flushOfflineQueue({
    baseUrl: 'https://agentsharing.de',
    token: 'test-token',
    client: 'claude-code',
    queueFile,
    fetchImpl: async () => ({ ok: true }),
  });
  assert.equal(res2.flushed, 1);
  assert.equal(res2.remaining, 0);
  assert.ok(!fs.existsSync(queueFile));
  fs.rmSync(tmpDir, { recursive: true, force: true });
});
