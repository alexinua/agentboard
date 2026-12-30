import { useState } from 'react';
import { ApiError, billingApi, type SessionCreds } from '../api/client';

interface JoinWorkspacePageProps {
  code: string;
  creds: SessionCreds;
  userEmail: string;
  onDone: () => void;
  onLogout: () => void;
}

export function JoinWorkspacePage({ code, creds, userEmail, onDone, onLogout }: JoinWorkspacePageProps) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [joinedRole, setJoinedRole] = useState('');

  const handleJoin = async () => {
    setBusy(true);
    setError('');
    try {
      const res = await billingApi.acceptMemberInvite(creds, code);
      setJoinedRole(res.role);
    } catch (err) {
      setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Could not accept invite.');
    } finally {
      setBusy(false);
    }
  };

  return (
    <main className="login-shell">
      <section className="login-card">
        <div className="brand-mark">
          <span className="brand-glyph" aria-hidden="true">AS</span>
          <span>Agent Sharing</span>
        </div>
        <h1>Join Team Workspace</h1>
        <p className="login-subtitle">
          Signed in as <strong className="mono">{userEmail}</strong>. Invite code:{' '}
          <code className="mono">{code}</code>
        </p>

        {error && <div className="alert alert-danger">{error}</div>}
        {joinedRole ? (
          <div className="stack">
            <div className="alert alert-ok">
              Joined workspace with role <strong>{joinedRole}</strong>!
            </div>
            <button type="button" className="btn btn-primary btn-block" onClick={onDone}>
              Open Dashboard
            </button>
          </div>
        ) : (
          <div className="stack">
            <button
              id="btn-accept-member-invite"
              type="button"
              className="btn btn-primary btn-block"
              disabled={busy}
              onClick={() => void handleJoin()}
            >
              {busy ? 'Joining…' : 'Accept Invite & Join Workspace'}
            </button>
            <button type="button" className="btn btn-secondary btn-block" onClick={onLogout}>
              Switch Account
            </button>
          </div>
        )}
      </section>
    </main>
  );
}
