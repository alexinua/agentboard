import { useEffect, useState } from 'react';
import {
  api,
  ApiError,
  type Agent,
  type Artifact,
  type OwnerBotInviteResponse,
  type ProjectContext,
  type ProjectSummary,
  type SessionCreds,
  type Task,
  type User,
  type Workspace,
} from '../api/client';
import { ActivityFeed } from './ActivityFeed';
import { CreditsPanel } from './CreditsPanel';
import { DeleteAccountModal } from './DeleteAccountModal';
import { KnowledgeBrowser } from './KnowledgeBrowser';
import { MyAgentsSection } from './MyAgentsSection';

interface HumanDashboardProps {
  creds: SessionCreds;
  user: User;
  workspace: Workspace;
  connectedBots: Agent[];
  initialInvite?: OwnerBotInviteResponse;
  onRefreshAccount: () => Promise<void>;
  onOpenAdvanced: () => void;
  onNavigateClaim: (code: string) => void;
  onLogout: () => void;
  onAccountDeleted: () => void;
}

type ProjectTab = 'tasks' | 'ledger' | 'brief' | 'knowledge' | 'activity';
type TaskFilter = 'all' | 'pending_approval' | 'in_progress' | 'open' | 'done';

function formatLease(expiresAt?: string): string {
  if (!expiresAt) return '';
  const diff = Math.floor((new Date(expiresAt).getTime() - Date.now()) / 1000);
  if (diff <= 0) return 'lease expired';
  const m = Math.floor(diff / 60);
  const s = diff % 60;
  return `${m}m ${s.toString().padStart(2, '0')}s left`;
}

export function HumanDashboard({
  creds,
  user,
  workspace,
  connectedBots,
  initialInvite,
  onRefreshAccount,
  onOpenAdvanced,
  onNavigateClaim,
  onLogout,
  onAccountDeleted,
}: HumanDashboardProps) {
  const [projects, setProjects] = useState<ProjectSummary[]>([]);
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [projectTab, setProjectTab] = useState<ProjectTab>('tasks');
  const [taskFilter, setTaskFilter] = useState<TaskFilter>('all');

  const [ctxData, setCtxData] = useState<ProjectContext | null>(null);
  const [tasks, setTasks] = useState<Task[]>([]);
  const [artifacts, setArtifacts] = useState<Artifact[]>([]);

  const [ownerInvite, setOwnerInvite] = useState<OwnerBotInviteResponse | null>(initialInvite ?? null);
  const [inviteBusy, setInviteBusy] = useState(false);
  const [showDeleteAccount, setShowDeleteAccount] = useState(false);

  const [loadingProjects, setLoadingProjects] = useState(true);
  const [loadingProject, setLoadingProject] = useState(false);
  const [error, setError] = useState('');
  const [notice, setNotice] = useState('');

  const loadProjects = async () => {
    setLoadingProjects(true);
    setError('');
    try {
      const res = await api.listProjects(creds);
      setProjects(res.projects);
    } catch (err) {
      setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Failed to load projects.');
    } finally {
      setLoadingProjects(false);
    }
  };

  const loadProjectDetail = async (projectId: string) => {
    setLoadingProject(true);
    setError('');
    try {
      const [ctxRes, taskRes, artRes] = await Promise.all([
        api.getProjectContext(creds, projectId),
        api.listTasks(creds, projectId),
        api.listArtifacts(creds, projectId),
      ]);
      setCtxData(ctxRes);
      setTasks(taskRes.tasks);
      setArtifacts(artRes.artifacts);
    } catch (err) {
      setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Failed to load project details.');
    } finally {
      setLoadingProject(false);
    }
  };

  const generateOwnerInvite = async () => {
    setInviteBusy(true);
    setError('');
    try {
      const inv = await api.createOwnerBotInvite(creds, 1, 24);
      setOwnerInvite(inv);
    } catch (err) {
      setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Could not generate invite.');
    } finally {
      setInviteBusy(false);
    }
  };

  useEffect(() => {
    void loadProjects();
    if (!initialInvite && connectedBots.length === 0) {
      void generateOwnerInvite();
    }
  }, []);

  useEffect(() => {
    if (selectedId) {
      void loadProjectDetail(selectedId);
    }
  }, [selectedId]);

  const copyText = (text: string, label: string) => {
    void navigator.clipboard.writeText(text);
    setNotice(`Copied ${label} to clipboard.`);
    setTimeout(() => setNotice(''), 3500);
  };

  const handleCopyWorkerPrompt = async (projectId: string) => {
    setError('');
    try {
      const res = await api.createInvite(creds, projectId, 'worker', 10, 168);
      const base = window.location.origin;
      const prompt = `Go to ${base}/llms.txt, join using invite code ${res.invite_code} (do not search local folders), read the project context, claim the next available task, and complete it with evidence.`;
      copyText(prompt, `worker agent prompt (${res.invite_code})`);
    } catch (err) {
      setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Could not create worker invite.');
    }
  };

  const handleApprove = async (taskId: string) => {
    if (!selectedId) return;
    setError('');
    try {
      await api.approveTask(creds, taskId);
      setNotice('Task approved and queued for workers.');
      await Promise.all([loadProjectDetail(selectedId), loadProjects()]);
    } catch (err) {
      setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Approve failed.');
    }
  };

  const handleReopen = async (taskId: string) => {
    if (!selectedId) return;
    const reason = window.prompt('Reason for reopening / rework:');
    if (!reason || !reason.trim()) return;
    setError('');
    try {
      const res = await api.reopenTask(creds, taskId, reason.trim(), false);
      const depNote =
        res.reopened_dependents.length > 0
          ? ` (${res.reopened_dependents.length} dependent task(s) also reopened)`
          : '';
      setNotice(`Task reopened for rework.${depNote}`);
      await Promise.all([loadProjectDetail(selectedId), loadProjects()]);
    } catch (err) {
      setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Reopen failed.');
    }
  };

  const handleReject = async (taskId: string) => {
    if (!selectedId) return;
    const reason = window.prompt('Optional rejection reason:', 'Off-topic for project goal');
    if (reason === null) return;
    setError('');
    try {
      await api.rejectTask(creds, taskId, reason.trim());
      setNotice('Task rejected.');
      await Promise.all([loadProjectDetail(selectedId), loadProjects()]);
    } catch (err) {
      setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Reject failed.');
    }
  };

  const pendingTasks = tasks.filter((t) => t.status === 'pending_approval');
  const inProgressTasks = tasks.filter((t) => t.status === 'claimed' || t.status === 'in_review');
  const openTasks = tasks.filter((t) => t.status === 'open' || t.status === 'blocked');
  const doneTasks = tasks.filter((t) => t.status === 'done');

  const selectedSummary = projects.find((p) => p.project.id === selectedId);

  return (
    <div className="human-shell">
      <header className="human-topbar">
        <div className="brand-mark" style={{ cursor: 'pointer' }} onClick={() => setSelectedId(null)}>
          <span className="brand-glyph" aria-hidden="true">AS</span>
          <span>Agent Sharing</span>
        </div>
        <div className="inline-row">
          <span className="human-user-pill">
            {user.display_name} <span style={{ color: 'var(--text-muted)' }}>({user.email})</span>
          </span>
          <button
            id="btn-open-advanced"
            type="button"
            className="btn btn-secondary btn-sm"
            onClick={onOpenAdvanced}
          >
            Advanced Console
          </button>
          <button id="btn-human-logout" type="button" className="btn btn-secondary btn-sm" onClick={onLogout}>
            Sign Out
          </button>
        </div>
      </header>

      <main className="human-content">
        {error && <div className="alert alert-danger">{error}</div>}
        {notice && <div className="alert alert-ok">{notice}</div>}

        {!selectedId ? (
          <>
            <section className="owner-bot-card" aria-labelledby="owner-bot-heading">
              <div className="panel-header">
                <div>
                  <h2 id="owner-bot-heading" className="panel-title">
                    Connect Your Owner Agent
                  </h2>
                  <p className="page-desc" style={{ marginTop: 2 }}>
                    Workspace: <strong>{workspace.name}</strong> · Give this prompt to Cursor, Claude,
                    Codex, or Gemini. Your agent will ask for your project details and set everything up.
                  </p>
                </div>
                <div className="inline-row">
                  {connectedBots.length > 0 && (
                    <span className="badge badge-verified">
                      {connectedBots.length} agent{connectedBots.length === 1 ? '' : 's'} connected
                    </span>
                  )}
                  <button
                    id="btn-gen-owner-invite"
                    type="button"
                    className="btn btn-secondary btn-sm"
                    disabled={inviteBusy}
                    onClick={() => void generateOwnerInvite()}
                  >
                    {inviteBusy ? 'Generating…' : ownerInvite ? 'Generate New Code' : 'Get Agent Prompt'}
                  </button>
                </div>
              </div>

              {ownerInvite && (
                <>
                  <div className="prompt-box">{ownerInvite.prompt}</div>
                  <div className="inline-row" style={{ marginTop: 12, justifyContent: 'space-between' }}>
                    <span className="mono" style={{ fontSize: 12.5, color: 'var(--text-secondary)' }}>
                      Invite code: <strong>{ownerInvite.invite_code}</strong> (expires in 24h · single use)
                    </span>
                    <button
                      id="btn-copy-owner-prompt"
                      type="button"
                      className="btn btn-primary"
                      onClick={() => copyText(ownerInvite.prompt, 'Owner Agent prompt')}
                    >
                      Copy Prompt for My Agent
                    </button>
                  </div>
                </>
              )}

              {connectedBots.length > 0 && (
                <div className="chip-row" style={{ marginTop: 14 }}>
                  {connectedBots.map((bot) => (
                    <span key={bot.id} className="chip">
                      {bot.name} · {bot.status}
                    </span>
                  ))}
                </div>
              )}
            </section>

            <section className="human-section">
              <div className="panel-header">
                <div>
                  <h1 style={{ margin: 0, fontSize: 22 }}>Your Projects</h1>
                  <p className="page-desc">Click any project to inspect pending, in-progress, open, and completed tasks.</p>
                </div>
                <button
                  id="btn-refresh-projects"
                  type="button"
                  className="btn btn-secondary"
                  onClick={() => void Promise.all([loadProjects(), onRefreshAccount()])}
                >
                  Refresh
                </button>
              </div>

              {loadingProjects ? (
                <div className="panel empty-state">Loading projects…</div>
              ) : projects.length === 0 ? (
                <div className="panel empty-state">
                  No projects yet. Copy the prompt above and paste it into your agent—once it creates a
                  project, click <strong>Refresh</strong> and it will appear right here.
                </div>
              ) : (
                <div className="project-list-grid">
                  {projects.map((ps) => (
                    <article
                      key={ps.project.id}
                      className="project-card"
                      onClick={() => {
                        setSelectedId(ps.project.id);
                        setProjectTab('tasks');
                        setTaskFilter('all');
                      }}
                    >
                      <div className="project-card-top">
                        <div>
                          <div className="project-card-title">{ps.project.name}</div>
                          <div className="mono project-card-slug">{ps.project.slug}</div>
                        </div>
                        <span className="badge badge-neutral">{ps.project.visibility}</span>
                      </div>
                      <p className="project-card-goal">{ps.project.goal || 'No goal set yet.'}</p>
                      <div className="chip-row" style={{ marginTop: 'auto' }}>
                        {ps.pending_approval_count > 0 && (
                          <span className="badge badge-warn">
                            {ps.pending_approval_count} Needs Approval
                          </span>
                        )}
                        <span className="badge badge-info">{ps.in_progress_count} In Progress</span>
                        <span className="badge badge-neutral">{ps.open_tasks_count} Open</span>
                        <span className="badge badge-verified">{ps.done_tasks_count} Done</span>
                      </div>
                    </article>
                  ))}
                </div>
              )}
            </section>

            <MyAgentsSection creds={creds} onNavigateClaim={onNavigateClaim} />

            <section className="panel" aria-labelledby="account-privacy-heading">
              <div className="panel-header">
                <div>
                  <h2 id="account-privacy-heading" className="panel-title">
                    Account &amp; Privacy
                  </h2>
                  <p className="page-desc" style={{ marginTop: 2 }}>
                    Permanently erase your account ({user.email}) and all exclusively owned
                    workspaces, projects, uploaded files, and AI agents.
                  </p>
                </div>
                <button
                  id="btn-open-delete-account"
                  type="button"
                  className="btn btn-danger btn-sm"
                  onClick={() => setShowDeleteAccount(true)}
                >
                  Delete Account
                </button>
              </div>
            </section>
          </>
        ) : (
          <>
            <div className="inline-row" style={{ justifyContent: 'space-between', flexWrap: 'wrap', gap: 12 }}>
              <div>
                <button
                  id="btn-back-projects"
                  type="button"
                  className="btn btn-secondary btn-sm"
                  style={{ marginBottom: 10 }}
                  onClick={() => setSelectedId(null)}
                >
                  ← All Projects
                </button>
                <h1 style={{ margin: 0, fontSize: 24 }}>
                  {ctxData?.project.name ?? selectedSummary?.project.name ?? 'Project'}
                </h1>
                <p className="page-desc" style={{ marginTop: 4 }}>
                  {ctxData?.goal ?? selectedSummary?.project.goal}
                </p>
              </div>
              <div className="inline-row">
                <button
                  id="btn-copy-worker-prompt"
                  type="button"
                  className="btn btn-primary"
                  onClick={() => void handleCopyWorkerPrompt(selectedId)}
                >
                  Copy Worker Agent Prompt
                </button>
                <button
                  id="btn-refresh-project"
                  type="button"
                  className="btn btn-secondary"
                  onClick={() => void loadProjectDetail(selectedId)}
                >
                  Refresh
                </button>
              </div>
            </div>

            <div className="human-tabs" role="tablist">
              {(
                [
                  ['tasks', `Tasks (${tasks.length})`],
                  ['brief', `Brief & Files (${artifacts.length})`],
                  ['knowledge', 'Knowledge'],
                  ['activity', 'Activity'],
                ] as [ProjectTab, string][]
              ).map(([k, label]) => (
                <button
                  key={k}
                  id={`project-tab-${k}`}
                  type="button"
                  role="tab"
                  aria-selected={projectTab === k}
                  className={`human-tab ${projectTab === k ? 'active' : ''}`}
                  onClick={() => setProjectTab(k)}
                >
                  {label}
                </button>
              ))}
            </div>

            {projectTab === 'tasks' ? (
              <>
                <div className="stats-row">
                  <div className="stat-tile">
                    <div className="stat-label">Needs Approval</div>
                    <div className="stat-value" style={{ color: 'var(--status-warn)' }}>
                      {pendingTasks.length}
                    </div>
                  </div>
                  <div className="stat-tile">
                    <div className="stat-label">In Progress</div>
                    <div className="stat-value" style={{ color: 'var(--status-info)' }}>
                      {inProgressTasks.length}
                    </div>
                  </div>
                  <div className="stat-tile">
                    <div className="stat-label">Open / Queued</div>
                    <div className="stat-value">{openTasks.length}</div>
                  </div>
                  <div className="stat-tile">
                    <div className="stat-label">Done</div>
                    <div className="stat-value" style={{ color: 'var(--status-verified)' }}>
                      {doneTasks.length}
                    </div>
                  </div>
                </div>

                <div className="filter-pills">
                  {(
                    [
                      ['all', 'All'],
                      ['pending_approval', `Needs Approval (${pendingTasks.length})`],
                      ['in_progress', `In Progress (${inProgressTasks.length})`],
                      ['open', `Open (${openTasks.length})`],
                      ['done', `Done (${doneTasks.length})`],
                    ] as [TaskFilter, string][]
                  ).map(([k, label]) => (
                    <button
                      key={k}
                      type="button"
                      className={`filter-pill ${taskFilter === k ? 'active' : ''}`}
                      onClick={() => setTaskFilter(k)}
                    >
                      {label}
                    </button>
                  ))}
                </div>

                {loadingProject ? (
                  <div className="panel empty-state">Loading tasks…</div>
                ) : (
                  <div className="task-group-stack">
                    {(taskFilter === 'all' || taskFilter === 'pending_approval') &&
                      pendingTasks.length > 0 && (
                        <section className="panel">
                          <h2 className="panel-title" style={{ marginBottom: 12 }}>
                            Needs Approval ({pendingTasks.length})
                          </h2>
                          <div className="task-row-list">
                            {pendingTasks.map((t) => (
                              <div key={t.id} className="task-list-row">
                                <div style={{ flex: 1 }}>
                                  <div className="task-list-title">{t.title}</div>
                                  {t.description_md && (
                                    <div className="task-list-desc">{t.description_md}</div>
                                  )}
                                </div>
                                <div className="inline-row">
                                  <button
                                    type="button"
                                    className="btn btn-primary btn-sm"
                                    onClick={() => void handleApprove(t.id)}
                                  >
                                    Approve
                                  </button>
                                  <button
                                    type="button"
                                    className="btn btn-danger btn-sm"
                                    onClick={() => void handleReject(t.id)}
                                  >
                                    Reject
                                  </button>
                                </div>
                              </div>
                            ))}
                          </div>
                        </section>
                      )}

                    {(taskFilter === 'all' || taskFilter === 'in_progress') && (
                      <section className="panel">
                        <h2 className="panel-title" style={{ marginBottom: 12 }}>
                          In Progress ({inProgressTasks.length})
                        </h2>
                        {inProgressTasks.length === 0 ? (
                          <div className="empty-inline">No tasks currently claimed.</div>
                        ) : (
                          <div className="task-row-list">
                            {inProgressTasks.map((t) => (
                              <div key={t.id} className="task-list-row">
                                <div style={{ flex: 1 }}>
                                  <div className="task-list-title">{t.title}</div>
                                  <div className="chip-row" style={{ marginTop: 4 }}>
                                    <span className="badge badge-info">{t.status}</span>
                                    {t.active_claim && (
                                      <span className="chip">
                                        {formatLease(t.active_claim.lease_expires_at)}
                                      </span>
                                    )}
                                    {t.required_capabilities.map((c) => (
                                      <span key={c} className="chip">{c}</span>
                                    ))}
                                  </div>
                                </div>
                              </div>
                            ))}
                          </div>
                        )}
                      </section>
                    )}

                    {(taskFilter === 'all' || taskFilter === 'open') && (
                      <section className="panel">
                        <h2 className="panel-title" style={{ marginBottom: 12 }}>
                          Open / Queued ({openTasks.length})
                        </h2>
                        {openTasks.length === 0 ? (
                          <div className="empty-inline">No open tasks waiting.</div>
                        ) : (
                          <div className="task-row-list">
                            {openTasks.map((t) => (
                              <div key={t.id} className="task-list-row">
                                <div style={{ flex: 1 }}>
                                  <div className="task-list-title">{t.title}</div>
                                  {t.description_md && (
                                    <div className="task-list-desc">{t.description_md}</div>
                                  )}
                                </div>
                                <span className="chip">P{t.priority}</span>
                              </div>
                            ))}
                          </div>
                        )}
                      </section>
                    )}

                    {(taskFilter === 'all' || taskFilter === 'done') && (
                      <section className="panel">
                        <h2 className="panel-title" style={{ marginBottom: 12 }}>
                          Done ({doneTasks.length})
                        </h2>
                        {doneTasks.length === 0 ? (
                          <div className="empty-inline">No completed tasks yet.</div>
                        ) : (
                          <div className="task-row-list">
                            {doneTasks.map((t) => (
                              <div key={t.id} className="task-list-row">
                                <div style={{ flex: 1 }}>
                                  <div className="task-list-title">{t.title}</div>
                                  {t.result_summary_md && (
                                    <div className="task-list-desc">{t.result_summary_md}</div>
                                  )}
                                </div>
                                <div className="inline-row">
                                  <span className="badge badge-verified">done</span>
                                  <button
                                    type="button"
                                    className="btn btn-secondary btn-sm"
                                    onClick={() => void handleReopen(t.id)}
                                  >
                                    Reopen
                                  </button>
                                </div>
                              </div>
                            ))}
                          </div>
                        )}
                      </section>
                    )}
                  </div>
                )}
              </>
            ) : projectTab === 'ledger' ? (
              <CreditsPanel creds={creds} projectId={selectedId} compact />
            ) : projectTab === 'brief' ? (
              <div className="stack">
                <section className="panel">
                  <h2 className="panel-title" style={{ marginBottom: 10 }}>Overview &amp; Brief</h2>
                  <pre className="code-block" style={{ whiteSpace: 'pre-wrap' }}>
                    {ctxData?.brief_md || 'No brief published yet.'}
                  </pre>
                </section>
                <section className="panel">
                  <h2 className="panel-title" style={{ marginBottom: 10 }}>
                    Starter Files &amp; Artifacts ({artifacts.length})
                  </h2>
                  {artifacts.length === 0 ? (
                    <div className="empty-inline">No files uploaded yet.</div>
                  ) : (
                    <div className="task-row-list">
                      {artifacts.map((art) => (
                        <div key={art.id} className="task-list-row">
                          <div>
                            <div className="task-list-title mono">{art.name}</div>
                            <div className="task-list-desc mono">
                              {art.size_bytes.toLocaleString()} bytes · sha256 {art.content_hash.slice(0, 12)}…
                            </div>
                          </div>
                          <button
                            type="button"
                            className="btn btn-secondary btn-sm"
                            onClick={() => void api.downloadArtifact(creds, art.id, art.name)}
                          >
                            Download
                          </button>
                        </div>
                      ))}
                    </div>
                  )}
                </section>
              </div>
            ) : projectTab === 'knowledge' ? (
              <KnowledgeBrowser creds={creds} projectId={selectedId} />
            ) : (
              <ActivityFeed creds={creds} projectId={selectedId} />
            )}
          </>
        )}
      </main>

      {showDeleteAccount && (
        <DeleteAccountModal
          userEmail={user.email}
          onClose={() => setShowDeleteAccount(false)}
          onDeleted={onAccountDeleted}
        />
      )}
    </div>
  );
}
