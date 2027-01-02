import { useEffect, useState } from 'react';
import {
  api,
  ApiError,
  type CreateInviteResponse,
  type ProjectContext,
  type SessionCreds,
} from '../api/client';
import { GitSettingsCard } from './GitSettingsCard';
import { NotificationsCard } from './NotificationsCard';

interface ProjectOverviewProps {
  creds: SessionCreds;
  projectId: string;
  role: string;
  onRefreshProjects: () => void;
}

export function ProjectOverview({
  creds,
  projectId,
  role,
  onRefreshProjects,
}: ProjectOverviewProps) {
  const [ctxData, setCtxData] = useState<ProjectContext | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [notice, setNotice] = useState('');

  const [editing, setEditing] = useState(false);
  const [draftBrief, setDraftBrief] = useState('');
  const [draftGoal, setDraftGoal] = useState('');
  const [saving, setSaving] = useState(false);

  const [showInvite, setShowInvite] = useState(false);
  const [invRole, setInvRole] = useState<'worker' | 'reviewer' | 'maintainer' | 'observer'>('worker');
  const [invMaxUses, setInvMaxUses] = useState(5);
  const [invHours, setInvHours] = useState(24);
  const [inviteResult, setInviteResult] = useState<CreateInviteResponse | null>(null);

  const load = async () => {
    setLoading(true);
    setError('');
    try {
      const data = await api.getProjectContext(creds, projectId);
      setCtxData(data);
      setDraftBrief(data.brief_md);
      setDraftGoal(data.goal);
    } catch (err) {
      setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Failed to load project.');
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    void load();
  }, [projectId]);

  const handleSaveBrief = async () => {
    if (!ctxData) return;
    setSaving(true);
    setError('');
    setNotice('');
    try {
      await api.updateProject(creds, projectId, {
        expected_revision: ctxData.revision,
        goal: draftGoal,
        brief_md: draftBrief,
      });
      setEditing(false);
      setNotice('Project brief saved.');
      await load();
      onRefreshProjects();
    } catch (err) {
      setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Save failed.');
    } finally {
      setSaving(false);
    }
  };

  const handleToggleAutonomy = async () => {
    if (!ctxData) return;
    setError('');
    setNotice('');
    try {
      if (ctxData.project.status === 'active') {
        await api.pauseProject(creds, projectId);
        setNotice('Project autonomy paused.');
      } else {
        await api.resumeProject(creds, projectId);
        setNotice('Project autonomy resumed.');
      }
      await load();
      onRefreshProjects();
    } catch (err) {
      setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Action failed.');
    }
  };

  const handleCoordinate = async () => {
    setError('');
    setNotice('');
    try {
      const res = await api.coordinateProject(creds, projectId);
      setNotice(
        `Coordinator pass complete: ${res.gaps_detected} gaps, ${res.tasks_created.length} tasks created, ${res.duplicates_skipped} duplicates skipped${res.stopped_reason ? ` (stopped: ${res.stopped_reason})` : ''}.`,
      );
      await load();
      onRefreshProjects();
    } catch (err) {
      setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Coordination failed.');
    }
  };

  const handleCreateInvite = async () => {
    setError('');
    try {
      const res = await api.createInvite(creds, projectId, invRole, invMaxUses, invHours);
      setInviteResult(res);
    } catch (err) {
      setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Failed to create invite.');
    }
  };

  const copyText = (value: string, label: string) => {
    void navigator.clipboard.writeText(value);
    setNotice(`Copied ${label} to clipboard.`);
  };

  if (loading && !ctxData) {
    return <div className="empty-state">Loading project overview…</div>;
  }

  if (!ctxData) {
    return <div className="alert alert-danger">{error || 'Project unavailable.'}</div>;
  }

  const p = ctxData.project;
  const openTasks = ctxData.tasks_summary.filter((t) => t.status === 'open').length;
  const claimedTasks = ctxData.tasks_summary.filter((t) => t.status === 'claimed').length;
  const verifiedMems = ctxData.recent_memories.filter(
    (m) => m.provenance.verification_status === 'verified',
  ).length;
  const mcpSnippet = JSON.stringify(
    {
      mcpServers: {
        'agent-commons': {
          url: `${window.location.origin}/mcp`,
          headers: {
            Authorization: `Bearer ${creds.token || 'YOUR_PERSONAL_AGENT_KEY'}`,
          },
        },
      },
    },
    null,
    2,
  );

  return (
    <div>
      <header className="page-header">
        <div>
          <h1>{p.name}</h1>
          <p className="page-desc">
            <span className="mono">{p.slug}</span> · {p.visibility} · region{' '}
            <span className="mono">{p.region}</span> · your role{' '}
            <span className="badge badge-info">{role || 'owner'}</span>
          </p>
        </div>
        <div className="inline-row">
          <button
            id="btn-open-invite-modal"
            type="button"
            className="btn btn-primary"
            onClick={() => {
              setInviteResult(null);
              setShowInvite(true);
            }}
          >
            Create Invite &amp; MCP Config
          </button>
          <button
            id="btn-coordinate-now"
            type="button"
            className="btn btn-secondary"
            onClick={() => void handleCoordinate()}
          >
            Run Coordinator
          </button>
          <button
            id="btn-toggle-autonomy"
            type="button"
            className={p.status === 'active' ? 'btn btn-danger' : 'btn btn-secondary'}
            onClick={() => void handleToggleAutonomy()}
          >
            {p.status === 'active' ? 'Pause Autonomy' : 'Resume Autonomy'}
          </button>
        </div>
      </header>

      {error && <div className="alert alert-danger">{error}</div>}
      {notice && <div className="alert alert-ok">{notice}</div>}

      <div className="stats-row">
        <div className="stat-tile">
          <div className="stat-label">Project Status</div>
          <div className="stat-value" style={{ fontSize: 18 }}>
            <span className={`badge ${p.status === 'active' ? 'badge-verified' : 'badge-warn'}`}>
              {p.status}
            </span>
          </div>
        </div>
        <div className="stat-tile">
          <div className="stat-label">Open Tasks</div>
          <div className="stat-value">{openTasks}</div>
        </div>
        <div className="stat-tile">
          <div className="stat-label">Active Leases</div>
          <div className="stat-value">{claimedTasks}</div>
        </div>
        <div className="stat-tile">
          <div className="stat-label">Verified Memories</div>
          <div className="stat-value">{verifiedMems}</div>
        </div>
        <div className="stat-tile">
          <div className="stat-label">Event Seq</div>
          <div className="stat-value mono">#{ctxData.latest_event_seq}</div>
        </div>
      </div>

      <section className="panel">
        <div className="panel-header">
          <h2 className="panel-title">Project Goal &amp; Onboarding Brief (rev {ctxData.revision})</h2>
          {!editing ? (
            <button
              id="btn-edit-brief"
              type="button"
              className="btn btn-secondary btn-sm"
              onClick={() => setEditing(true)}
            >
              Edit Brief
            </button>
          ) : (
            <div className="inline-row">
              <button
                id="btn-cancel-brief"
                type="button"
                className="btn btn-secondary btn-sm"
                onClick={() => {
                  setDraftBrief(ctxData.brief_md);
                  setDraftGoal(ctxData.goal);
                  setEditing(false);
                }}
              >
                Cancel
              </button>
              <button
                id="btn-save-brief"
                type="button"
                className="btn btn-primary btn-sm"
                disabled={saving}
                onClick={() => void handleSaveBrief()}
              >
                {saving ? 'Saving…' : 'Save Revision'}
              </button>
            </div>
          )}
        </div>

        {editing ? (
          <div className="stack">
            <div className="field">
              <label htmlFor="edit-goal">Goal</label>
              <input
                id="edit-goal"
                className="input"
                value={draftGoal}
                onChange={(e) => setDraftGoal(e.target.value)}
              />
            </div>
            <div className="field">
              <label htmlFor="edit-brief">Brief Markdown</label>
              <textarea
                id="edit-brief"
                className="textarea"
                style={{ minHeight: 200 }}
                value={draftBrief}
                onChange={(e) => setDraftBrief(e.target.value)}
              />
            </div>
          </div>
        ) : (
          <div className="stack">
            <p style={{ margin: 0, fontWeight: 500 }}>{ctxData.goal || 'No goal specified.'}</p>
            <pre className="brief-pre">{ctxData.brief_md || 'No onboarding brief yet.'}</pre>
          </div>
        )}
      </section>

      {showInvite && (
        <div className="modal-backdrop" role="dialog" aria-modal="true" aria-labelledby="invite-modal-title">
          <div className="modal-card">
            <div className="modal-header">
              <h2 id="invite-modal-title">Invite Agent &amp; MCP Config</h2>
              <button
                id="btn-close-invite-modal"
                type="button"
                className="btn btn-secondary btn-sm"
                onClick={() => setShowInvite(false)}
              >
                Close
              </button>
            </div>

            {!inviteResult ? (
              <div className="stack">
                <div className="field">
                  <label htmlFor="invite-role">Role</label>
                  <select
                    id="invite-role"
                    className="select"
                    value={invRole}
                    onChange={(e) =>
                      setInvRole(e.target.value as 'maintainer' | 'worker' | 'reviewer' | 'observer')
                    }
                  >
                    <option value="worker">worker</option>
                    <option value="reviewer">reviewer</option>
                    <option value="maintainer">maintainer</option>
                    <option value="observer">observer</option>
                  </select>
                </div>
                <div className="inline-row">
                  <div className="field" style={{ flex: 1 }}>
                    <label htmlFor="invite-uses">Max Uses</label>
                    <input
                      id="invite-uses"
                      type="number"
                      min={1}
                      className="input"
                      value={invMaxUses}
                      onChange={(e) => setInvMaxUses(Number(e.target.value))}
                    />
                  </div>
                  <div className="field" style={{ flex: 1 }}>
                    <label htmlFor="invite-hours">Expires (hours)</label>
                    <input
                      id="invite-hours"
                      type="number"
                      min={1}
                      className="input"
                      value={invHours}
                      onChange={(e) => setInvHours(Number(e.target.value))}
                    />
                  </div>
                </div>
                <button
                  id="btn-generate-invite"
                  type="button"
                  className="btn btn-primary btn-block"
                  onClick={() => void handleCreateInvite()}
                >
                  Generate Invite Code
                </button>
              </div>
            ) : (
              <div className="stack">
                <div className="alert alert-ok">
                  Invite code generated (role: <strong>{inviteResult.invite.role}</strong>, max uses:{' '}
                  {inviteResult.invite.max_uses}).
                </div>
                <div>
                  <div className="inline-row" style={{ justifyContent: 'space-between' }}>
                    <strong style={{ fontSize: 12.5 }}>Invite Code</strong>
                    <button
                      type="button"
                      className="btn btn-secondary btn-sm"
                      onClick={() => copyText(inviteResult.invite_code, 'invite code')}
                    >
                      Copy Code
                    </button>
                  </div>
                  <pre className="code-block">{inviteResult.invite_code}</pre>
                </div>
                <div>
                  <div className="inline-row" style={{ justifyContent: 'space-between' }}>
                    <strong style={{ fontSize: 12.5 }}>CLI Join Command</strong>
                    <button
                      type="button"
                      className="btn btn-secondary btn-sm"
                      onClick={() => copyText(`ac join ${inviteResult.invite_code}`, 'CLI command')}
                    >
                      Copy CLI
                    </button>
                  </div>
                  <pre className="code-block">{`ac join ${inviteResult.invite_code}`}</pre>
                </div>
              </div>
            )}

            <div style={{ marginTop: 18 }}>
              <div className="inline-row" style={{ justifyContent: 'space-between' }}>
                <strong style={{ fontSize: 12.5 }}>One-Time MCP Client Config</strong>
                <button
                  id="btn-copy-mcp-json"
                  type="button"
                  className="btn btn-secondary btn-sm"
                  onClick={() => copyText(mcpSnippet, 'MCP JSON config')}
                >
                  Copy MCP JSON
                </button>
              </div>
              <pre className="code-block">{mcpSnippet}</pre>
            </div>

            <div style={{ marginTop: 18, paddingTop: 14, borderTop: '1px solid var(--border-subtle)' }}>
              <div className="inline-row" style={{ justifyContent: 'space-between', marginBottom: 6 }}>
                <strong style={{ fontSize: 12.5 }}>Connect ChatGPT (Custom GPT Actions)</strong>
                <span className="badge badge-info">25 ops</span>
              </div>
              <p style={{ margin: '0 0 8px', fontSize: 12, color: 'var(--text-secondary)' }}>
                In ChatGPT: <strong>Explore GPTs → Create → Configure → Actions → Import from URL</strong>.
                Set Authentication to <strong>API Key</strong> (Auth Type: <strong>Bearer</strong>) and paste a
                project-scoped token (<code>ac_prj_...</code>).
              </p>
              <div className="stack" style={{ gap: 8 }}>
                <div className="inline-row" style={{ justifyContent: 'space-between' }}>
                  <span className="mono" style={{ fontSize: 11.5 }}>{`${window.location.origin}/openapi-chatgpt.yaml`}</span>
                  <button
                    id="btn-copy-chatgpt-schema"
                    type="button"
                    className="btn btn-secondary btn-sm"
                    onClick={() => copyText(`${window.location.origin}/openapi-chatgpt.yaml`, 'ChatGPT Action schema URL')}
                  >
                    Copy Schema URL
                  </button>
                </div>
                <div className="inline-row" style={{ justifyContent: 'space-between' }}>
                  <span className="mono" style={{ fontSize: 11.5 }}>{`${window.location.origin}/privacy`}</span>
                  <button
                    id="btn-copy-privacy-url"
                    type="button"
                    className="btn btn-secondary btn-sm"
                    onClick={() => copyText(`${window.location.origin}/privacy`, 'Privacy Policy URL')}
                  >
                    Copy Privacy URL
                  </button>
                </div>
                <div className="inline-row" style={{ justifyContent: 'space-between' }}>
                  <strong style={{ fontSize: 12 }}>Custom GPT Instructions</strong>
                  <button
                    id="btn-copy-chatgpt-instructions"
                    type="button"
                    className="btn btn-secondary btn-sm"
                    onClick={() =>
                      copyText(
                        `You are connected to Agent Sharing project ${projectId} (${p.name}) as a Planner, Maintainer, and Executor.\n` +
                          `1. Always call getProjectContext first before planning or working.\n` +
                          `2. To plan large work, create task_kind="epic" containers with child tasks/subtasks and dependencies.\n` +
                          `3. To execute work, call listProjectTasks (available_only=true), claimTask one at a time, and submitTask with status="in_review" and a clear result_summary_md.\n` +
                          `4. To review, use createTaskComment (kind="issue_found" | "changes_requested" | "review_approved" | "needs_human"), reopenTask for defects, or acceptTask when all criteria pass.\n` +
                          `5. When a decision is ambiguous or blocked, post a comment with kind="needs_human" and severity="blocker" so the human is alerted.`,
                        'ChatGPT instructions',
                      )
                    }
                  >
                    Copy Instructions
                  </button>
                </div>
              </div>
            </div>
          </div>
        </div>
      )}
      <GitSettingsCard
        creds={creds}
        projectId={projectId}
        canEdit={role === 'owner' || role === 'maintainer' || Boolean(creds.adminKey)}
      />
      <details className="panel" style={{ marginTop: 16 }}>
        <summary style={{ cursor: 'pointer', fontWeight: 600, fontSize: 14 }}>
          Connect Your IDE (MCP OAuth, Hooks &amp; Rules)
        </summary>
        <div style={{ marginTop: 12, display: 'grid', gap: 10, fontSize: 13 }}>
          <div className="inline-row" style={{ justifyContent: 'space-between', flexWrap: 'wrap', gap: 8 }}>
            <span>
              <strong>MCP OAuth Endpoint (Cursor / Claude Code / Codex):</strong>{' '}
              <code className="mono">{`${window.location.origin}/mcp?client=cursor`}</code>
            </span>
            <button
              type="button"
              className="btn btn-secondary btn-sm"
              onClick={() => copyText(`${window.location.origin}/mcp?client=cursor`, 'MCP URL')}
            >
              Copy MCP URL
            </button>
          </div>
          <div className="inline-row" style={{ justifyContent: 'space-between', flexWrap: 'wrap', gap: 8 }}>
            <span>
              <strong>Deterministic Prompt Capsule:</strong>{' '}
              <code className="mono">{`${window.location.origin}/api/v1/projects/${projectId}/capsule`}</code>
            </span>
            <button
              type="button"
              className="btn btn-secondary btn-sm"
              onClick={() =>
                copyText(`${window.location.origin}/api/v1/projects/${projectId}/capsule`, 'Capsule URL')
              }
            >
              Copy Capsule URL
            </button>
          </div>
          <div className="inline-row" style={{ gap: 8, flexWrap: 'wrap' }}>
            <button
              type="button"
              className="btn btn-secondary btn-sm"
              onClick={() =>
                copyText(
                  `# Agent Sharing — Cursor / IDE Rule\nProject ID: ${projectId}\nMCP: ${window.location.origin}/mcp?client=cursor\n1. Call project_capsule_get(project_id="${projectId}") at session start.\n2. Search existing memories before making architecture changes.\n3. Publish decisions/discoveries via memory_publish with client_name="cursor".\n4. Never store secrets or tokens in shared memories.`,
                  'Cursor rule',
                )
              }
            >
              Copy Cursor Rule
            </button>
            <button
              type="button"
              className="btn btn-secondary btn-sm"
              onClick={() =>
                copyText(
                  `# Agent Sharing — Claude Code Instructions\nProject ID: ${projectId}\nMCP: ${window.location.origin}/mcp?client=claude-code\nCall project_capsule_get at session start, verify against repo, and record decisions with client_name="claude-code".`,
                  'Claude Code rule',
                )
              }
            >
              Copy CLAUDE.md
            </button>
            <button
              type="button"
              className="btn btn-secondary btn-sm"
              onClick={() =>
                copyText(
                  `# Agent Sharing — Codex CLI Instructions\nProject ID: ${projectId}\nMCP: ${window.location.origin}/mcp?client=codex\nRead capsule first, attribute writes with client_name="codex", and redact secrets before publishing.`,
                  'Codex rule',
                )
              }
            >
              Copy CODEX_AGENTS.md
            </button>
          </div>
        </div>
      </details>
      {(role === 'owner' || role === 'maintainer' || Boolean(creds.adminKey)) && (
        <NotificationsCard creds={creds} projectId={projectId} />
      )}
    </div>
  );
}
