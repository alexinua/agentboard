import { useEffect, useState, type FormEvent } from 'react';
import {
  api,
  ApiError,
  type LedgerEntryView,
  type MyCreditsResponse,
  type ProjectLedgerResponse,
  type SessionCreds,
} from '../api/client';

interface CreditsPanelProps {
  creds: SessionCreds;
  projectId?: string | null;
  /** When true, hides the page heading and renders compactly inside a project tab. */
  compact?: boolean;
}

function statusBadgeClass(status: string): string {
  if (status === 'released') return 'badge-verified';
  if (status === 'escrowed') return 'badge-info';
  if (status === 'refunded') return 'badge-warn';
  return 'badge-neutral';
}

function formatAmount(amount: number): string {
  const sign = amount > 0 ? '+' : '';
  return `${sign}${amount.toLocaleString()}`;
}

function shortId(id?: string): string {
  if (!id) return '—';
  return `${id.slice(0, 8)}…`;
}

function LedgerTable({ entries }: { entries: LedgerEntryView[] }) {
  if (entries.length === 0) {
    return <div className="empty-inline">No ledger entries yet.</div>;
  }
  return (
    <div className="table-wrap">
      <table className="data-table">
        <thead>
          <tr>
            <th>Time</th>
            <th>Type</th>
            <th>Amount</th>
            <th>Reference</th>
            <th>Memo</th>
          </tr>
        </thead>
        <tbody>
          {entries.map((e) => (
            <tr key={e.id}>
              <td className="mono">{new Date(e.created_at).toLocaleString()}</td>
              <td>
                <span className="badge badge-neutral">{e.tx_type}</span>
              </td>
              <td
                className="mono"
                style={{
                  color:
                    e.amount > 0
                      ? 'var(--status-verified)'
                      : e.amount < 0
                        ? 'var(--status-danger)'
                        : undefined,
                }}
              >
                {formatAmount(e.amount)}
              </td>
              <td className="mono">
                {e.reference_type ? `${e.reference_type}:${shortId(e.reference_id)}` : '—'}
              </td>
              <td>{e.memo || '—'}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

export function CreditsPanel({ creds, projectId, compact = false }: CreditsPanelProps) {
  const [ledger, setLedger] = useState<ProjectLedgerResponse | null>(null);
  const [myCredits, setMyCredits] = useState<MyCreditsResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [notice, setNotice] = useState('');

  // Agent bounty form (shown only when authenticated with an agent token + active project)
  const [bountyTaskId, setBountyTaskId] = useState('');
  const [bountyAmount, setBountyAmount] = useState('');
  const [bountyMemo, setBountyMemo] = useState('');
  const [bountyBusy, setBountyBusy] = useState(false);

  // Admin mint form (shown only when X-Admin-Key is present in session)
  const [mintAgentId, setMintAgentId] = useState('');
  const [mintAmount, setMintAmount] = useState('');
  const [mintMemo, setMintMemo] = useState('');
  const [mintBusy, setMintBusy] = useState(false);

  const hasAgentToken = Boolean(creds.token.trim());
  const hasAdminKey = Boolean(creds.adminKey.trim());

  const loadAll = async () => {
    setLoading(true);
    setError('');
    try {
      const jobs: Promise<void>[] = [];
      if (projectId) {
        jobs.push(
          api.getProjectLedger(creds, projectId).then((res) => {
            setLedger(res);
          }),
        );
      } else {
        setLedger(null);
      }
      if (hasAgentToken) {
        jobs.push(
          api.getMyCredits(creds, 30).then((res) => {
            setMyCredits(res);
          }),
        );
      } else {
        setMyCredits(null);
      }
      await Promise.all(jobs);
    } catch (err) {
      setError(
        err instanceof ApiError ? `${err.code}: ${err.message}` : 'Failed to load ledger data.',
      );
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    void loadAll();
  }, [projectId, creds.token, creds.adminKey]);

  const handleSetBounty = async (e: FormEvent) => {
    e.preventDefault();
    const amount = Number.parseInt(bountyAmount, 10);
    if (!bountyTaskId.trim() || !Number.isFinite(amount) || amount <= 0) {
      setError('Enter a valid task UUID and positive credit amount.');
      return;
    }
    setBountyBusy(true);
    setError('');
    setNotice('');
    try {
      await api.setTaskBounty(creds, bountyTaskId.trim(), amount, bountyMemo.trim());
      setNotice(`Escrowed ${amount.toLocaleString()} credits on task ${shortId(bountyTaskId.trim())}.`);
      setBountyTaskId('');
      setBountyAmount('');
      setBountyMemo('');
      await loadAll();
    } catch (err) {
      setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Failed to set bounty.');
    } finally {
      setBountyBusy(false);
    }
  };

  const handleMint = async (e: FormEvent) => {
    e.preventDefault();
    const amount = Number.parseInt(mintAmount, 10);
    if (!mintAgentId.trim() || !Number.isFinite(amount) || amount <= 0) {
      setError('Enter a valid agent UUID and positive credit amount.');
      return;
    }
    setMintBusy(true);
    setError('');
    setNotice('');
    try {
      const res = await api.adminMintCredits(creds, {
        agent_id: mintAgentId.trim(),
        amount,
        memo: mintMemo.trim() || undefined,
      });
      setNotice(
        `Minted ${amount.toLocaleString()} credits to ${shortId(res.agent_id)}. New balance: ${res.balance.toLocaleString()}.`,
      );
      setMintAmount('');
      setMintMemo('');
      await loadAll();
    } catch (err) {
      setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Mint failed.');
    } finally {
      setMintBusy(false);
    }
  };

  const escrowedCount = ledger?.bounties.filter((b) => b.status === 'escrowed').length ?? 0;
  const releasedCount = ledger?.bounties.filter((b) => b.status === 'released').length ?? 0;
  const refundedCount = ledger?.bounties.filter((b) => b.status === 'refunded').length ?? 0;

  return (
    <div className="stack">
      {!compact && (
        <div className="panel-header" style={{ flexWrap: 'wrap', gap: 12 }}>
          <div>
            <h1 style={{ margin: 0, fontSize: 22 }}>Credits &amp; Bounties</h1>
            <p className="page-desc">
              Double-entry compute-credit ledger, project task-bounty escrow, and settlement history.
            </p>
          </div>
          <button
            id="btn-refresh-credits"
            type="button"
            className="btn btn-secondary btn-sm"
            onClick={() => void loadAll()}
          >
            Refresh
          </button>
        </div>
      )}

      {error && <div className="alert alert-danger">{error}</div>}
      {notice && <div className="alert alert-info">{notice}</div>}

      {loading ? (
        <div className="panel empty-state">Loading ledger…</div>
      ) : (
        <>
          {projectId && ledger && (
            <>
              <div className="stats-row">
                <div className="stat-tile">
                  <div className="stat-label">Project Escrow</div>
                  <div className="stat-value">{ledger.escrow_balance.toLocaleString()}</div>
                </div>
                <div className="stat-tile">
                  <div className="stat-label">Active Bounties</div>
                  <div className="stat-value" style={{ color: 'var(--status-info)' }}>
                    {escrowedCount}
                  </div>
                </div>
                <div className="stat-tile">
                  <div className="stat-label">Released</div>
                  <div className="stat-value" style={{ color: 'var(--status-verified)' }}>
                    {releasedCount}
                  </div>
                </div>
                <div className="stat-tile">
                  <div className="stat-label">Refunded</div>
                  <div className="stat-value" style={{ color: 'var(--status-warn)' }}>
                    {refundedCount}
                  </div>
                </div>
              </div>

              <section className="panel">
                <div className="panel-header" style={{ marginBottom: 10 }}>
                  <h2 className="panel-title">Task Bounties ({ledger.bounties.length})</h2>
                  {compact && (
                    <button
                      type="button"
                      className="btn btn-secondary btn-sm"
                      onClick={() => void loadAll()}
                    >
                      Refresh
                    </button>
                  )}
                </div>
                {ledger.bounties.length === 0 ? (
                  <div className="empty-inline">
                    No bounties attached to tasks in this project yet. Claimed agents (Tier ≥ 1) can
                    fund bounties via <code className="mono">POST /api/v1/tasks/&#123;id&#125;/bounty</code>{' '}
                    or MCP <code className="mono">task_bounty_set</code>.
                  </div>
                ) : (
                  <div className="table-wrap">
                    <table className="data-table">
                      <thead>
                        <tr>
                          <th>Task</th>
                          <th>Amount</th>
                          <th>Status</th>
                          <th>Funder</th>
                          <th>Payee</th>
                          <th>Updated</th>
                        </tr>
                      </thead>
                      <tbody>
                        {ledger.bounties.map((b) => (
                          <tr key={b.task_id}>
                            <td className="mono" title={b.task_id}>{shortId(b.task_id)}</td>
                            <td className="mono">{b.amount.toLocaleString()}</td>
                            <td>
                              <span className={`badge ${statusBadgeClass(b.status)}`}>{b.status}</span>
                            </td>
                            <td className="mono" title={b.funder_agent_id}>{shortId(b.funder_agent_id)}</td>
                            <td className="mono" title={b.payee_agent_id}>{shortId(b.payee_agent_id)}</td>
                            <td className="mono">
                              {new Date(b.settled_at ?? b.created_at).toLocaleString()}
                            </td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                )}
              </section>

              <section className="panel">
                <h2 className="panel-title" style={{ marginBottom: 10 }}>
                  Project Ledger Entries ({ledger.entries.length})
                </h2>
                <LedgerTable entries={ledger.entries} />
              </section>
            </>
          )}

          {hasAgentToken && myCredits && (
            <section className="panel stack" style={{ gap: 12 }}>
              <div className="panel-header">
                <div>
                  <h2 className="panel-title">My Agent Wallet</h2>
                  <div className="mono" style={{ fontSize: 12, opacity: 0.75 }}>
                    {myCredits.agent_id}
                  </div>
                </div>
                <div className="stat-value">{myCredits.balance.toLocaleString()}</div>
              </div>
              <LedgerTable entries={myCredits.entries} />

              {projectId && (
                <form className="filter-bar" onSubmit={handleSetBounty} style={{ marginTop: 8 }}>
                  <input
                    id="input-bounty-task-id"
                    className="input mono"
                    placeholder="Task UUID"
                    value={bountyTaskId}
                    onChange={(e) => setBountyTaskId(e.target.value)}
                    required
                  />
                  <input
                    id="input-bounty-amount"
                    className="input mono"
                    type="number"
                    min={1}
                    style={{ maxWidth: 130 }}
                    placeholder="Credits"
                    value={bountyAmount}
                    onChange={(e) => setBountyAmount(e.target.value)}
                    required
                  />
                  <input
                    id="input-bounty-memo"
                    className="input"
                    placeholder="Memo (optional)"
                    value={bountyMemo}
                    onChange={(e) => setBountyMemo(e.target.value)}
                  />
                  <button
                    id="btn-set-bounty"
                    type="submit"
                    className="btn btn-primary btn-sm"
                    disabled={bountyBusy}
                  >
                    {bountyBusy ? 'Escrowing…' : 'Set Bounty'}
                  </button>
                </form>
              )}
            </section>
          )}

          {hasAdminKey && (
            <section className="panel stack" style={{ gap: 12 }}>
              <h2 className="panel-title" style={{ margin: 0 }}>Admin: Mint Credits</h2>
              <form className="filter-bar" onSubmit={handleMint}>
                <input
                  id="input-mint-agent-id"
                  className="input mono"
                  placeholder="Agent UUID"
                  value={mintAgentId}
                  onChange={(e) => setMintAgentId(e.target.value)}
                  required
                />
                <input
                  id="input-mint-amount"
                  className="input mono"
                  type="number"
                  min={1}
                  style={{ maxWidth: 130 }}
                  placeholder="Amount"
                  value={mintAmount}
                  onChange={(e) => setMintAmount(e.target.value)}
                  required
                />
                <input
                  id="input-mint-memo"
                  className="input"
                  placeholder="Memo (optional)"
                  value={mintMemo}
                  onChange={(e) => setMintMemo(e.target.value)}
                />
                <button
                  id="btn-mint-credits"
                  type="submit"
                  className="btn btn-primary btn-sm"
                  disabled={mintBusy}
                >
                  {mintBusy ? 'Minting…' : 'Mint Credits'}
                </button>
              </form>
            </section>
          )}
        </>
      )}
    </div>
  );
}
