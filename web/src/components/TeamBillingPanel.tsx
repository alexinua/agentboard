import { useEffect, useState, type FormEvent } from 'react';
import {
  ApiError,
  billingApi,
  type BillingPlan,
  type MemberInviteResponse,
  type SessionCreds,
  type WorkspaceBillingResponse,
  type WorkspaceMemberView,
} from '../api/client';

interface TeamBillingPanelProps {
  creds: SessionCreds;
  workspaceId: string;
}

function formatPrice(plan: BillingPlan): string {
  if (plan.code === 'enterprise') return 'Custom';
  if (plan.price_monthly_cents === 0) return '€0 / mo';
  return `€${(plan.price_monthly_cents / 100).toFixed(0)} / mo`;
}

function limitLabel(n: number): string {
  return n <= 0 ? '∞' : String(n);
}

export function TeamBillingPanel({ creds, workspaceId }: TeamBillingPanelProps) {
  const [billing, setBilling] = useState<WorkspaceBillingResponse | null>(null);
  const [plans, setPlans] = useState<BillingPlan[]>([]);
  const [members, setMembers] = useState<WorkspaceMemberView[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [notice, setNotice] = useState('');

  const [inviteEmail, setInviteEmail] = useState('');
  const [inviteRole, setInviteRole] = useState<'admin' | 'member' | 'observer'>('member');
  const [lastInvite, setLastInvite] = useState<MemberInviteResponse | null>(null);

  const [billingEmail, setBillingEmail] = useState('');
  const [taxId, setTaxId] = useState('');

  const load = async () => {
    setLoading(true);
    setError('');
    try {
      const [bRes, pRes, mRes] = await Promise.all([
        billingApi.getWorkspaceBilling(creds, workspaceId),
        billingApi.listPlans(),
        billingApi.listMembers(creds, workspaceId),
      ]);
      setBilling(bRes);
      setPlans(pRes.plans);
      setMembers(mRes.members);
      setBillingEmail(bRes.subscription.billing_email);
      setTaxId(bRes.subscription.tax_id);
    } catch (err) {
      setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Failed to load team & billing.');
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    if (workspaceId) void load();
  }, [workspaceId]);

  const handleCreateInvite = async (e: FormEvent) => {
    e.preventDefault();
    setError('');
    setNotice('');
    try {
      const inv = await billingApi.createMemberInvite(creds, workspaceId, {
        invited_email: inviteEmail.trim() || undefined,
        role: inviteRole,
        max_uses: 1,
        expires_in_hours: 168,
      });
      setLastInvite(inv);
      setInviteEmail('');
      setNotice(`Invite created (${inv.invite_code}). Share the link with your teammate.`);
    } catch (err) {
      setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Could not create invite.');
    }
  };

  const handleRemoveMember = async (userId: string) => {
    setError('');
    setNotice('');
    try {
      await billingApi.removeMember(creds, workspaceId, userId);
      setNotice('Member removed and workspace project access revoked.');
      await load();
    } catch (err) {
      setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Remove failed.');
    }
  };

  const handleSaveProfile = async (e: FormEvent) => {
    e.preventDefault();
    setError('');
    setNotice('');
    try {
      await billingApi.updateBillingProfile(creds, workspaceId, billingEmail.trim(), taxId.trim());
      setNotice('Billing profile saved.');
      await load();
    } catch (err) {
      setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Save failed.');
    }
  };

  const handleAdminPlanChange = async (code: string) => {
    setError('');
    setNotice('');
    try {
      await billingApi.adminSetPlan(creds, workspaceId, code);
      setNotice(`Workspace plan switched to ${code}.`);
      await load();
    } catch (err) {
      setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Plan change failed.');
    }
  };

  if (loading) {
    return <div className="panel empty-state">Loading team &amp; billing…</div>;
  }

  return (
    <div className="stack">
      <div className="panel-header" style={{ flexWrap: 'wrap', gap: 12 }}>
        <div>
          <h1 style={{ margin: 0, fontSize: 22 }}>Team &amp; Billing</h1>
          <p className="page-desc">
            Invite human teammates to this workspace, track seat &amp; project usage, and manage your EUR plan.
          </p>
        </div>
        <button type="button" className="btn btn-secondary btn-sm" onClick={() => void load()}>
          Refresh
        </button>
      </div>

      {error && <div className="alert alert-danger">{error}</div>}
      {notice && <div className="alert alert-ok">{notice}</div>}

      {billing && (
        <div className="stats-row">
          <div className="stat-tile">
            <div className="stat-label">Active Plan</div>
            <div className="stat-value">{billing.plan.display_name}</div>
          </div>
          <div className="stat-tile">
            <div className="stat-label">Human Seats</div>
            <div className="stat-value">
              {billing.usage.seats_used} / {limitLabel(billing.plan.max_seats)}
            </div>
          </div>
          <div className="stat-tile">
            <div className="stat-label">Projects</div>
            <div className="stat-value">
              {billing.usage.projects_used} / {limitLabel(billing.plan.max_projects)}
            </div>
          </div>
          <div className="stat-tile">
            <div className="stat-label">Agents</div>
            <div className="stat-value">
              {billing.usage.agents_used} / {limitLabel(billing.plan.max_agents)}
            </div>
          </div>
        </div>
      )}

      <section className="panel stack" style={{ gap: 12 }}>
        <h2 className="panel-title" style={{ margin: 0 }}>Workspace Members ({members.length})</h2>
        {members.length === 0 ? (
          <div className="empty-inline">Only the workspace owner is currently in this workspace.</div>
        ) : (
          <div className="table-wrap">
            <table className="data-table">
              <thead>
                <tr>
                  <th>Name</th>
                  <th>Email</th>
                  <th>Role</th>
                  <th />
                </tr>
              </thead>
              <tbody>
                {members.map((m) => (
                  <tr key={m.user_id}>
                    <td>{m.display_name || '—'}</td>
                    <td className="mono">{m.email}</td>
                    <td><span className="badge badge-neutral">{m.role}</span></td>
                    <td>
                      {m.role !== 'owner' && (
                        <button
                          type="button"
                          className="btn btn-danger btn-sm"
                          onClick={() => void handleRemoveMember(m.user_id)}
                        >
                          Remove
                        </button>
                      )}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}

        <form className="filter-bar" onSubmit={handleCreateInvite} style={{ marginBottom: 0 }}>
          <input
            id="input-invite-email"
            className="input"
            type="email"
            placeholder="Teammate email (optional lock)"
            value={inviteEmail}
            onChange={(e) => setInviteEmail(e.target.value)}
          />
          <select
            id="select-invite-role"
            className="select"
            value={inviteRole}
            onChange={(e) => setInviteRole(e.target.value as 'admin' | 'member' | 'observer')}
          >
            <option value="observer">observer (view only)</option>
            <option value="member">member (worker)</option>
            <option value="admin">admin (coordinator)</option>
          </select>
          <button id="btn-create-member-invite" type="submit" className="btn btn-primary btn-sm">
            Invite Teammate
          </button>
        </form>

        {lastInvite && (
          <div className="oauth-setup-note" style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 10 }}>
            <code className="mono" style={{ fontSize: 12, wordBreak: 'break-all' }}>
              {lastInvite.join_url.startsWith('http')
                ? lastInvite.join_url
                : `${window.location.origin}${lastInvite.join_url}`}
            </code>
            <button
              type="button"
              className="btn btn-secondary btn-sm"
              onClick={() => {
                const url = lastInvite.join_url.startsWith('http')
                  ? lastInvite.join_url
                  : `${window.location.origin}${lastInvite.join_url}`;
                void navigator.clipboard.writeText(url);
                setNotice('Invite link copied.');
              }}
            >
              Copy Link
            </button>
          </div>
        )}
      </section>

      <section className="panel stack" style={{ gap: 12 }}>
        <h2 className="panel-title" style={{ margin: 0 }}>SaaS Plans (EUR)</h2>
        <div className="stats-row">
          {plans.map((p) => {
            const isCurrent = billing?.plan.code === p.code;
            return (
              <div
                key={p.code}
                className="stat-tile"
                style={{ borderColor: isCurrent ? 'var(--status-verified)' : undefined }}
              >
                <div className="stat-label">{p.display_name}</div>
                <div className="stat-value" style={{ fontSize: 20 }}>{formatPrice(p)}</div>
                <div style={{ fontSize: 12, opacity: 0.8, marginTop: 6 }}>
                  {limitLabel(p.max_seats)} seats · {limitLabel(p.max_projects)} projects · {limitLabel(p.max_agents)} agents
                </div>
                {creds.adminKey && !isCurrent && (
                  <button
                    type="button"
                    className="btn btn-secondary btn-sm"
                    style={{ marginTop: 8 }}
                    onClick={() => void handleAdminPlanChange(p.code)}
                  >
                    Switch (Admin)
                  </button>
                )}
              </div>
            );
          })}
        </div>
        <p className="page-desc" style={{ margin: 0 }}>
          Online Stripe Checkout &amp; self-serve invoices activate once <code className="mono">STRIPE_SECRET_KEY</code> is configured.
        </p>

        <form className="filter-bar" onSubmit={handleSaveProfile} style={{ marginBottom: 0 }}>
          <input
            id="input-billing-email"
            className="input"
            type="email"
            placeholder="Billing email (e.g. billing@company.de)"
            value={billingEmail}
            onChange={(e) => setBillingEmail(e.target.value)}
          />
          <input
            id="input-tax-id"
            className="input mono"
            style={{ maxWidth: 200 }}
            placeholder="EU VAT ID (e.g. DE123456789)"
            value={taxId}
            onChange={(e) => setTaxId(e.target.value)}
          />
          <button id="btn-save-billing-profile" type="submit" className="btn btn-primary btn-sm">
            Save Billing Info
          </button>
        </form>
      </section>
    </div>
  );
}
