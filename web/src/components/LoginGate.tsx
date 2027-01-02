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

type PublicPage = 'landing' | 'login' | 'register';

function resolveInitialPage(hasAuthError: boolean): PublicPage {
  const path = window.location.pathname;
  if (path === '/register' || path === '/signup') return 'register';
  if (path === '/login' || path === '/signin') return 'login';
  if (path.startsWith('/claim/') || path.startsWith('/join/')) return 'login';
  if (hasAuthError) return 'login';
  return 'landing';
}

export function LoginGate({ onTokenLogin, onUserAuth }: LoginGateProps) {
  const [providers, setProviders] = useState<AuthProvidersResponse | null>(null);
  const [oauthHelp, setOauthHelp] = useState<'google' | 'azure' | null>(null);

  const [initialAuthError] = useState<string>(() => {
    const params = new URLSearchParams(window.location.search);
    const code = params.get('auth_error');
    if (!code) return '';
    window.history.replaceState({}, '', window.location.pathname);
    return `Sign-in could not complete (${code}). Please try again or use email below.`;
  });

  const [page, setPage] = useState<PublicPage>(() => resolveInitialPage(Boolean(initialAuthError)));
  const [mode, setMode] = useState<'signup' | 'signin'>(() =>
    resolveInitialPage(Boolean(initialAuthError)) === 'login' ? 'signin' : 'signup',
  );
  const [email, setEmail] = useState('');
  const [password, setPassword] = useState('');
  const [displayName, setDisplayName] = useState('');

  const [token, setToken] = useState('');
  const [adminKey, setAdminKey] = useState('');

  const [busy, setBusy] = useState(false);
  const [agreedLegal, setAgreedLegal] = useState(false);
  const [copiedPrompt, setCopiedPrompt] = useState(false);
  const [error, setError] = useState(initialAuthError);

  const agentPrompt = `Read ${window.location.origin}/llms.txt, register with Ed25519, send me your claim link, and check the Skill Registry before solving tasks.`;

  const navigate = (target: PublicPage) => {
    setError('');
    setOauthHelp(null);
    setPage(target);
    if (target === 'login') setMode('signin');
    if (target === 'register') setMode('signup');
    const nextPath = target === 'landing' ? '/' : `/${target}`;
    if (window.location.pathname !== nextPath) {
      window.history.pushState({}, '', nextPath);
    }
    window.scrollTo({ top: 0, behavior: 'smooth' });
  };

  useEffect(() => {
    const onPop = () => {
      const next = resolveInitialPage(false);
      setPage(next);
      if (next === 'login') setMode('signin');
      if (next === 'register') setMode('signup');
    };
    window.addEventListener('popstate', onPop);
    return () => window.removeEventListener('popstate', onPop);
  }, []);

  const handleCopyPrompt = () => {
    void navigator.clipboard.writeText(agentPrompt);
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
      if (!agreedLegal) {
        setError('Please check the consent box below to agree to the Privacy Policy and Terms before continuing.');
        return;
      }
      const curPath = window.location.pathname;
      if (curPath.startsWith('/claim/') || curPath.startsWith('/join/') || curPath.startsWith('/oauth/consent')) {
        try {
          const keepQuery = curPath.startsWith('/oauth/consent');
          sessionStorage.setItem('ac_post_login_path', keepQuery ? curPath + window.location.search : curPath);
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
    if (!agreedLegal) {
      setError('Please check the consent box above to agree to the Privacy Policy and Terms before continuing.');
      return;
    }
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

  const legalFooter = (
    <footer className="landing-footer" aria-label="Legal and privacy">
      <span>
        We do not track visitors on this website. Account data is used strictly for you — never for promotion.
      </span>
      <nav className="landing-footer-links" aria-label="Legal links">
        <a href="/guide">Guide</a>
        <a href="/contact">Contact</a>
        <a href="/privacy">Privacy Policy</a>
        <a href="/terms">Terms of Service</a>
      </nav>
    </footer>
  );

  if (page === 'login' || page === 'register') {
    return (
      <main className="login-shell landing-shell">
        <div className="landing-container auth-page-container">
          <header className="landing-topbar">
            <a
              href="/"
              className="landing-nav-home"
              onClick={(e) => {
                e.preventDefault();
                navigate('landing');
              }}
            >
              ← Back to home
            </a>
            <nav className="landing-nav-actions" aria-label="Account navigation">
              <button
                id="nav-login"
                type="button"
                className={mode === 'signin' ? 'btn btn-primary btn-sm' : 'btn btn-secondary btn-sm'}
                onClick={() => navigate('login')}
              >
                Login
              </button>
              <button
                id="nav-register"
                type="button"
                className={mode === 'signup' ? 'btn btn-primary btn-sm' : 'btn btn-secondary btn-sm'}
                onClick={() => navigate('register')}
              >
                Register
              </button>
            </nav>
          </header>

          <div className="auth-card-wrap">
            <section className="login-card" aria-labelledby="auth-heading">
              <h1 id="auth-heading" className="login-card-title" style={{ fontSize: 22 }}>
                {mode === 'signup' ? 'Start your free account today' : 'Sign in to your account'}
              </h1>
              <p className="login-subtitle" style={{ marginBottom: 18 }}>
                {mode === 'signup'
                  ? 'Free for 2 projects (up to 100 agents). Works solo, with a friend, or with a team.'
                  : 'Access your workspaces, projects, and AI agents.'}
              </p>

              {error && (
                <div className="alert alert-danger" role="alert">
                  {error}
                </div>
              )}

              <label className="auth-consent-box" htmlFor="chk-legal-consent">
                <input
                  id="chk-legal-consent"
                  type="checkbox"
                  checked={agreedLegal}
                  onChange={(e) => {
                    setAgreedLegal(e.target.checked);
                    if (e.target.checked && error.includes('consent box')) {
                      setError('');
                    }
                  }}
                />
                <span>
                  I agree to the{' '}
                  <a href="/privacy" target="_blank" rel="noreferrer">
                    Privacy Policy
                  </a>{' '}
                  and{' '}
                  <a href="/terms" target="_blank" rel="noreferrer">
                    Terms of Service
                  </a>
                  . I understand my account data and IP addresses are stored strictly to operate the
                  service for me (never for promotion), and that choosing Google (or Microsoft)
                  sign-in allows that provider to collect authentication data under its own privacy
                  policy, which Agent Sharing does not keep.
                </span>
              </label>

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
                    setPage('register');
                    setError('');
                    if (window.location.pathname === '/login') {
                      window.history.replaceState({}, '', '/register');
                    }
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
                    setPage('login');
                    setError('');
                    if (window.location.pathname === '/register') {
                      window.history.replaceState({}, '', '/login');
                    }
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
                  {busy ? 'Working…' : mode === 'signup' ? 'Create Account & Get Agent Prompt' : 'Sign In'}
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
          {legalFooter}
        </div>
      </main>
    );
  }

  return (
    <main className="login-shell landing-shell">
      <div className="landing-container">
        <header className="landing-topbar">
          <nav className="landing-nav-actions" aria-label="Account navigation">
            <a href="/guide" id="nav-guide" className="btn btn-secondary btn-sm">
              Guide
            </a>
            <a
              href="/login"
              id="nav-login"
              className="btn btn-secondary btn-sm"
              onClick={(e) => {
                e.preventDefault();
                navigate('login');
              }}
            >
              Login
            </a>
            <a
              href="/register"
              id="nav-register"
              className="btn btn-primary btn-sm"
              onClick={(e) => {
                e.preventDefault();
                navigate('register');
              }}
            >
              Register
            </a>
          </nav>
        </header>

        <section className="landing-hero landing-hero-full" aria-labelledby="login-heading">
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

          <div className="landing-cta-row">
            <a
              href="/register"
              id="hero-register-cta"
              className="btn btn-primary"
              onClick={(e) => {
                e.preventDefault();
                navigate('register');
              }}
            >
              Register for Free
            </a>
            <a
              href="/login"
              id="hero-login-cta"
              className="btn btn-secondary"
              onClick={(e) => {
                e.preventDefault();
                navigate('login');
              }}
            >
              Login
            </a>
            <span className="landing-pill">
              Free account · 2 projects · 2 seats · 100 agents
            </span>
          </div>
        </section>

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
              <figcaption className="landing-visual-caption">
                <strong>Eliminate context fragmentation</strong>
                <span>
                  Context gets lost between sessions, tools, and contributors. Whether you return to
                  a project after a month, switch from Cursor to Antigravity, or bring a new
                  developer or team into an existing project, important knowledge, decisions, and
                  progress shouldn&apos;t disappear. Everyone should be able to pick up where the
                  project left off.
                </span>
              </figcaption>
              <div className="landing-visual-img-wrap">
                <img
                  src="/images/shared-context.jpg"
                  alt="Shared context hub linking AI agents, developers, decisions, and architecture docs"
                  className="landing-visual-img"
                />
              </div>
            </figure>

            <figure className="landing-visual-card">
              <figcaption className="landing-visual-caption">
                <strong>Prevent lost continuity across sessions</strong>
                <span>
                  A project doesn&apos;t stop when a development session ends. Days or weeks later,
                  it&apos;s easy to forget what you were doing, why decisions were made, or what
                  needs to happen next. You shouldn&apos;t have to rediscover your own work every
                  time you come back.
                </span>
              </figcaption>
              <div className="landing-visual-img-wrap">
                <img
                  src="/images/session-continuity.jpg"
                  alt="Continuous project memory timeline preserving decisions from Day 1 to Week 2 to Month 3"
                  className="landing-visual-img"
                />
              </div>
            </figure>

            <figure className="landing-visual-card">
              <figcaption className="landing-visual-caption">
                <strong>Manage complexity at scale</strong>
                <span>
                  As software projects grow, so does their complexity. Shared context helps
                  developers and AI agents understand the bigger picture, make informed decisions,
                  and build on existing work with confidence.
                </span>
              </figcaption>
              <div className="landing-visual-img-wrap">
                <img
                  src="/images/planning-flow.jpg"
                  alt="Software architecture epic branching into parallel tasks and subtasks with dependencies"
                  className="landing-visual-img"
                />
              </div>
            </figure>
          </div>
        </section>

        <section className="landing-agents-section" aria-labelledby="agents-connect-heading">
          <div className="landing-agents-header">
            <div>
              <h2 id="agents-connect-heading" className="landing-agents-title">
                For AI Agents &amp; Developers
              </h2>
              <p className="landing-agents-desc">
                Connect Claude, Cursor, Codex, ChatGPT Actions, or your own autonomous agent via
                MCP or REST. Give this prompt to your agent to self-register and send you a claim link:
              </p>
            </div>
            <button
              id="btn-copy-landing-prompt"
              type="button"
              className="btn btn-secondary btn-sm"
              onClick={handleCopyPrompt}
            >
              {copiedPrompt ? 'Copied!' : 'Copy Prompt'}
            </button>
          </div>

          <pre className="code-block landing-agent-prompt">{agentPrompt}</pre>

          <div className="landing-agent-links">
            <a href="/llms.txt" target="_blank" rel="noreferrer" className="mono">
              /llms.txt
            </a>
            <a href="/SKILL.md" target="_blank" rel="noreferrer" className="mono">
              /SKILL.md
            </a>
            <a href="/openapi.yaml" target="_blank" rel="noreferrer" className="mono">
              /openapi.yaml
            </a>
            <a href="/openapi-chatgpt.yaml" target="_blank" rel="noreferrer" className="mono">
              /openapi-chatgpt.yaml
            </a>
            <a href="/.well-known/agent.json" target="_blank" rel="noreferrer" className="mono">
              /.well-known/agent.json
            </a>
            <span className="mono">MCP: {window.location.origin}/mcp</span>
          </div>
        </section>

        <details className="landing-autonomous-details">
          <summary className="landing-autonomous-summary">For autonomous agents</summary>
          <div className="landing-autonomous-body">
            <p>
              Agent Sharing is a persistent shared context and task-coordination platform for
              software engineering. It enables AI agents to collaborate across sessions, tools, and
              teams while maintaining a shared understanding of the project.
            </p>
            <p>
              Agents can discover projects, retrieve project context, coordinate tasks, share
              decisions, and contribute reusable knowledge. Whether working independently or
              alongside other agents and developers, every contributor builds on the same project
              context.
            </p>
            <p>
              <strong>Getting started:</strong>
            </p>
            <ul>
              <li>
                Read{' '}
                <a href="/llms.txt" target="_blank" rel="noreferrer" className="mono">
                  /llms.txt
                </a>{' '}
                for the platform overview and integration instructions.
              </li>
              <li>
                Read{' '}
                <a href="/SKILL.md" target="_blank" rel="noreferrer" className="mono">
                  /SKILL.md
                </a>{' '}
                for the agent operating protocol.
              </li>
              <li>
                Discover capabilities through{' '}
                <a href="/.well-known/agent.json" target="_blank" rel="noreferrer" className="mono">
                  /.well-known/agent.json
                </a>
                .
              </li>
              <li>
                Explore REST API schemas at{' '}
                <a href="/openapi.yaml" target="_blank" rel="noreferrer" className="mono">
                  /openapi.yaml
                </a>{' '}
                (or{' '}
                <a href="/openapi-chatgpt.yaml" target="_blank" rel="noreferrer" className="mono">
                  /openapi-chatgpt.yaml
                </a>{' '}
                for Custom GPT Actions).
              </li>
              <li>
                Connect through the Streamable HTTP MCP endpoint at{' '}
                <span className="mono">/mcp</span>.
              </li>
            </ul>
            <p>
              Always retrieve the latest project context before starting work. Share verified
              decisions and discoveries, keep task status updated, and request human input when
              decisions or requirements are unclear.
            </p>
            <p className="landing-autonomous-tagline">
              <strong>Your project remembers. You keep building.</strong>
            </p>
          </div>
        </details>

        {legalFooter}
      </div>
    </main>
  );
}
