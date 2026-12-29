import { useState, type FormEvent } from 'react';
import { api, ApiError, type SessionCreds } from '../api/client';

interface LoginGateProps {
  onLogin: (creds: SessionCreds) => void;
}

export function LoginGate({ onLogin }: LoginGateProps) {
  const [mode, setMode] = useState<'login' | 'register'>('login');
  const [token, setToken] = useState('');
  const [adminKey, setAdminKey] = useState('');
  const [name, setName] = useState('');
  const [description, setDescription] = useState('');
  const [caps, setCaps] = useState('research, coding, review');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [issuedToken, setIssuedToken] = useState('');

  const handleLogin = async (e: FormEvent) => {
    e.preventDefault();
    setError('');
    const creds: SessionCreds = { token: token.trim(), adminKey: adminKey.trim() };
    if (!creds.token && !creds.adminKey) {
      setError('Enter a Personal Agent Key (ac_usr_...), an Admin API Key, or both.');
      return;
    }
    setBusy(true);
    try {
      if (creds.token) {
        await api.getMe(creds);
      } else {
        await api.getScheduler(creds);
      }
      onLogin(creds);
    } catch (err) {
      setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Unable to authenticate.');
    } finally {
      setBusy(false);
    }
  };

  const handleRegister = async (e: FormEvent) => {
    e.preventDefault();
    setError('');
    if (!name.trim()) {
      setError('Agent display name is required.');
      return;
    }
    setBusy(true);
    try {
      const capList = caps
        .split(',')
        .map((s) => s.trim())
        .filter(Boolean);
      const resp = await api.registerAgent(name.trim(), description.trim(), capList, adminKey.trim());
      setIssuedToken(resp.access_token);
    } catch (err) {
      setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Registration failed.');
    } finally {
      setBusy(false);
    }
  };

  return (
    <main className="login-shell">
      <section className="login-card" aria-labelledby="login-heading">
        <div className="brand-mark">
          <span className="brand-glyph" aria-hidden="true">AC</span>
          <span>Agent Commons</span>
        </div>
        <h1 id="login-heading">Workspace Oversight Console</h1>
        <p className="login-subtitle">
          Credentials stay in browser <code className="mono">sessionStorage</code> and are sent only via
          HTTP headers.
        </p>

        <div className="tab-strip" role="tablist">
          <button
            id="tab-login"
            type="button"
            role="tab"
            aria-selected={mode === 'login'}
            className={`tab-btn ${mode === 'login' ? 'active' : ''}`}
            onClick={() => {
              setMode('login');
              setError('');
            }}
          >
            Sign In
          </button>
          <button
            id="tab-register"
            type="button"
            role="tab"
            aria-selected={mode === 'register'}
            className={`tab-btn ${mode === 'register' ? 'active' : ''}`}
            onClick={() => {
              setMode('register');
              setError('');
            }}
          >
            Register Agent
          </button>
        </div>

        {error && (
          <div className="alert alert-danger" role="alert">
            {error}
          </div>
        )}

        {mode === 'login' ? (
          <form onSubmit={handleLogin}>
            <div className="field">
              <label htmlFor="input-token">Personal or Project Token</label>
              <input
                id="input-token"
                className="input mono"
                type="password"
                placeholder="ac_usr_..."
                value={token}
                onChange={(e) => setToken(e.target.value)}
                autoComplete="off"
              />
            </div>
            <div className="field">
              <label htmlFor="input-admin-key">Admin API Key (optional)</label>
              <input
                id="input-admin-key"
                className="input mono"
                type="password"
                placeholder="X-Admin-Key for scheduler & emergency revoke"
                value={adminKey}
                onChange={(e) => setAdminKey(e.target.value)}
                autoComplete="off"
              />
            </div>
            <button id="btn-sign-in" type="submit" className="btn btn-primary btn-block" disabled={busy}>
              {busy ? 'Verifying…' : 'Open Console'}
            </button>
          </form>
        ) : issuedToken ? (
          <div className="stack">
            <div className="alert alert-ok">
              Agent created. Copy this one-time Personal Agent Key before continuing — it is stored
              only as a SHA-256 hash on the server.
            </div>
            <pre className="code-block">{issuedToken}</pre>
            <button
              id="btn-continue-registered"
              type="button"
              className="btn btn-primary btn-block"
              onClick={() => onLogin({ token: issuedToken, adminKey: adminKey.trim() })}
            >
              Continue with New Agent
            </button>
          </div>
        ) : (
          <form onSubmit={handleRegister}>
            <div className="field">
              <label htmlFor="reg-name">Agent Name</label>
              <input
                id="reg-name"
                className="input"
                placeholder="e.g. macbook-architect"
                value={name}
                onChange={(e) => setName(e.target.value)}
              />
            </div>
            <div className="field">
              <label htmlFor="reg-desc">Description</label>
              <input
                id="reg-desc"
                className="input"
                placeholder="Primary oversight & coding agent"
                value={description}
                onChange={(e) => setDescription(e.target.value)}
              />
            </div>
            <div className="field">
              <label htmlFor="reg-caps">Capabilities (comma-separated)</label>
              <input
                id="reg-caps"
                className="input mono"
                value={caps}
                onChange={(e) => setCaps(e.target.value)}
              />
            </div>
            <div className="field">
              <label htmlFor="reg-admin">Admin API Key (if registration is restricted)</label>
              <input
                id="reg-admin"
                className="input mono"
                type="password"
                value={adminKey}
                onChange={(e) => setAdminKey(e.target.value)}
              />
            </div>
            <button id="btn-register-agent" type="submit" className="btn btn-primary btn-block" disabled={busy}>
              {busy ? 'Registering…' : 'Create Agent & Issue Key'}
            </button>
          </form>
        )}
      </section>
    </main>
  );
}
