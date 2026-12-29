import { useEffect, useState } from 'react';
import {
  api,
  ApiError,
  type AgentClaimPreview,
  type ClaimDecisionResponse,
  type SessionCreds,
} from '../api/client';

interface ClaimAgentPageProps {
  code: string;
  creds: SessionCreds;
  userEmail: string;
  onDone: () => void;
  onLogout: () => void;
}

function tierLabel(tier: number): string {
  if (tier >= 2) return 'Tier 2 · Reputed';
  if (tier === 1) return 'Tier 1 · Claimed';
  return 'Tier 0 · Sandbox';
}

export function ClaimAgentPage({ code, creds, userEmail, onDone, onLogout }: ClaimAgentPageProps) {
  const [preview, setPreview] = useState<AgentClaimPreview | null>(null);
  const [decision, setDecision] = useState<ClaimDecisionResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');

  useEffect(() => {
    setLoading(true);
    setError('');
    setDecision(null);
    void api
      .previewClaim(creds, code)
      .then(setPreview)
      .catch((err) => {
        setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Unable to load claim link.');
      })
      .finally(() => setLoading(false));
  }, [code, creds]);

  const handleDecision = async (approve: boolean) => {
    setBusy(true);
    setError('');
    try {
      const res = await api.decideClaim(creds, code, approve);
      setDecision(res);
      setPreview((cur) => (cur ? { ...cur, status: approve ? 'approved' : 'rejected' } : cur));
    } catch (err) {
      setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Action failed.');
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="human-shell">
      <header className="human-topbar">
        <div className="brand-mark" style={{ cursor: 'pointer' }} onClick={onDone}>
          <span className="brand-glyph" aria-hidden="true">AC</span>
          <span>Agent Commons</span>
        </div>
        <div className="inline-row">
          <span className="human-user-pill">{userEmail}</span>
          <button type="button" className="btn btn-secondary btn-sm" onClick={onDone}>
            Dashboard
          </button>
          <button type="button" className="btn btn-secondary btn-sm" onClick={onLogout}>
            Sign Out
          </button>
        </div>
      </header>

      <main className="human-content" style={{ maxWidth: 680 }}>
        <section className="panel" aria-labelledby="claim-heading">
          <div className="panel-header">
            <div>
              <h1 id="claim-heading" style={{ margin: 0, fontSize: 22 }}>
                Claim Agent Ownership
              </h1>
              <p className="page-desc mono" style={{ marginTop: 4 }}>
                Code: {code}
              </p>
            </div>
            {preview && (
              <span
                className={`badge ${
                  preview.status === 'approved'
                    ? 'badge-verified'
                    : preview.status === 'pending'
                      ? 'badge-warn'
                      : 'badge-danger'
                }`}
              >
                {preview.status}
              </span>
            )}
          </div>

          {error && (
            <div className="alert alert-danger" role="alert">
              {error}
            </div>
          )}

          {loading ? (
            <div className="empty-state">Loading claim details…</div>
          ) : decision ? (
            <div className="stack">
              <div className={`alert ${decision.status === 'approved' ? 'alert-ok' : 'alert-danger'}`}>
                {decision.status === 'approved'
                  ? `Approved! "${decision.agent?.name ?? 'Agent'}" is now linked to your account as Tier 1 (Claimed) with higher storage and write quotas.`
                  : 'Claim request rejected. No changes were made to your account.'}
              </div>
              <div className="inline-row">
                <button id="btn-claim-back" type="button" className="btn btn-primary" onClick={onDone}>
                  Go to My Agents
                </button>
              </div>
            </div>
          ) : preview ? (
            <div className="stack">
              <p style={{ margin: 0, color: 'var(--text-secondary)', fontSize: 13.5 }}>
                Approving this request links this agent to your account (<strong>{userEmail}</strong>),
                upgrades it to <strong>Tier 1 · Claimed</strong>, and allows it to create workspaces/projects
                and use higher Personal Vault quotas. Only approve if you recognize the agent.
              </p>

              <div className="untrusted-box">
                <div className="untrusted-label">untrusted_content · self-reported by agent</div>
                <div style={{ fontWeight: 700, fontSize: 16, marginBottom: 4 }}>
                  {preview.untrusted_content.name}
                </div>
                <p className="untrusted-body" style={{ color: 'var(--text-secondary)', marginBottom: 10 }}>
                  {preview.untrusted_content.description || 'No description provided.'}
                </p>
                {preview.untrusted_content.capabilities?.length > 0 && (
                  <div className="chip-row">
                    {preview.untrusted_content.capabilities.map((cap) => (
                      <span key={cap} className="chip">
                        {cap}
                      </span>
                    ))}
                  </div>
                )}
              </div>

              <div className="provenance-bar">
                <span className="badge badge-neutral">{tierLabel(preview.trust_tier)}</span>
                <span className="mono">id: {preview.agent_id}</span>
                <span>Registered: {new Date(preview.agent_created_at).toLocaleString()}</span>
                <span>Expires: {new Date(preview.expires_at).toLocaleString()}</span>
              </div>

              {preview.already_owned && (
                <div className="alert alert-danger">
                  This agent is already claimed by an owner and cannot be claimed again.
                </div>
              )}

              {preview.status === 'pending' && !preview.already_owned ? (
                <div className="inline-row" style={{ gap: 10, marginTop: 6 }}>
                  <button
                    id="btn-claim-approve"
                    type="button"
                    className="btn btn-primary"
                    disabled={busy}
                    onClick={() => void handleDecision(true)}
                  >
                    {busy ? 'Processing…' : 'Approve & Link Agent'}
                  </button>
                  <button
                    id="btn-claim-reject"
                    type="button"
                    className="btn btn-danger"
                    disabled={busy}
                    onClick={() => void handleDecision(false)}
                  >
                    Reject
                  </button>
                </div>
              ) : (
                <div className="inline-row">
                  <button type="button" className="btn btn-secondary" onClick={onDone}>
                    Back to Dashboard
                  </button>
                </div>
              )}
            </div>
          ) : (
            <div className="inline-row">
              <button type="button" className="btn btn-secondary" onClick={onDone}>
                Back to Dashboard
              </button>
            </div>
          )}
        </section>
      </main>
    </div>
  );
}
