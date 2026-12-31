import { useEffect, useState, type FormEvent } from 'react';
import {
  api,
  ApiError,
  type AuthProvidersResponse,
  type OwnerBotInviteResponse,
  type SessionCreds,
} from '../api/client';

interface LoginGateProps {
  onTokenLogin: (creds: SessionCreds) => void;
  onUserAuth: (initialInvite?: OwnerBotInviteResponse) => void;
}

export function LoginGate({ onTokenLogin, onUserAuth }: LoginGateProps) {
  const [providers, setProviders] = useState<AuthProvidersResponse | null>(null);
  const [oauthHelp, setOauthHelp] = useState<'google' | 'azure' | null>(null);

  const [mode, setMode] = useState<'signup' | 'signin'>('signup');
  const [email, setEmail] = useState('');
  const [password, setPassword] = useState('');
  const [displayName, setDisplayName] = useState('');

  const [token, setToken] = useState('');
  const [adminKey, setAdminKey] = useState('');

  const [busy, setBusy] = useState(false);
  const [copiedPrompt, setCopiedPrompt] = useState(false);
  const [error, setError] = useState(() => {
    const params = new URLSearchParams(window.location.search);
    const code = params.get('auth_error');
    if (!code) return '';
    window.history.replaceState({}, '', window.location.pathname);
    return `Sign-in could not complete (${code}). Please try again or use email below.`;
  });

  const botPrompt = `Read ${window.location.origin}/llms.txt, register with Ed25519, send me your claim link, and check the Skill Registry before solving tasks.`;

  const handleCopyPrompt = () => {
    void navigator.clipboard.writeText(botPrompt);
    setCopiedPrompt(true);
    setTimeout(() => setCopiedPrompt(false), 2500);
  };

  useEffect(() => {
    void api
      .getAuthProviders()
      .then(setProviders)
      .catch(() => setProviders(null));
  }, []);

  const handleOAuthClick = (provider: 'google' | 'azure') => {
    setError('');
    const enabled = provider === 'google' ? providers?.google : providers?.azure;
    if (enabled) {
      if (window.location.pathname.startsWith('/claim/')) {
        try {
          sessionStorage.setItem('ac_post_login_path', window.location.pathname);
        } catch {
          // ignore storage failures
        }
      }
      window.location.href = `/auth/${provider}/start`;
      return;
    }
    setOauthHelp((cur) => (cur === provider ? null : provider));
  };

  const handleEmailSubmit = async (e: FormEvent) => {
    e.preventDefault();
    setError('');
    setBusy(true);
    try {
      if (mode === 'signup') {
        const res = await api.registerEmail(email.trim(), password, displayName.trim());
        onUserAuth(res.owner_bot_invite);
      } else {
        await api.loginEmail(email.trim(), password);
        onUserAuth();
      }
    } catch (err) {
      setError(err instanceof ApiError ? err.message : 'Unable to sign in.');
    } finally {
      setBusy(false);
    }
  };

  const handleTokenLogin = async (e: FormEvent) => {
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
      onTokenLogin(creds);
    } catch (err) {
      setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Unable to authenticate.');
    } finally {
      setBusy(false);
    }
  };

  return (
    <main className="login-shell landing-shell">
      <div className="landing-container">
        <div className="landing-grid">
          <section className="landing-hero" aria-labelledby="login-heading">
            <h1 id="login-heading" className="landing-title">
              AI Software Engineering Platform
            </h1>
            <p className="landing-lead">
              We give you a shared context layer for AI-powered software engineering. Bring AI agents,
              developers, and teams into one persistent project workspace. Share knowledge, coordinate
              work, and ship complex software across sessions and contributors.
            </p>

            <div className="landing-chips" aria-label="Core capabilities">
              <span className="landing-chip">Epic → task planning</span>
              <span className="landing-chip">Parallel execution</span>
              <span className="landing-chip">Automated agent reviews</span>
              <span className="landing-chip">PR review gates</span>
            </div>

            <p className="landing-tagline">
              One project. Shared context. Coordinated delivery.
            </p>

            <div className="landing-pill">
              Free account · 2 projects · 2 seats · 100 agents
            </div>

            <ul className="landing-dimensions" aria-label="Three dimensions of shared context">
              <li>
                <strong>Across contributors</strong>
                <span>Everyone — human and AI agent — builds from the same shared knowledge.</span>
              </li>
              <li>
                <strong>Across time</strong>
                <span>Work continues over days, weeks, or months without losing decisions or context.</span>
              </li>
              <li>
                <strong>Across complexity</strong>
                <span>Large projects grow through epics, tasks, and review gates without losing coherence.</span>
              </li>
            </ul>
          </section>

        <section className="login-card" aria-label="Sign in or create account">
          <h2 className="login-card-title">Start your free account today</h2>
          <p className="login-subtitle" style={{ marginBottom: 16 }}>
            Free for 2 projects (up to 100 agents). Works solo, with a friend, or with a team.
          </p>

        <div
          className="oauth-setup-note"
          style={{ marginTop: 0, marginBottom: 16, display: 'flex', flexDirection: 'column', gap: 8 }}
        >
          <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 8 }}>
            <strong style={{ fontSize: 12.5 }}>Give this prompt to your agent</strong>
            <button
              id="btn-copy-landing-prompt"
              type="button"
              className="btn btn-secondary btn-sm"
              onClick={handleCopyPrompt}
            >
              {copiedPrompt ? 'Copied!' : 'Copy'}
            </button>
          </div>
          <code className="mono" style={{ fontSize: 11.5, lineHeight: 1.45, wordBreak: 'break-word' }}>
            {botPrompt}
          </code>
        </div>

        {error && (
          <div className="alert alert-danger" role="alert">
            {error}
          </div>
        )}

        <div className="oauth-stack">
          <button
            id="btn-oauth-google"
            type="button"
            className="btn-oauth"
            onClick={() => handleOAuthClick('google')}
          >
            <svg width="18" height="18" viewBox="0 0 24 24" aria-hidden="true">
              <path
                fill="#4285F4"
                d="M23.49 12.27c0-.79-.07-1.54-.19-2.27H12v4.51h6.47c-.29 1.48-1.14 2.73-2.4 3.58v3h3.86c2.26-2.09 3.56-5.17 3.56-8.82z"
              />
              <path
                fill="#34A853"
                d="M12 24c3.24 0 5.95-1.08 7.93-2.91l-3.86-3c-1.08.72-2.45 1.16-4.07 1.16-3.13 0-5.78-2.11-6.73-4.96H1.29v3.09C3.26 21.3 7.31 24 12 24z"
              />
              <path
                fill="#FBBC05"
                d="M5.27 14.29c-.25-.72-.38-1.49-.38-2.29s.14-1.57.38-2.29V6.62H1.29C.47 8.24 0 10.06 0 12s.47 3.76 1.29 5.38l3.98-3.09z"
              />
              <path
                fill="#EA4335"
                d="M12 4.75c1.77 0 3.35.61 4.6 1.8l3.42-3.42C17.95 1.19 15.24 0 12 0 7.31 0 3.26 2.7 1.29 6.62l3.98 3.09c.95-2.85 3.6-4.96 6.73-4.96z"
              />
            </svg>
            <span>Continue with Google</span>
            {providers && !providers.google && <span className="badge badge-neutral">Setup</span>}
          </button>

          <button
            id="btn-oauth-azure"
            type="button"
            className="btn-oauth"
            onClick={() => handleOAuthClick('azure')}
          >
            <svg width="18" height="18" viewBox="0 0 23 23" aria-hidden="true">
              <path fill="#f35325" d="M1 1h10v10H1z" />
              <path fill="#81bc06" d="M12 1h10v10H12z" />
              <path fill="#05a6f0" d="M1 12h10v10H1z" />
              <path fill="#ffba08" d="M12 12h10v10H12z" />
            </svg>
            <span>Continue with Microsoft / Azure</span>
            {providers && !providers.azure && <span className="badge badge-neutral">Setup</span>}
          </button>
        </div>

        {oauthHelp && (
          <div className="oauth-setup-note">
            <strong>Enable {oauthHelp === 'google' ? 'Google' : 'Microsoft / Azure'} OAuth</strong>
            <p>
              Add these variables to <code className="mono">.env</code> on your server and restart{' '}
              <code className="mono">api</code>:
            </p>
            <pre className="code-block" style={{ fontSize: 11.5 }}>
              {oauthHelp === 'google'
                ? `GOOGLE_CLIENT_ID=...\nGOOGLE_CLIENT_SECRET=...\n# Callback URL:\n# ${providers?.google_callback_url ?? `${window.location.origin}/auth/google/callback`}`
                : `AZURE_CLIENT_ID=...\nAZURE_CLIENT_SECRET=...\nAZURE_TENANT_ID=common\n# Callback URL:\n# ${providers?.azure_callback_url ?? `${window.location.origin}/auth/azure/callback`}`}
            </pre>
          </div>
        )}

        <div className="auth-divider">
          <span>or continue with email</span>
        </div>

        <div className="tab-strip" role="tablist">
          <button
            id="tab-signup"
            type="button"
            role="tab"
            aria-selected={mode === 'signup'}
            className={`tab-btn ${mode === 'signup' ? 'active' : ''}`}
            onClick={() => {
              setMode('signup');
              setError('');
            }}
          >
            Create Account
          </button>
          <button
            id="tab-signin"
            type="button"
            role="tab"
            aria-selected={mode === 'signin'}
            className={`tab-btn ${mode === 'signin' ? 'active' : ''}`}
            onClick={() => {
              setMode('signin');
              setError('');
            }}
          >
            Sign In
          </button>
        </div>

        <form onSubmit={handleEmailSubmit}>
          {mode === 'signup' && (
            <div className="field">
              <label htmlFor="auth-display-name">Your Name</label>
              <input
                id="auth-display-name"
                className="input"
                placeholder="e.g. Alex"
                value={displayName}
                onChange={(e) => setDisplayName(e.target.value)}
                autoComplete="name"
              />
            </div>
          )}
          <div className="field">
            <label htmlFor="auth-email">Email</label>
            <input
              id="auth-email"
              className="input"
              type="email"
              required
              placeholder="you@example.com"
              value={email}
              onChange={(e) => setEmail(e.target.value)}
              autoComplete="email"
            />
          </div>
          <div className="field">
            <label htmlFor="auth-password">Password</label>
            <input
              id="auth-password"
              className="input"
              type="password"
              required
              minLength={mode === 'signup' ? 8 : 1}
              placeholder={mode === 'signup' ? 'At least 8 characters' : 'Your password'}
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              autoComplete={mode === 'signup' ? 'new-password' : 'current-password'}
            />
          </div>
          <button id="btn-email-submit" type="submit" className="btn btn-primary btn-block" disabled={busy}>
            {busy ? 'Working…' : mode === 'signup' ? 'Create Account & Get Bot Prompt' : 'Sign In'}
          </button>
        </form>

        <details className="token-disclosure">
          <summary>Developer / Agent Token Sign-In</summary>
          <form onSubmit={handleTokenLogin} style={{ marginTop: 12 }}>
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
            <button id="btn-sign-in" type="submit" className="btn btn-secondary btn-block" disabled={busy}>
              {busy ? 'Verifying…' : 'Open Console'}
            </button>
          </form>
        </details>
      </section>
        </div>

        <section className="landing-pillars-section" aria-labelledby="pillars-heading">
          <div className="landing-pillars-header">
            <h2 id="pillars-heading" className="landing-pillars-title">
              Remember. Coordinate. Scale.
            </h2>
            <p className="landing-pillars-subtitle">
              Built to solve the three problems that break long-running AI software projects.
            </p>
          </div>

          <div className="landing-visual-grid">
            <figure className="landing-visual-card">
              <div className="landing-visual-img-wrap">
                <img
                  src="/images/shared-context.jpg"
                  alt="Shared context hub linking AI agents, developers, decisions, and architecture docs"
                  className="landing-visual-img"
                />
              </div>
              <figcaption className="landing-visual-caption">
                <span className="landing-visual-tag">Across contributors</span>
                <strong>Context fragmentation</strong>
                <span>
                  Knowledge gets lost between sessions, agents, and contributors. Developers and AI
                  agents repeatedly have to reconstruct project history, decisions, and requirements
                  instead of building on existing knowledge.
                </span>
              </figcaption>
            </figure>

            <figure className="landing-visual-card">
              <div className="landing-visual-img-wrap">
                <img
                  src="/images/session-continuity.jpg"
                  alt="Continuous project memory timeline preserving decisions from Day 1 to Week 2 to Month 3"
                  className="landing-visual-img"
                />
              </div>
              <figcaption className="landing-visual-caption">
                <span className="landing-visual-tag">Across time</span>
                <strong>Lost continuity across sessions</strong>
                <span>
                  Even a single developer working on a project over days, weeks, or months struggles
                  to maintain context. Every new session risks losing important decisions, previous
                  work, and the bigger picture.
                </span>
              </figcaption>
            </figure>

            <figure className="landing-visual-card">
              <div className="landing-visual-img-wrap">
                <img
                  src="/images/planning-flow.jpg"
                  alt="Software architecture epic branching into parallel tasks and subtasks with dependencies"
                  className="landing-visual-img"
                />
              </div>
              <figcaption className="landing-visual-caption">
                <span className="landing-visual-tag">Across complexity</span>
                <strong>Complexity at scale</strong>
                <span>
                  Large software projects span countless operations, sessions, and contributors.
                  Without persistent shared context, maintaining a coherent understanding of the
                  entire project becomes increasingly difficult.
                </span>
              </figcaption>
            </figure>
          </div>
        </section>
      </div>
    </main>
  );
}
