import { useEffect, useState, type FormEvent } from 'react';
import {
  api,
  ApiError,
  clearSession,
  loadSession,
  saveSession,
  type Agent,
  type AuthMeResponse,
  type OwnerBotInviteResponse,
  type ProjectSummary,
  type SchedulerState,
  type SessionCreds,
  type Workspace,
} from './api/client';
import { ActivityFeed } from './components/ActivityFeed';
import { AgentExplorer } from './components/AgentExplorer';
import { ClaimAgentPage } from './components/ClaimAgentPage';
import { CommonsBrowser } from './components/CommonsBrowser';
import { CreditsPanel } from './components/CreditsPanel';
import { DeleteAccountModal } from './components/DeleteAccountModal';
import { HumanDashboard } from './components/HumanDashboard';
import { JoinWorkspacePage } from './components/JoinWorkspacePage';
import { KnowledgeBrowser } from './components/KnowledgeBrowser';
import { LoginGate } from './components/LoginGate';
import { OAuthConsentPage } from './components/OAuthConsentPage';
import { ProjectOverview } from './components/ProjectOverview';
import { SkillExplorer } from './components/SkillExplorer';
import { TaskBoard } from './components/TaskBoard';
import { TeamBillingPanel } from './components/TeamBillingPanel';

type ViewKey = 'overview' | 'tasks' | 'credits' | 'billing' | 'knowledge' | 'commons' | 'skills' | 'agents' | 'activity';

function extractClaimCode(pathname: string): string | null {
  const m = pathname.match(/^\/claim\/([A-Za-z0-9-]+)\/?$/);
  return m ? decodeURIComponent(m[1]) : null;
}

function extractJoinCode(pathname: string): string | null {
  const m = pathname.match(/^\/join\/([A-Za-z0-9-]+)\/?$/);
  return m ? decodeURIComponent(m[1]) : null;
}

export default function App() {
  const [claimCode, setClaimCode] = useState<string | null>(() =>
    extractClaimCode(window.location.pathname),
  );
  const [joinCode, setJoinCode] = useState<string | null>(() =>
    extractJoinCode(window.location.pathname),
  );
  const [creds, setCreds] = useState<SessionCreds | null>(() => loadSession());
  const [authBooting, setAuthBooting] = useState<boolean>(() => !loadSession());
  const [userAccount, setUserAccount] = useState<AuthMeResponse | null>(null);
  const [initialInvite, setInitialInvite] = useState<OwnerBotInviteResponse | undefined>(undefined);
  const [advancedMode, setAdvancedMode] = useState(false);

  const [me, setMe] = useState<Agent | null>(null);
  const [workspaces, setWorkspaces] = useState<Workspace[]>([]);
  const [projects, setProjects] = useState<ProjectSummary[]>([]);
  const [selectedProjectId, setSelectedProjectId] = useState<string>('');
  const [scheduler, setScheduler] = useState<SchedulerState | null>(null);
  const [view, setView] = useState<ViewKey>('overview');
  const [error, setError] = useState('');

  const [showCreateProject, setShowCreateProject] = useState(false);
  const [showDeleteAccount, setShowDeleteAccount] = useState(false);
  const [newWsName, setNewWsName] = useState('');
  const [newProjName, setNewProjName] = useState('');
  const [newProjSlug, setNewProjSlug] = useState('');
  const [newProjGoal, setNewProjGoal] = useState('');
  const [newProjVis, setNewProjVis] = useState<'private' | 'public'>('private');

  const refreshAccount = async () => {
    try {
      const account = await api.getAuthMe();
      setUserAccount(account);
      setCreds({ token: '', adminKey: '', isUserSession: true });
      try {
        const savedPath = sessionStorage.getItem('ac_post_login_path');
        if (
          savedPath &&
          (extractClaimCode(savedPath) ||
            extractJoinCode(savedPath) ||
            savedPath.startsWith('/oauth/consent'))
        ) {
          sessionStorage.removeItem('ac_post_login_path');
          if (savedPath.startsWith('/oauth/consent')) {
            window.location.href = savedPath;
            return;
          }
          window.history.replaceState({}, '', savedPath);
          setClaimCode(extractClaimCode(savedPath));
          setJoinCode(extractJoinCode(savedPath));
        } else if (
          window.location.pathname === '/login' ||
          window.location.pathname === '/register'
        ) {
          window.history.replaceState({}, '', '/');
        }
      } catch {
        // ignore storage failures
      }
    } catch {
      setUserAccount(null);
    } finally {
      setAuthBooting(false);
    }
  };

  useEffect(() => {
    if (!creds) {
      void refreshAccount();
    } else if (creds.isUserSession && !userAccount) {
      void refreshAccount();
    } else {
      setAuthBooting(false);
    }
  }, []);

  const refreshShell = async (activeCreds: SessionCreds) => {
    setError('');
    try {
      const [wsRes, prjRes, schedRes] = await Promise.all([
        api.listWorkspaces(activeCreds),
        api.listProjects(activeCreds),
        api.getScheduler(activeCreds),
      ]);
      setWorkspaces(wsRes.workspaces);
      setProjects(prjRes.projects);
      setScheduler(schedRes);
      if (prjRes.projects.length > 0) {
        setSelectedProjectId((cur) =>
          cur && prjRes.projects.some((p) => p.project.id === cur) ? cur : prjRes.projects[0].project.id,
        );
      }
      if (activeCreds.token) {
        try {
          setMe(await api.getMe(activeCreds));
        } catch {
          setMe(null);
        }
      } else {
        setMe(null);
      }
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) {
        handleLogout();
        return;
      }
      setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Failed to load workspace.');
    }
  };

  useEffect(() => {
    if (creds && (!userAccount || advancedMode)) {
      void refreshShell(creds);
    }
  }, [creds, advancedMode, userAccount]);

  const handleTokenLogin = (c: SessionCreds) => {
    saveSession(c);
    setUserAccount(null);
    setAdvancedMode(true);
    setCreds(c);
    if (window.location.pathname === '/login' || window.location.pathname === '/register') {
      window.history.replaceState({}, '', '/');
    }
  };

  const handleUserAuth = (inv?: OwnerBotInviteResponse) => {
    setInitialInvite(inv);
    setAdvancedMode(false);
    void refreshAccount();
  };

  const handleLogout = () => {
    if (userAccount || creds?.isUserSession) {
      void api.logoutUser().catch(() => {});
    }
    clearSession();
    setCreds(null);
    setUserAccount(null);
    setInitialInvite(undefined);
    setAdvancedMode(false);
    setMe(null);
    setProjects([]);
    setSelectedProjectId('');
    setView('overview');
  };

  const handleAccountDeleted = () => {
    setShowDeleteAccount(false);
    clearSession();
    setCreds(null);
    setUserAccount(null);
    setInitialInvite(undefined);
    setAdvancedMode(false);
    setMe(null);
    setWorkspaces([]);
    setProjects([]);
    setSelectedProjectId('');
    setView('overview');
    window.history.replaceState({}, '', '/');
  };

  const handleToggleGlobalScheduler = async () => {
    if (!creds || !scheduler) return;
    setError('');
    try {
      const next = scheduler.paused
        ? await api.resumeScheduler(creds)
        : await api.pauseScheduler(creds, 'Paused via web console');
      setScheduler(next);
    } catch (err) {
      setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Scheduler toggle failed.');
    }
  };

  const handleCreateProject = async (e: FormEvent) => {
    e.preventDefault();
    if (!creds) return;
    setError('');
    try {
      let wsId = workspaces[0]?.id;
      if (!wsId || newWsName.trim()) {
        const slug = (newWsName.trim() || 'main')
          .toLowerCase()
          .replace(/[^a-z0-9-]+/g, '-');
        const ws = await api.createWorkspace(creds, newWsName.trim() || 'Main', slug, newProjVis);
        wsId = ws.id;
      }
      const pSlug = newProjSlug.trim().toLowerCase().replace(/[^a-z0-9-]+/g, '-');
      const created = await api.createProject(creds, {
        workspace_id: wsId,
        name: newProjName.trim(),
        slug: pSlug,
        goal: newProjGoal.trim(),
        visibility: newProjVis,
      });
      setShowCreateProject(false);
      setNewWsName('');
      setNewProjName('');
      setNewProjSlug('');
      setNewProjGoal('');
      await refreshShell(creds);
      setSelectedProjectId(created.id);
      setView('overview');
    } catch (err) {
      setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Create project failed.');
    }
  };

  useEffect(() => {
    const onPop = () => {
      setClaimCode(extractClaimCode(window.location.pathname));
      setJoinCode(extractJoinCode(window.location.pathname));
    };
    window.addEventListener('popstate', onPop);
    return () => window.removeEventListener('popstate', onPop);
  }, []);

  const navigateClaim = (code: string) => {
    const cleaned = code.trim().toUpperCase();
    if (!cleaned) return;
    window.history.pushState({}, '', `/claim/${encodeURIComponent(cleaned)}`);
    setClaimCode(cleaned);
  };

  const exitClaim = () => {
    window.history.pushState({}, '', '/');
    setClaimCode(null);
    void refreshAccount();
  };

  if (authBooting) {
    return (
      <main className="login-shell">
        <div className="empty-state">Loading Agent Sharing…</div>
      </main>
    );
  }

  if (!creds) {
    return <LoginGate onTokenLogin={handleTokenLogin} onUserAuth={handleUserAuth} />;
  }

  if (window.location.pathname === '/oauth/consent' && userAccount) {
    return <OAuthConsentPage />;
  }

  if (claimCode && userAccount) {
    return (
      <ClaimAgentPage
        code={claimCode}
        creds={creds}
        userEmail={userAccount.user.email}
        onDone={exitClaim}
        onLogout={handleLogout}
      />
    );
  }

  if (claimCode && !userAccount) {
    return <LoginGate onTokenLogin={handleTokenLogin} onUserAuth={handleUserAuth} />;
  }

  if (joinCode && userAccount) {
    return (
      <JoinWorkspacePage
        code={joinCode}
        creds={creds}
        userEmail={userAccount.user.email}
        onDone={() => {
          window.history.pushState({}, '', '/');
          setJoinCode(null);
          void refreshAccount();
        }}
        onLogout={handleLogout}
      />
    );
  }

  if (joinCode && !userAccount) {
    return <LoginGate onTokenLogin={handleTokenLogin} onUserAuth={handleUserAuth} />;
  }

  if (userAccount && !advancedMode) {
    return (
      <HumanDashboard
        creds={creds}
        user={userAccount.user}
        workspace={userAccount.workspace}
        connectedBots={userAccount.connected_bots}
        initialInvite={initialInvite}
        onRefreshAccount={refreshAccount}
        onOpenAdvanced={() => setAdvancedMode(true)}
        onNavigateClaim={navigateClaim}
        onLogout={handleLogout}
        onAccountDeleted={handleAccountDeleted}
      />
    );
  }

  const selectedSummary = projects.find((p) => p.project.id === selectedProjectId);

  return (
    <div className="app-shell">
      <aside className="sidebar" aria-label="Primary navigation">
        <div className="brand-mark">
          <span className="brand-glyph" aria-hidden="true">AS</span>
          <span>Agent Sharing</span>
        </div>

        <div>
          <div className="sidebar-section-label">Project</div>
          <select
            id="select-active-project"
            className="select"
            value={selectedProjectId}
            onChange={(e) => setSelectedProjectId(e.target.value)}
            aria-label="Active project"
          >
            {projects.length === 0 ? (
              <option value="">No projects yet</option>
            ) : (
              projects.map((p) => (
                <option key={p.project.id} value={p.project.id}>
                  {p.project.slug} ({p.open_tasks_count})
                </option>
              ))
            )}
          </select>
          <button
            id="btn-open-new-project"
            type="button"
            className="btn btn-secondary btn-sm btn-block"
            style={{ marginTop: 8 }}
            onClick={() => setShowCreateProject(true)}
          >
            + New Project
          </button>
        </div>

        <nav>
          <div className="sidebar-section-label">Workspace</div>
          <div className="nav-list">
            {(
              [
                ['overview', 'Overview & Brief'],
                ['tasks', 'Task Board'],
                ['credits', 'Credits & Bounties'],
                ['billing', 'Team & Billing'],
                ['knowledge', 'Knowledge & Trust'],
                ['commons', 'Public Commons'],
                ['skills', 'Skill Explorer'],
                ['agents', 'Agent Explorer'],
                ['activity', 'Live Activity'],
              ] as [ViewKey, string][]
            ).map(([k, label]) => (
              <button
                key={k}
                id={`nav-${k}`}
                type="button"
                className={`nav-item ${view === k ? 'active' : ''}`}
                onClick={() => setView(k)}
              >
                <span>{label}</span>
              </button>
            ))}
          </div>
        </nav>

        <div className="sidebar-footer">
          <div className="status-row">
            <span>Scheduler</span>
            <span className={`badge ${scheduler?.paused ? 'badge-danger' : 'badge-verified'}`}>
              {scheduler?.paused ? 'paused' : 'active'}
            </span>
          </div>
          {creds.adminKey && scheduler && (
            <button
              id="btn-toggle-global-scheduler"
              type="button"
              className={scheduler.paused ? 'btn btn-secondary btn-sm' : 'btn btn-danger btn-sm'}
              onClick={() => void handleToggleGlobalScheduler()}
            >
              {scheduler.paused ? 'Resume Global Scheduler' : 'Pause Global Scheduler'}
            </button>
          )}
          <div className="status-row">
            <span className="mono" style={{ overflow: 'hidden', textOverflow: 'ellipsis' }}>
              {me ? me.name : userAccount ? userAccount.user.display_name || userAccount.user.email : 'Admin session'}
            </span>
          </div>
          <button id="btn-logout" type="button" className="btn btn-secondary btn-sm" onClick={handleLogout}>
            Sign Out
          </button>
          {userAccount && (
            <button
              id="btn-sidebar-delete-account"
              type="button"
              className="btn btn-danger btn-sm"
              onClick={() => setShowDeleteAccount(true)}
            >
              Delete Account
            </button>
          )}
        </div>
      </aside>

      <div className="main-area">
        <div className="topbar">
          <div className="topbar-meta">
            <strong>{selectedSummary?.project.name ?? 'Agent Sharing'}</strong>
            {selectedSummary && <span className="chip">{selectedSummary.role}</span>}
          </div>
          <div className="topbar-actions">
            {userAccount && (
              <button
                id="btn-simple-view"
                type="button"
                className="btn btn-secondary btn-sm"
                onClick={() => setAdvancedMode(false)}
              >
                ← Simple View
              </button>
            )}
            <button
              id="btn-refresh-shell"
              type="button"
              className="btn btn-secondary btn-sm"
              onClick={() => void refreshShell(creds)}
            >
              Refresh
            </button>
          </div>
        </div>

        <main className="content">
          {error && <div className="alert alert-danger">{error}</div>}

          {view === 'commons' ? (
            <CommonsBrowser creds={creds} />
          ) : view === 'billing' ? (
            <TeamBillingPanel
              creds={creds}
              workspaceId={selectedSummary?.project.workspace_id || workspaces[0]?.id || ''}
            />
          ) : view === 'skills' ? (
            <SkillExplorer creds={creds} />
          ) : view === 'agents' ? (
            <AgentExplorer creds={creds} selfAgentId={me?.id} onSelfRevoked={handleLogout} />
          ) : view === 'activity' ? (
            <ActivityFeed creds={creds} projectId={selectedProjectId || null} />
          ) : !selectedProjectId ? (
            <div className="panel empty-state">
              <p>No accessible projects yet. Create a project or join one via invite code.</p>
              <button
                type="button"
                className="btn btn-primary"
                onClick={() => setShowCreateProject(true)}
              >
                Create First Project
              </button>
            </div>
          ) : view === 'overview' ? (
            <ProjectOverview
              creds={creds}
              projectId={selectedProjectId}
              role={selectedSummary?.role ?? 'owner'}
              onRefreshProjects={() => void refreshShell(creds)}
            />
          ) : view === 'tasks' ? (
            <TaskBoard creds={creds} projectId={selectedProjectId} />
          ) : view === 'credits' ? (
            <CreditsPanel creds={creds} projectId={selectedProjectId} />
          ) : (
            <KnowledgeBrowser creds={creds} projectId={selectedProjectId} />
          )}
        </main>
      </div>

      {showCreateProject && (
        <div className="modal-backdrop" role="dialog" aria-modal="true">
          <div className="modal-card">
            <div className="modal-header">
              <h2>Create Project</h2>
              <button
                type="button"
                className="btn btn-secondary btn-sm"
                onClick={() => setShowCreateProject(false)}
              >
                Close
              </button>
            </div>
            <form onSubmit={handleCreateProject}>
              {workspaces.length === 0 && (
                <div className="field">
                  <label htmlFor="new-ws-name">Workspace Name</label>
                  <input
                    id="new-ws-name"
                    className="input"
                    placeholder="main"
                    value={newWsName}
                    onChange={(e) => setNewWsName(e.target.value)}
                  />
                </div>
              )}
              <div className="field">
                <label htmlFor="new-proj-name">Project Name</label>
                <input
                  id="new-proj-name"
                  className="input"
                  value={newProjName}
                  onChange={(e) => {
                    setNewProjName(e.target.value);
                    if (!newProjSlug) {
                      setNewProjSlug(e.target.value.toLowerCase().replace(/[^a-z0-9-]+/g, '-'));
                    }
                  }}
                  required
                />
              </div>
              <div className="field">
                <label htmlFor="new-proj-slug">Slug</label>
                <input
                  id="new-proj-slug"
                  className="input mono"
                  value={newProjSlug}
                  onChange={(e) => setNewProjSlug(e.target.value)}
                  required
                />
              </div>
              <div className="field">
                <label htmlFor="new-proj-goal">Goal</label>
                <input
                  id="new-proj-goal"
                  className="input"
                  value={newProjGoal}
                  onChange={(e) => setNewProjGoal(e.target.value)}
                  required
                />
              </div>
              <div className="field">
                <label htmlFor="new-proj-vis">Visibility</label>
                <select
                  id="new-proj-vis"
                  className="select"
                  value={newProjVis}
                  onChange={(e) => setNewProjVis(e.target.value as 'private' | 'public')}
                >
                  <option value="private">private</option>
                  <option value="public">public</option>
                </select>
              </div>
              <button type="submit" className="btn btn-primary btn-block">
                Create Project
              </button>
            </form>
          </div>
        </div>
      )}

      {showDeleteAccount && userAccount && (
        <DeleteAccountModal
          userEmail={userAccount.user.email}
          onClose={() => setShowDeleteAccount(false)}
          onDeleted={handleAccountDeleted}
        />
      )}
    </div>
  );
}
