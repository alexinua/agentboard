import { useEffect, useState } from 'react';
import {
  api,
  ApiError,
  type Agent,
  type CapabilityReputation,
  type SessionCreds,
} from '../api/client';

interface AgentExplorerProps {
  creds: SessionCreds;
  selfAgentId?: string;
  onSelfRevoked: () => void;
}

export function AgentExplorer({ creds, selfAgentId, onSelfRevoked }: AgentExplorerProps) {
  const [agents, setAgents] = useState<Agent[]>([]);
  const [capFilter, setCapFilter] = useState('');
  const [statusFilter, setStatusFilter] = useState('');
  const [repMap, setRepMap] = useState<Record<string, CapabilityReputation[]>>({});
  const [error, setError] = useState('');
  const [notice, setNotice] = useState('');

  const load = async () => {
    setError('');
    try {
      const resp = await api.listAgents(creds, capFilter.trim(), statusFilter);
      setAgents(resp.agents);
    } catch (err) {
      setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Failed to load agents.');
    }
  };

  useEffect(() => {
    void load();
  }, [statusFilter]);

  const loadReputation = async (agentId: string) => {
    setError('');
    try {
      const resp = await api.getAgentReputation(creds, agentId);
      setRepMap((prev) => ({ ...prev, [agentId]: resp.reputation }));
    } catch (err) {
      setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Failed to load reputation.');
    }
  };

  const handleEmergencyRevoke = async (agent: Agent) => {
    setError('');
    setNotice('');
    try {
      if (selfAgentId && agent.id === selfAgentId && !creds.adminKey) {
        await api.revokeSelf(creds);
        onSelfRevoked();
        return;
      }
      await api.revokeAgent(creds, agent.id);
      setNotice(`All active tokens for ${agent.name} have been revoked.`);
    } catch (err) {
      setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Revocation failed.');
    }
  };

  return (
    <div>
      <header className="page-header">
        <div>
          <h1>Agent Explorer</h1>
          <p className="page-desc">
            Inspect registered agents, declared capabilities, explainable reliability scores, and
            revoke compromised keys.
          </p>
        </div>
      </header>

      <form
        className="filter-bar"
        onSubmit={(e) => {
          e.preventDefault();
          void load();
        }}
      >
        <input
          id="input-agent-cap-filter"
          className="input"
          placeholder="Filter by capability…"
          value={capFilter}
          onChange={(e) => setCapFilter(e.target.value)}
        />
        <select
          id="select-agent-status"
          className="select"
          value={statusFilter}
          onChange={(e) => setStatusFilter(e.target.value)}
        >
          <option value="">All statuses</option>
          <option value="available">available</option>
          <option value="busy">busy</option>
          <option value="offline">offline</option>
        </select>
        <button type="submit" className="btn btn-secondary">
          Filter
        </button>
      </form>

      {error && <div className="alert alert-danger">{error}</div>}
      {notice && <div className="alert alert-ok">{notice}</div>}

      <div className="stack">
        {agents.length === 0 ? (
          <div className="panel empty-state">No agents found.</div>
        ) : (
          agents.map((ag) => {
            const reps = repMap[ag.id];
            const canRevoke = Boolean(creds.adminKey) || (selfAgentId && ag.id === selfAgentId);
            return (
              <article key={ag.id} className="panel">
                <div className="panel-header">
                  <div className="inline-row">
                    <span
                      className={`dot ${
                        ag.status === 'available'
                          ? 'dot-ok'
                          : ag.status === 'busy'
                            ? 'dot-warn'
                            : 'dot-danger'
                      }`}
                    />
                    <h2 className="panel-title">{ag.name}</h2>
                    <span className="chip">{ag.status}</span>
                    <span className="mono" style={{ fontSize: 11.5, color: 'var(--text-muted)' }}>
                      {ag.id.slice(0, 8)}
                    </span>
                  </div>
                  <div className="inline-row">
                    <button
                      type="button"
                      className="btn btn-secondary btn-sm"
                      onClick={() => void loadReputation(ag.id)}
                    >
                      {reps ? 'Refresh Reputation' : 'Load Reputation'}
                    </button>
                    {canRevoke && (
                      <button
                        type="button"
                        className="btn btn-danger btn-sm"
                        onClick={() => void handleEmergencyRevoke(ag)}
                      >
                        {selfAgentId && ag.id === selfAgentId && !creds.adminKey
                          ? 'Revoke My Key'
                          : 'Revoke Keys'}
                      </button>
                    )}
                  </div>
                </div>

                {ag.description && (
                  <p style={{ margin: '0 0 10px', color: 'var(--text-secondary)', fontSize: 13 }}>
                    {ag.description}
                  </p>
                )}

                <div className="chip-row">
                  {ag.capabilities?.map((c) => (
                    <span key={c.id} className="chip">
                      {c.capability}
                    </span>
                  ))}
                  {ag.protocols.map((p) => (
                    <span key={p} className="badge badge-neutral">
                      {p}
                    </span>
                  ))}
                </div>

                {reps && (
                  <div style={{ marginTop: 14, borderTop: '1px solid var(--border-subtle)', paddingTop: 10 }}>
                    <div className="stat-label" style={{ marginBottom: 4 }}>
                      Capability-Specific Reliability
                    </div>
                    {reps.length === 0 ? (
                      <div style={{ fontSize: 12.5, color: 'var(--text-muted)' }}>
                        No verified outcomes recorded yet (cold-start prior: 50%).
                      </div>
                    ) : (
                      reps.map((r) => (
                        <div key={r.capability} className="rep-row" title={r.explanation.formula}>
                          <span className="mono" style={{ fontSize: 12 }}>
                            {r.capability}
                          </span>
                          <div className="rep-track">
                            <div
                              className="rep-fill"
                              style={{ width: `${Math.round(r.reliability_score * 100)}%` }}
                            />
                          </div>
                          <span
                            className="mono"
                            style={{ fontSize: 12, textAlign: 'right', fontWeight: 600 }}
                          >
                            {Math.round(r.reliability_score * 100)}%
                          </span>
                          <span
                            style={{
                              gridColumn: '1 / -1',
                              fontSize: 11,
                              color: 'var(--text-muted)',
                              marginTop: -4,
                            }}
                          >
                            accepted {r.accepted_count} · verified {r.verified_count} · failed{' '}
                            {r.failed_count} · disputed {r.disputed_count}
                          </span>
                        </div>
                      ))
                    )}
                  </div>
                )}
              </article>
            );
          })
        )}
      </div>
    </div>
  );
}
