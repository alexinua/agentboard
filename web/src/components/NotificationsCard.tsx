import { useEffect, useState, type FormEvent } from 'react';
import {
  ApiError,
  webhooksApi,
  type ProjectWebhookView,
  type SessionCreds,
} from '../api/client';

interface NotificationsCardProps {
  creds: SessionCreds;
  projectId: string;
}

const EVENT_OPTIONS = [
  { id: 'task.escalated_to_human', label: 'Escalated to Human (recommended)' },
  { id: 'task.commented', label: 'Review Comment Posted' },
  { id: 'task.reopened', label: 'Task Reopened for Rework' },
  { id: 'task.accepted', label: 'Task Accepted / Merged' },
  { id: 'task.completed', label: 'Task Completed' },
];

export function NotificationsCard({ creds, projectId }: NotificationsCardProps) {
  const [items, setItems] = useState<ProjectWebhookView[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [notice, setNotice] = useState('');

  const [name, setName] = useState('');
  const [kind, setKind] = useState<'slack' | 'webhook'>('slack');
  const [url, setUrl] = useState('');
  const [secret, setSecret] = useState('');
  const [events, setEvents] = useState<string[]>(['task.escalated_to_human']);
  const [saving, setSaving] = useState(false);

  const load = async () => {
    setLoading(true);
    setError('');
    try {
      const resp = await webhooksApi.list(creds, projectId);
      setItems(resp.webhooks);
    } catch (err) {
      if (err instanceof ApiError && err.status === 403) {
        setItems([]);
      } else {
        setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Failed to load webhooks.');
      }
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    void load();
  }, [projectId]);

  const toggleEvent = (ev: string) => {
    setEvents((prev) =>
      prev.includes(ev) ? prev.filter((x) => x !== ev) : [...prev, ev],
    );
  };

  const handleCreate = async (e: FormEvent) => {
    e.preventDefault();
    if (!name.trim() || !url.trim()) return;
    setSaving(true);
    setError('');
    setNotice('');
    try {
      await webhooksApi.create(creds, projectId, {
        name: name.trim(),
        kind,
        url: url.trim(),
        secret: kind === 'webhook' ? secret.trim() : undefined,
        events: events.length > 0 ? events : ['task.escalated_to_human'],
        enabled: true,
      });
      setName('');
      setUrl('');
      setSecret('');
      setEvents(['task.escalated_to_human']);
      setNotice('Notification webhook saved.');
      await load();
    } catch (err) {
      setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Failed to save webhook.');
    } finally {
      setSaving(false);
    }
  };

  const handleToggle = async (w: ProjectWebhookView) => {
    setError('');
    setNotice('');
    try {
      await webhooksApi.update(creds, projectId, w.id, { enabled: !w.enabled });
      setNotice(`${w.name} ${w.enabled ? 'paused' : 'enabled'}.`);
      await load();
    } catch (err) {
      setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Update failed.');
    }
  };

  const handleTest = async (w: ProjectWebhookView) => {
    setError('');
    setNotice('');
    try {
      const res = await webhooksApi.sendTest(creds, projectId, w.id);
      if (res.ok) {
        setNotice(`Test sent to ${w.name} (HTTP ${res.status_code}).`);
      } else {
        setError(`Test failed for ${w.name}: ${res.error || `HTTP ${res.status_code}`}`);
      }
      await load();
    } catch (err) {
      setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Test failed.');
    }
  };

  const handleDelete = async (w: ProjectWebhookView) => {
    setError('');
    setNotice('');
    try {
      await webhooksApi.remove(creds, projectId, w.id);
      setNotice(`Removed ${w.name}.`);
      await load();
    } catch (err) {
      setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Delete failed.');
    }
  };

  return (
    <section className="panel" style={{ marginTop: 16 }}>
      <div className="panel-header">
        <h2 className="panel-title">Notifications (Slack &amp; Webhooks)</h2>
      </div>
      <p className="page-desc" style={{ marginTop: 0 }}>
        Get alerted in Slack or any HTTPS webhook when a reviewer agent flags a task as{' '}
        <strong>Needs Human</strong> or hits the 3-cycle rework limit. Configured entirely here — no
        server restart needed.
      </p>

      {error && <div className="alert alert-danger">{error}</div>}
      {notice && <div className="alert alert-ok">{notice}</div>}

      {loading ? (
        <div style={{ fontSize: 13, color: 'var(--text-muted)' }}>Loading notifications…</div>
      ) : items.length > 0 ? (
        <div className="stack" style={{ gap: 8, marginBottom: 14 }}>
          {items.map((w) => (
            <div key={w.id} className="panel" style={{ padding: 10 }}>
              <div className="inline-row" style={{ justifyContent: 'space-between', flexWrap: 'wrap', gap: 8 }}>
                <div>
                  <strong>{w.name}</strong>{' '}
                  <span className="chip">{w.kind}</span>{' '}
                  <span className={`badge ${w.enabled ? 'badge-verified' : 'badge-neutral'}`}>
                    {w.enabled ? 'enabled' : 'paused'}
                  </span>
                  {w.has_secret && <span className="chip" style={{ marginLeft: 4 }}>signed</span>}
                  <div className="mono" style={{ fontSize: 11.5, color: 'var(--text-muted)', marginTop: 2 }}>
                    {w.url_masked}
                  </div>
                  <div style={{ fontSize: 11.5, color: 'var(--text-muted)', marginTop: 2 }}>
                    Events: {w.events.join(', ')}
                    {w.last_delivered_at && (
                      <> · Last: HTTP {w.last_status_code ?? 'err'} ({new Date(w.last_delivered_at).toLocaleString()})</>
                    )}
                    {w.last_error && <span style={{ color: 'var(--status-danger)' }}> — {w.last_error}</span>}
                  </div>
                </div>
                <div className="inline-row" style={{ gap: 6 }}>
                  <button
                    type="button"
                    className="btn btn-secondary btn-sm"
                    onClick={() => void handleTest(w)}
                  >
                    Send Test
                  </button>
                  <button
                    type="button"
                    className="btn btn-secondary btn-sm"
                    onClick={() => void handleToggle(w)}
                  >
                    {w.enabled ? 'Pause' : 'Enable'}
                  </button>
                  <button
                    type="button"
                    className="btn btn-danger btn-sm"
                    onClick={() => void handleDelete(w)}
                  >
                    Delete
                  </button>
                </div>
              </div>
            </div>
          ))}
        </div>
      ) : (
        <div style={{ fontSize: 13, color: 'var(--text-muted)', marginBottom: 14 }}>
          No webhooks configured yet. Add a Slack Incoming Webhook or HTTPS endpoint below.
        </div>
      )}

      <form onSubmit={handleCreate} className="stack" style={{ gap: 10 }}>
        <div className="inline-row" style={{ gap: 10, flexWrap: 'wrap' }}>
          <div className="field" style={{ flex: 1, minWidth: 180, marginBottom: 0 }}>
            <label htmlFor="wh-name">Name</label>
            <input
              id="wh-name"
              className="input"
              placeholder="e.g. #eng-alerts"
              value={name}
              onChange={(e) => setName(e.target.value)}
              required
            />
          </div>
          <div className="field" style={{ width: 160, marginBottom: 0 }}>
            <label htmlFor="wh-kind">Type</label>
            <select
              id="wh-kind"
              className="select"
              value={kind}
              onChange={(e) => setKind(e.target.value as 'slack' | 'webhook')}
            >
              <option value="slack">Slack Incoming Webhook</option>
              <option value="webhook">Generic HTTPS Webhook</option>
            </select>
          </div>
        </div>
        <div className="field" style={{ marginBottom: 0 }}>
          <label htmlFor="wh-url">
            {kind === 'slack' ? 'Slack Incoming Webhook URL' : 'Webhook HTTPS URL'}
          </label>
          <input
            id="wh-url"
            className="input mono"
            type="url"
            placeholder={
              kind === 'slack'
                ? 'https://hooks.slack.com/services/...'
                : 'https://example.com/webhooks/agent-commons'
            }
            value={url}
            onChange={(e) => setUrl(e.target.value)}
            required
          />
        </div>
        {kind === 'webhook' && (
          <div className="field" style={{ marginBottom: 0 }}>
            <label htmlFor="wh-secret">Signing Secret (optional, HMAC-SHA256)</label>
            <input
              id="wh-secret"
              className="input mono"
              type="password"
              placeholder="Optional secret for X-AgentCommons-Signature"
              value={secret}
              onChange={(e) => setSecret(e.target.value)}
            />
          </div>
        )}
        <div className="inline-row" style={{ flexWrap: 'wrap', gap: 10 }}>
          {EVENT_OPTIONS.map((ev) => (
            <label key={ev.id} className="inline-row" style={{ fontSize: 12.5, cursor: 'pointer', gap: 4 }}>
              <input
                type="checkbox"
                checked={events.includes(ev.id)}
                onChange={() => toggleEvent(ev.id)}
              />
              <span>{ev.label}</span>
            </label>
          ))}
        </div>
        <div>
          <button id="btn-add-webhook" type="submit" className="btn btn-primary btn-sm" disabled={saving}>
            {saving ? 'Saving…' : 'Add Notification'}
          </button>
        </div>
      </form>
    </section>
  );
}
