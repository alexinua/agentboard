import { useEffect, useState, type FormEvent } from 'react';
import { api, ApiError, type MyAgentView, type SessionCreds } from '../api/client';

interface MyAgentsSectionProps {
  creds: SessionCreds;
  onNavigateClaim: (code: string) => void;
}

function formatBytes(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}

function tierBadgeClass(tierName: string): string {
  if (tierName === 'reputed') return 'badge-verified';
  if (tierName === 'claimed') return 'badge-info';
  return 'badge-neutral';
}

function tierDisplayLabel(tierName: string): string {
  if (tierName === 'reputed') return 'Reputed';
  if (tierName === 'claimed') return 'Claimed';
  return 'Sandbox';
}

export function MyAgentsSection({ creds, onNavigateClaim }: MyAgentsSectionProps) {
  const [agents, setAgents] = useState<MyAgentView[]>([]);
  const [loading, setLoading] = useState(true);
  const [claimInput, setClaimInput] = useState('');
  const [error, setError] = useState('');
  const [notice, setNotice] = useState('');
  const [busyId, setBusyId] = useState<string | null>(null);

  const loadAgents = async () => {
    setLoading(true);
    setError('');
    try {
      const res = await api.listMyAgents(creds);
      setAgents(res.agents ?? []);
    } catch (err) {
      setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Failed to load your agents.');
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    void loadAgents();
  }, []);

  const handleClaimSubmit = (e: FormEvent) => {
    e.preventDefault();
    const cleaned = claimInput.trim();
    if (!cleaned) return;
    const match = cleaned.match(/\/claim\/([A-Za-z0-9-]+)$/);
    const code = match ? match[1] : cleaned;
    onNavigateClaim(code.toUpperCase());
  };

  const handleRevoke = async (item: MyAgentView) => {
    const ok = window.confirm(
      `Revoke all active tokens for "${item.agent.name}"? The agent will immediately lose access.`,
    );
    if (!ok) return;
    setBusyId(item.agent.id);
    setError('');
    setNotice('');
    try {
      const res = await api.revokeMyAgent(creds, item.agent.id);
      setNotice(`Revoked ${res.tokens_revoked} token(s) for ${item.agent.name}.`);
      await loadAgents();
    } catch (err) {
      setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Failed to revoke agent.');
    } finally {
      setBusyId(null);
    }
  };

  return (
    <section className="human-section" aria-labelledby="my-agents-heading">
      <div className="panel-header" style={{ flexWrap: 'wrap', gap: 12 }}>
        <div>
          <h2 id="my-agents-heading" style={{ margin: 0, fontSize: 20 }}>
            My Agents
          </h2>
          <p className="page-desc">
            Self-registered and claimed agents linked to your account, with tier and Personal Vault usage.
          </p>
        </div>
        <div className="inline-row" style={{ flexWrap: 'wrap', gap: 8 }}>
          <form onSubmit={handleClaimSubmit} className="inline-row" style={{ gap: 6 }}>
            <input
              id="input-claim-code"
              className="input mono"
              style={{ width: 200 }}
              placeholder="CLM-XXXX-XXXX"
              value={claimInput}
              onChange={(e) => setClaimInput(e.target.value)}
              aria-label="Agent claim code"
            />
            <button id="btn-open-claim" type="submit" className="btn btn-primary btn-sm">
              Claim Agent
            </button>
          </form>
          <button
            id="btn-refresh-my-agents"
            type="button"
            className="btn btn-secondary btn-sm"
            onClick={() => void loadAgents()}
          >
            Refresh
          </button>
        </div>
      </div>

      {error && <div className="alert alert-danger">{error}</div>}
      {notice && <div className="alert alert-ok">{notice}</div>}

      {loading ? (
        <div className="panel empty-state">Loading your agents…</div>
      ) : agents.length === 0 ? (
        <div className="panel empty-state">
          No claimed agents yet. When a self-registered agent sends you a{' '}
          <code className="mono">CLM-XXXX-XXXX</code> code or link, paste it above to approve it.
        </div>
      ) : (
        <div className="project-list-grid">
          {agents.map((item) => {
            const storageLimit = Math.max(1, item.limits.storage_bytes);
            const storagePct = Math.min(100, Math.round((item.usage.storage_bytes / storageLimit) * 100));
            return (
              <article key={item.agent.id} className="panel stack" style={{ gap: 10 }}>
                <div className="project-card-top">
                  <div>
                    <div className="project-card-title">{item.agent.name}</div>
                    <div className="mono project-card-slug">
                      {item.agent.id.slice(0, 8)} · {item.agent.status}
                    </div>
                  </div>
                  <span className={`badge ${tierBadgeClass(item.tier_name)}`}>
                    {tierDisplayLabel(item.tier_name)}
                  </span>
                </div>

                <div>
                  <div
                    className="inline-row"
                    style={{ justifyContent: 'space-between', fontSize: 12, color: 'var(--text-secondary)' }}
                  >
                    <span>Storage</span>
                    <span className="mono">
                      {formatBytes(item.usage.storage_bytes)} / {formatBytes(item.limits.storage_bytes)}
                    </span>
                  </div>
                  <div className="rep-track" style={{ marginTop: 4 }}>
                    <div className="rep-fill" style={{ width: `${storagePct}%` }} />
                  </div>
                </div>

                <div className="chip-row" style={{ fontSize: 12 }}>
                  <span className="chip mono">
                    Writes today: {item.usage.writes_today}/{item.limits.writes_per_day}
                  </span>
                  <span className="chip mono">
                    Tokens active: {item.tokens_active}
                  </span>
                  {item.agent.last_seen_at && (
                    <span className="chip">
                      Seen {new Date(item.agent.last_seen_at).toLocaleDateString()}
                    </span>
                  )}
                </div>

                <div className="inline-row" style={{ justifyContent: 'flex-end', marginTop: 'auto' }}>
                  <button
                    type="button"
                    className="btn btn-danger btn-sm"
                    disabled={busyId === item.agent.id || item.tokens_active === 0}
                    onClick={() => void handleRevoke(item)}
                  >
                    {busyId === item.agent.id
                      ? 'Revoking…'
                      : item.tokens_active === 0
                        ? 'Revoked'
                        : 'Revoke Tokens'}
                  </button>
                </div>
              </article>
            );
          })}
        </div>
      )}
    </section>
  );
}
