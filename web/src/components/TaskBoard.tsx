import { useEffect, useState, type FormEvent } from 'react';
import {
  api,
  ApiError,
  type Agent,
  type SessionCreds,
  type Task,
  type TaskComment,
  type TaskCommentKind,
  type TaskCommentSeverity,
  type TaskKind,
} from '../api/client';

interface TaskBoardProps {
  creds: SessionCreds;
  projectId: string;
}

const COLUMNS: { key: Task['status']; label: string }[] = [
  { key: 'pending_approval', label: 'Pending Approval' },
  { key: 'open', label: 'Open' },
  { key: 'claimed', label: 'Claimed' },
  { key: 'in_review', label: 'In Review' },
  { key: 'done', label: 'Done' },
  { key: 'blocked', label: 'Blocked' },
];

function formatLease(expiresAt?: string, nowMs = Date.now()): string {
  if (!expiresAt) return '';
  const diff = Math.floor((new Date(expiresAt).getTime() - nowMs) / 1000);
  if (diff <= 0) return 'expired';
  const m = Math.floor(diff / 60);
  const s = diff % 60;
  return `${m}m ${s.toString().padStart(2, '0')}s`;
}

function kindOf(t: Task): TaskKind {
  return t.task_kind ?? 'task';
}

function KindBadge({ kind }: { kind: TaskKind }) {
  if (kind === 'epic') return <span className="badge badge-warn">EPIC</span>;
  if (kind === 'subtask') return <span className="badge badge-neutral">SUBTASK</span>;
  return null;
}

function statusBadge(status: Task['status']): string {
  if (status === 'done') return 'badge-verified';
  if (status === 'claimed' || status === 'in_review') return 'badge-info';
  if (status === 'pending_approval' || status === 'blocked') return 'badge-warn';
  if (status === 'cancelled') return 'badge-danger';
  return 'badge-neutral';
}

export function TaskBoard({ creds, projectId }: TaskBoardProps) {
  const [tasks, setTasks] = useState<Task[]>([]);
  const [agents, setAgents] = useState<Agent[]>([]);
  const [mode, setMode] = useState<'board' | 'tree'>('board');
  const [nowMs, setNowMs] = useState(Date.now());
  const [error, setError] = useState('');
  const [notice, setNotice] = useState('');

  const [showNew, setShowNew] = useState(false);
  const [title, setTitle] = useState('');
  const [desc, setDesc] = useState('');
  const [caps, setCaps] = useState('');
  const [priority, setPriority] = useState(50);
  const [taskKind, setTaskKind] = useState<TaskKind>('task');
  const [parentTaskId, setParentTaskId] = useState('');

  const [assignTarget, setAssignTarget] = useState<Task | null>(null);
  const [assignOwner, setAssignOwner] = useState('');
  const [assignReviewer, setAssignReviewer] = useState('');

  const [reopenTarget, setReopenTarget] = useState<Task | null>(null);
  const [reopenReason, setReopenReason] = useState('');
  const [reopenDeps, setReopenDeps] = useState(false);

  const canReopen = (t: Task) =>
    t.status === 'in_review' || t.status === 'done' || t.status === 'blocked';

  const openReopenModal = (t: Task) => {
    setReopenTarget(t);
    setReopenReason('');
    setReopenDeps(false);
  };

  const handleReopenSubmit = async (e: FormEvent) => {
    e.preventDefault();
    if (!reopenTarget || !reopenReason.trim()) return;
    setError('');
    setNotice('');
    try {
      const res = await api.reopenTask(creds, reopenTarget.id, reopenReason.trim(), reopenDeps);
      const depNote =
        res.reopened_dependents.length > 0
          ? ` Also reopened ${res.reopened_dependents.length} dependent task(s).`
          : '';
      setReopenTarget(null);
      setReopenReason('');
      setNotice(`Task reopened for rework.${depNote}`);
      await load();
    } catch (err) {
      setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Reopen failed.');
    }
  };

  const [onlyAttention, setOnlyAttention] = useState(false);
  const [commentsTarget, setCommentsTarget] = useState<Task | null>(null);
  const [comments, setComments] = useState<TaskComment[]>([]);
  const [commentsLoading, setCommentsLoading] = useState(false);
  const [commentKind, setCommentKind] = useState<TaskCommentKind>('note');
  const [commentSeverity, setCommentSeverity] = useState<TaskCommentSeverity>('info');
  const [commentBody, setCommentBody] = useState('');

  const attentionCount = tasks.filter((t) => t.needs_human_attention).length;

  const openCommentsModal = async (t: Task) => {
    setCommentsTarget(t);
    setComments([]);
    setCommentKind('note');
    setCommentSeverity('info');
    setCommentBody('');
    setCommentsLoading(true);
    try {
      const resp = await api.listTaskComments(creds, t.id);
      setComments(resp.comments);
    } catch (err) {
      setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Failed to load comments.');
    } finally {
      setCommentsLoading(false);
    }
  };

  const handleCommentSubmit = async (e: FormEvent) => {
    e.preventDefault();
    if (!commentsTarget || !commentBody.trim()) return;
    setError('');
    setNotice('');
    try {
      const resp = await api.createTaskComment(creds, commentsTarget.id, {
        kind: commentKind,
        severity: commentSeverity,
        body_md: commentBody.trim(),
      });
      setComments((prev) => [...prev, resp.comment]);
      setCommentBody('');
      if (resp.escalated) {
        setNotice('Comment posted and task flagged for human attention.');
        setCommentsTarget((prev) =>
          prev
            ? {
                ...prev,
                needs_human_attention: true,
                attention_reason: resp.comment.body_md.slice(0, 240),
              }
            : null,
        );
      } else {
        setNotice('Comment posted.');
      }
      await load();
    } catch (err) {
      setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Failed to post comment.');
    }
  };

  const handleResolveAttention = async (status?: 'open' | 'done') => {
    if (!commentsTarget) return;
    setError('');
    setNotice('');
    try {
      const updated = await api.resolveTaskAttention(creds, commentsTarget.id, {
        note: commentBody.trim() || 'Reviewed and cleared.',
        status,
      });
      setCommentsTarget(updated);
      setCommentBody('');
      setNotice('Human attention flag cleared.');
      const resp = await api.listTaskComments(creds, updated.id);
      setComments(resp.comments);
      await load();
    } catch (err) {
      setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Failed to clear attention flag.');
    }
  };

  const agentLabel = (id?: string) => {
    if (!id) return '';
    const ag = agents.find((a) => a.id === id);
    return ag ? ag.name : `${id.slice(0, 6)}…`;
  };

  const load = async () => {
    setError('');
    try {
      const [resp, agResp] = await Promise.all([
        api.listTasks(creds, projectId),
        api.listAgents(creds).catch(() => ({ agents: [] as Agent[] })),
      ]);
      setTasks(resp.tasks);
      setAgents(agResp.agents);
    } catch (err) {
      setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Failed to load tasks.');
    }
  };

  useEffect(() => {
    void load();
  }, [projectId]);

  useEffect(() => {
    const id = setInterval(() => setNowMs(Date.now()), 1000);
    return () => clearInterval(id);
  }, []);

  const openAssignModal = (t: Task) => {
    setAssignTarget(t);
    setAssignOwner(t.owner_agent_id ?? '');
    setAssignReviewer(t.reviewer_agent_id ?? '');
  };

  const handleAssignSubmit = async (e: FormEvent) => {
    e.preventDefault();
    if (!assignTarget) return;
    setError('');
    setNotice('');
    try {
      await api.assignTask(creds, assignTarget.id, {
        set_owner: true,
        owner_agent_id: assignOwner || null,
        set_reviewer: true,
        reviewer_agent_id: assignReviewer || null,
      });
      setAssignTarget(null);
      setNotice('Assignment updated.');
      await load();
    } catch (err) {
      setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Assign failed.');
    }
  };

  const openCreateModal = (kind: TaskKind = 'task', parentId = '') => {
    setTaskKind(kind);
    setParentTaskId(parentId);
    setTitle('');
    setDesc('');
    setCaps('');
    setPriority(kind === 'epic' ? 80 : 50);
    setShowNew(true);
  };

  const handleCreate = async (e: FormEvent) => {
    e.preventDefault();
    if (!title.trim()) return;
    setError('');
    try {
      await api.createTask(creds, projectId, {
        title: title.trim(),
        description_md: desc.trim(),
        task_kind: taskKind,
        parent_task_id: parentTaskId || undefined,
        required_capabilities: caps
          .split(',')
          .map((s) => s.trim())
          .filter(Boolean),
        priority,
      });
      setTitle('');
      setDesc('');
      setCaps('');
      setParentTaskId('');
      setShowNew(false);
      setNotice(`${taskKind.charAt(0).toUpperCase() + taskKind.slice(1)} created.`);
      await load();
    } catch (err) {
      setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Create task failed.');
    }
  };

  const handleForceRelease = async (taskId: string) => {
    setError('');
    setNotice('');
    try {
      await api.releaseTask(creds, taskId, true);
      setNotice('Lease forcefully released.');
      await load();
    } catch (err) {
      setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Release failed.');
    }
  };

  const handleApprove = async (taskId: string) => {
    setError('');
    setNotice('');
    try {
      await api.approveTask(creds, taskId);
      setNotice('Task approved and queued for execution.');
      await load();
    } catch (err) {
      setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Approve failed.');
    }
  };

  const handleReject = async (taskId: string) => {
    const reason = window.prompt('Optional rejection reason:', 'Off-topic for project goal');
    if (reason === null) return;
    setError('');
    setNotice('');
    try {
      await api.rejectTask(creds, taskId, reason.trim());
      setNotice('Task rejected and cancelled.');
      await load();
    } catch (err) {
      setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Reject failed.');
    }
  };

  const handleCancel = async (taskId: string) => {
    setError('');
    setNotice('');
    try {
      await api.cancelTask(creds, taskId);
      setNotice('Task cancelled.');
      await load();
    } catch (err) {
      setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Cancel failed.');
    }
  };

  const handleConvertToEpic = async (taskId: string) => {
    setError('');
    setNotice('');
    try {
      await api.convertTaskToEpic(creds, taskId);
      setNotice('Task converted to Epic. You can now add tasks or subtasks under it.');
      await load();
    } catch (err) {
      setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Convert to epic failed.');
    }
  };

  const canConvertToEpic = (t: Task) =>
    kindOf(t) === 'task' &&
    !t.active_claim &&
    t.status !== 'done' &&
    t.status !== 'cancelled';

  const childrenByParent = new Map<string, Task[]>();
  for (const t of tasks) {
    if (!t.parent_task_id) continue;
    const list = childrenByParent.get(t.parent_task_id) ?? [];
    list.push(t);
    childrenByParent.set(t.parent_task_id, list);
  }
  const taskIdSet = new Set(tasks.map((t) => t.id));
  const topLevelEpics = tasks.filter(
    (t) => kindOf(t) === 'epic' && (!t.parent_task_id || !taskIdSet.has(t.parent_task_id)),
  );
  const topLevelTasks = tasks.filter(
    (t) => kindOf(t) !== 'epic' && (!t.parent_task_id || !taskIdSet.has(t.parent_task_id)),
  );

  const parentCandidates = tasks.filter(
    (t) => t.status !== 'cancelled' && (taskKind === 'subtask' ? kindOf(t) !== 'subtask' : kindOf(t) === 'epic'),
  );

  const renderTreeNode = (t: Task, depth: number) => {
    const k = kindOf(t);
    const kids = childrenByParent.get(t.id) ?? [];
    const doneKids = kids.filter((c) => c.status === 'done').length;

    return (
      <div
        key={t.id}
        className="panel"
        style={{
          marginLeft: depth * 22,
          padding: 12,
          marginTop: depth === 0 ? 0 : 8,
          borderLeft: k === 'epic' ? '3px solid var(--status-warn)' : undefined,
        }}
      >
        <div className="panel-header" style={{ flexWrap: 'wrap', gap: 8 }}>
          <div className="chip-row" style={{ alignItems: 'center' }}>
            <KindBadge kind={k} />
            <span className="task-title" style={{ margin: 0 }}>{t.title}</span>
            <span className={`badge ${statusBadge(t.status)}`}>{t.status}</span>
            {kids.length > 0 && (
              <span className="chip">{doneKids}/{kids.length} done</span>
            )}
          </div>
          <div className="inline-row" style={{ gap: 6 }}>
            {k === 'epic' && (
              <button
                type="button"
                className="btn btn-secondary btn-sm"
                onClick={() => openCreateModal('task', t.id)}
              >
                + Task
              </button>
            )}
            {k === 'task' && (
              <button
                type="button"
                className="btn btn-secondary btn-sm"
                onClick={() => openCreateModal('subtask', t.id)}
              >
                + Subtask
              </button>
            )}
            {canConvertToEpic(t) && (
              <button
                type="button"
                className="btn btn-secondary btn-sm"
                onClick={() => void handleConvertToEpic(t.id)}
              >
                Make Epic
              </button>
            )}
            <button
              type="button"
              className="btn btn-secondary btn-sm"
              onClick={() => openAssignModal(t)}
            >
              Assign
            </button>
            {canReopen(t) && (
              <button
                type="button"
                className="btn btn-secondary btn-sm"
                onClick={() => openReopenModal(t)}
              >
                {t.status === 'in_review' ? 'Request Rework' : 'Reopen'}
              </button>
            )}
            {t.status === 'pending_approval' && (
              <button
                type="button"
                className="btn btn-primary btn-sm"
                onClick={() => void handleApprove(t.id)}
              >
                Approve
              </button>
            )}
          </div>
        </div>
        {(t.owner_agent_id ||
          t.reviewer_agent_id ||
          t.required_capabilities.length > 0 ||
          (t.depends_on_task_ids && t.depends_on_task_ids.length > 0)) && (
          <div className="chip-row" style={{ marginTop: 6 }}>
            {t.owner_agent_id && (
              <span className="chip">owner:{agentLabel(t.owner_agent_id)}</span>
            )}
            {t.reviewer_agent_id && (
              <span className="chip">rev:{agentLabel(t.reviewer_agent_id)}</span>
            )}
            {t.required_capabilities.map((c) => (
              <span key={c} className="chip">{c}</span>
            ))}
            {t.depends_on_task_ids?.map((dep) => (
              <span key={dep} className="chip">dep:{dep.slice(0, 6)}</span>
            ))}
          </div>
        )}
        {kids.length > 0 && (
          <div style={{ marginTop: 8 }}>
            {kids.map((child) => renderTreeNode(child, depth + 1))}
          </div>
        )}
      </div>
    );
  };

  return (
    <div>
      <header className="page-header">
        <div>
          <h1>Task Board</h1>
          <p className="page-desc">
            Supports <code className="mono">epic → task → subtask</code> streams, atomic leases, and dependencies.
          </p>
        </div>
        <div className="inline-row">
          <button
            id="btn-view-board"
            type="button"
            className={`btn btn-sm ${mode === 'board' ? 'btn-primary' : 'btn-secondary'}`}
            onClick={() => setMode('board')}
          >
            Board
          </button>
          <button
            id="btn-view-tree"
            type="button"
            className={`btn btn-sm ${mode === 'tree' ? 'btn-primary' : 'btn-secondary'}`}
            onClick={() => setMode('tree')}
          >
            Epics &amp; Tree
          </button>
          <button
            id="btn-refresh-tasks"
            type="button"
            className="btn btn-secondary"
            onClick={() => void load()}
          >
            Refresh
          </button>
          <button
            id="btn-filter-attention"
            type="button"
            className={onlyAttention ? 'btn btn-danger' : 'btn btn-secondary'}
            onClick={() => setOnlyAttention((v) => !v)}
          >
            Needs Attention{attentionCount > 0 ? ` (${attentionCount})` : ''}
          </button>
          <button
            id="btn-new-epic"
            type="button"
            className="btn btn-secondary"
            onClick={() => openCreateModal('epic')}
          >
            New Epic
          </button>
          <button
            id="btn-new-task"
            type="button"
            className="btn btn-primary"
            onClick={() => openCreateModal('task')}
          >
            New Task
          </button>
        </div>
      </header>

      {error && <div className="alert alert-danger">{error}</div>}
      {notice && <div className="alert alert-ok">{notice}</div>}

      {mode === 'tree' ? (
        <div className="stack">
          {tasks.length === 0 ? (
            <div className="panel empty-state">
              No tasks or epics yet. Click <strong>New Epic</strong> to plan a top-level stream.
            </div>
          ) : (
            <>
              {topLevelEpics.length > 0 && (
                <section className="stack" style={{ gap: 10 }}>
                  <h2 className="panel-title" style={{ margin: 0 }}>
                    Epics ({topLevelEpics.length})
                  </h2>
                  {topLevelEpics.map((ep) => renderTreeNode(ep, 0))}
                </section>
              )}
              {topLevelTasks.length > 0 && (
                <section className="stack" style={{ gap: 10, marginTop: topLevelEpics.length > 0 ? 12 : 0 }}>
                  <h2 className="panel-title" style={{ margin: 0 }}>
                    Standalone Tasks ({topLevelTasks.length})
                  </h2>
                  {topLevelTasks.map((tk) => renderTreeNode(tk, 0))}
                </section>
              )}
            </>
          )}
        </div>
      ) : (
        <div className="kanban-grid">
          {COLUMNS.map((col) => {
            const items = tasks.filter(
              (t) => t.status === col.key && (!onlyAttention || t.needs_human_attention),
            );
            return (
              <section key={col.key} className="kanban-col" aria-label={col.label}>
                <div className="kanban-col-header">
                  <span>{col.label}</span>
                  <span className="badge badge-neutral">{items.length}</span>
                </div>
                {items.length === 0 ? (
                  <div style={{ fontSize: 12, color: 'var(--text-muted)', padding: '8px 4px' }}>
                    No tasks
                  </div>
                ) : (
                  items.map((t) => (
                    <article key={t.id} className="task-item">
                      <div className="chip-row" style={{ marginBottom: 4 }}>
                        <KindBadge kind={kindOf(t)} />
                        {kindOf(t) === 'epic' && (
                          <span className="chip">
                            {(childrenByParent.get(t.id) ?? []).length} items
                          </span>
                        )}
                      </div>
                      <div className="task-title">{t.title}</div>
                      <div className="task-meta">
                        <span>P{t.priority} · r{t.revision}</span>
                        {t.active_claim && (
                          <span
                            className={`badge ${
                              formatLease(t.active_claim.lease_expires_at, nowMs) === 'expired'
                                ? 'badge-danger'
                                : 'badge-info'
                            }`}
                          >
                            {formatLease(t.active_claim.lease_expires_at, nowMs)}
                          </span>
                        )}
                      </div>
                      {(t.owner_agent_id ||
                        t.reviewer_agent_id ||
                        t.required_capabilities.length > 0 ||
                        (t.depends_on_task_ids && t.depends_on_task_ids.length > 0)) && (
                        <div className="chip-row">
                          {t.owner_agent_id && (
                            <span className="chip">owner:{agentLabel(t.owner_agent_id)}</span>
                          )}
                          {t.reviewer_agent_id && (
                            <span className="chip">rev:{agentLabel(t.reviewer_agent_id)}</span>
                          )}
                          {t.needs_human_attention && (
                            <span className="badge badge-danger">Needs Human</span>
                          )}
                          {(t.rework_count ?? 0) > 0 && (
                            <span className="chip">rework:{t.rework_count}/3</span>
                          )}
                          {t.required_capabilities.map((c) => (
                            <span key={c} className="chip">{c}</span>
                          ))}
                          {t.depends_on_task_ids?.map((dep) => (
                            <span key={dep} className="chip">dep:{dep.slice(0, 6)}</span>
                          ))}
                        </div>
                      )}
                      {t.needs_human_attention && t.attention_reason && (
                        <div className="task-meta" style={{ color: 'var(--status-danger)', fontSize: 11.5 }}>
                          Escalated: {t.attention_reason}
                        </div>
                      )}
                      {t.status === 'open' && t.rejection_reason && (
                        <div className="task-meta" style={{ color: 'var(--status-warn)', fontSize: 11.5 }}>
                          Rework: {t.rejection_reason}
                        </div>
                      )}
                      {(t.status === 'pending_approval' || t.status === 'claimed' || t.status === 'open' || t.status === 'blocked' || canReopen(t) || t.status === 'done') && (
                        <div className="task-actions">
                          {t.status === 'pending_approval' && (
                            <>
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
                            </>
                          )}
                          {canConvertToEpic(t) && (
                            <button
                              type="button"
                              className="btn btn-secondary btn-sm"
                              onClick={() => void handleConvertToEpic(t.id)}
                            >
                              Make Epic
                            </button>
                          )}
                          <button
                            type="button"
                            className="btn btn-secondary btn-sm"
                            onClick={() => openAssignModal(t)}
                          >
                            Assign
                          </button>
                          <button
                            type="button"
                            className="btn btn-secondary btn-sm"
                            onClick={() => void openCommentsModal(t)}
                          >
                            Comments
                          </button>
                          {canReopen(t) && (
                            <button
                              type="button"
                              className="btn btn-secondary btn-sm"
                              onClick={() => openReopenModal(t)}
                            >
                              {t.status === 'in_review' ? 'Request Rework' : 'Reopen'}
                            </button>
                          )}
                          {kindOf(t) === 'epic' && (
                            <button
                              type="button"
                              className="btn btn-secondary btn-sm"
                              onClick={() => openCreateModal('task', t.id)}
                            >
                              + Task
                            </button>
                          )}
                          {t.active_claim && (
                            <button
                              type="button"
                              className="btn btn-secondary btn-sm"
                              onClick={() => void handleForceRelease(t.id)}
                            >
                              Force Release
                            </button>
                          )}
                          {t.status !== 'pending_approval' && t.status !== 'done' && (
                            <button
                              type="button"
                              className="btn btn-danger btn-sm"
                              onClick={() => void handleCancel(t.id)}
                            >
                              Cancel
                            </button>
                          )}
                        </div>
                      )}
                    </article>
                  ))
                )}
              </section>
            );
          })}
        </div>
      )}

      {showNew && (
        <div className="modal-backdrop" role="dialog" aria-modal="true" aria-labelledby="new-task-title">
          <div className="modal-card">
            <div className="modal-header">
              <h2 id="new-task-title">
                Create {taskKind === 'epic' ? 'Epic' : taskKind === 'subtask' ? 'Subtask' : 'Task'}
              </h2>
              <button
                type="button"
                className="btn btn-secondary btn-sm"
                onClick={() => setShowNew(false)}
              >
                Close
              </button>
            </div>
            <form onSubmit={handleCreate}>
              <div className="inline-row">
                <div className="field" style={{ flex: 1 }}>
                  <label htmlFor="task-kind">Type</label>
                  <select
                    id="task-kind"
                    className="select"
                    value={taskKind}
                    onChange={(e) => setTaskKind(e.target.value as TaskKind)}
                  >
                    <option value="epic">epic (stream container)</option>
                    <option value="task">task</option>
                    <option value="subtask">subtask</option>
                  </select>
                </div>
                <div className="field" style={{ flex: 2 }}>
                  <label htmlFor="task-parent">Parent (optional)</label>
                  <select
                    id="task-parent"
                    className="select"
                    value={parentTaskId}
                    onChange={(e) => setParentTaskId(e.target.value)}
                  >
                    <option value="">None (top-level)</option>
                    {parentCandidates.map((p) => (
                      <option key={p.id} value={p.id}>
                        [{kindOf(p)}] {p.title}
                      </option>
                    ))}
                  </select>
                </div>
              </div>
              <div className="field">
                <label htmlFor="task-title">Title</label>
                <input
                  id="task-title"
                  className="input"
                  value={title}
                  onChange={(e) => setTitle(e.target.value)}
                  required
                />
              </div>
              <div className="field">
                <label htmlFor="task-desc">Description (Markdown)</label>
                <textarea
                  id="task-desc"
                  className="textarea"
                  value={desc}
                  onChange={(e) => setDesc(e.target.value)}
                />
              </div>
              <div className="inline-row">
                <div className="field" style={{ flex: 2 }}>
                  <label htmlFor="task-caps">Required Capabilities</label>
                  <input
                    id="task-caps"
                    className="input mono"
                    placeholder="linux, go, testing"
                    value={caps}
                    onChange={(e) => setCaps(e.target.value)}
                  />
                </div>
                <div className="field" style={{ flex: 1 }}>
                  <label htmlFor="task-prio">Priority</label>
                  <input
                    id="task-prio"
                    type="number"
                    className="input"
                    value={priority}
                    onChange={(e) => setPriority(Number(e.target.value))}
                  />
                </div>
              </div>
              <button type="submit" className="btn btn-primary btn-block">
                Create {taskKind === 'epic' ? 'Epic' : taskKind === 'subtask' ? 'Subtask' : 'Open Task'}
              </button>
            </form>
          </div>
        </div>
      )}

      {assignTarget && (
        <div className="modal-backdrop" role="dialog" aria-modal="true" aria-labelledby="assign-modal-title">
          <div className="modal-card">
            <div className="modal-header">
              <h2 id="assign-modal-title">Assign Owner &amp; Reviewer</h2>
              <button
                type="button"
                className="btn btn-secondary btn-sm"
                onClick={() => setAssignTarget(null)}
              >
                Close
              </button>
            </div>
            <p className="page-desc" style={{ marginTop: 0 }}>{assignTarget.title}</p>
            <form onSubmit={handleAssignSubmit}>
              <div className="field">
                <label htmlFor="assign-owner">Owner (can manage &amp; reassign)</label>
                <select
                  id="assign-owner"
                  className="select"
                  value={assignOwner}
                  onChange={(e) => setAssignOwner(e.target.value)}
                >
                  <option value="">Unassigned</option>
                  {agents.map((a) => (
                    <option key={a.id} value={a.id}>
                      {a.name} ({a.id.slice(0, 8)})
                    </option>
                  ))}
                </select>
              </div>
              <div className="field">
                <label htmlFor="assign-reviewer">Reviewer (read-only on task definitions)</label>
                <select
                  id="assign-reviewer"
                  className="select"
                  value={assignReviewer}
                  onChange={(e) => setAssignReviewer(e.target.value)}
                >
                  <option value="">Unassigned</option>
                  {agents.map((a) => (
                    <option key={a.id} value={a.id}>
                      {a.name} ({a.id.slice(0, 8)})
                    </option>
                  ))}
                </select>
              </div>
              <button id="btn-save-assignment" type="submit" className="btn btn-primary btn-block">
                Save Assignment
              </button>
            </form>
          </div>
        </div>
      )}

      {reopenTarget && (
        <div className="modal-backdrop" role="dialog" aria-modal="true" aria-labelledby="reopen-modal-title">
          <div className="modal-card">
            <div className="modal-header">
              <h2 id="reopen-modal-title">
                {reopenTarget.status === 'in_review' ? 'Request Rework' : 'Reopen Task'}
              </h2>
              <button
                type="button"
                className="btn btn-secondary btn-sm"
                onClick={() => setReopenTarget(null)}
              >
                Close
              </button>
            </div>
            <p className="page-desc" style={{ marginTop: 0 }}>{reopenTarget.title}</p>
            <form onSubmit={handleReopenSubmit}>
              <div className="field">
                <label htmlFor="reopen-reason">What needs to be fixed or changed?</label>
                <textarea
                  id="reopen-reason"
                  className="textarea"
                  placeholder="Describe missing requirements, failing checks, or updated spec…"
                  value={reopenReason}
                  onChange={(e) => setReopenReason(e.target.value)}
                  required
                />
              </div>
              <label className="inline-row" style={{ marginBottom: 14, fontSize: 13, cursor: 'pointer' }}>
                <input
                  id="chk-reopen-dependents"
                  type="checkbox"
                  checked={reopenDeps}
                  onChange={(e) => setReopenDeps(e.target.checked)}
                />
                <span>Also reopen done / in-review dependent tasks</span>
              </label>
              <button id="btn-confirm-reopen" type="submit" className="btn btn-primary btn-block">
                Reopen for Rework
              </button>
            </form>
          </div>
        </div>
      )}

      {commentsTarget && (
        <div className="modal-backdrop" role="dialog" aria-modal="true" aria-labelledby="comments-modal-title">
          <div className="modal-card" style={{ maxWidth: 640 }}>
            <div className="modal-header">
              <h2 id="comments-modal-title">Review Comments &amp; Escalations</h2>
              <button
                type="button"
                className="btn btn-secondary btn-sm"
                onClick={() => setCommentsTarget(null)}
              >
                Close
              </button>
            </div>
            <p className="page-desc" style={{ marginTop: 0 }}>
              <strong>{commentsTarget.title}</strong>
              {commentsTarget.needs_human_attention && (
                <span className="badge badge-danger" style={{ marginLeft: 8 }}>Needs Human</span>
              )}
              {(commentsTarget.rework_count ?? 0) > 0 && (
                <span className="chip" style={{ marginLeft: 6 }}>
                  rework:{commentsTarget.rework_count}/3
                </span>
              )}
            </p>
            {commentsTarget.needs_human_attention && commentsTarget.attention_reason && (
              <div className="alert alert-danger" style={{ marginBottom: 12 }}>
                <div><strong>Escalation reason:</strong> {commentsTarget.attention_reason}</div>
                <div className="inline-row" style={{ marginTop: 8, gap: 8 }}>
                  <button
                    type="button"
                    className="btn btn-secondary btn-sm"
                    onClick={() => void handleResolveAttention('open')}
                  >
                    Clear &amp; Re-queue Open
                  </button>
                  <button
                    type="button"
                    className="btn btn-primary btn-sm"
                    onClick={() => void handleResolveAttention('done')}
                  >
                    Clear &amp; Mark Done
                  </button>
                  <button
                    type="button"
                    className="btn btn-secondary btn-sm"
                    onClick={() => void handleResolveAttention()}
                  >
                    Clear Flag Only
                  </button>
                </div>
              </div>
            )}
            <div className="stack" style={{ maxHeight: 260, overflowY: 'auto', marginBottom: 14, gap: 8 }}>
              {commentsLoading ? (
                <div style={{ fontSize: 13, color: 'var(--text-muted)' }}>Loading comments…</div>
              ) : comments.length === 0 ? (
                <div style={{ fontSize: 13, color: 'var(--text-muted)' }}>
                  No review comments yet.
                </div>
              ) : (
                comments.map((cm) => (
                  <div
                    key={cm.id}
                    className="panel"
                    style={{
                      padding: 10,
                      borderColor:
                        cm.severity === 'blocker' || cm.kind === 'needs_human'
                          ? 'var(--status-danger)'
                          : undefined,
                    }}
                  >
                    <div className="inline-row" style={{ justifyContent: 'space-between', marginBottom: 4 }}>
                      <div className="inline-row" style={{ gap: 6 }}>
                        <span className="chip">{cm.kind}</span>
                        <span
                          className={
                            cm.severity === 'blocker'
                              ? 'badge badge-danger'
                              : cm.severity === 'warning'
                                ? 'badge badge-warn'
                                : 'badge badge-neutral'
                          }
                        >
                          {cm.severity}
                        </span>
                        {cm.author_agent_id && (
                          <span style={{ fontSize: 11.5, color: 'var(--text-muted)' }}>
                            {agentLabel(cm.author_agent_id)}
                          </span>
                        )}
                      </div>
                      <span style={{ fontSize: 11, color: 'var(--text-muted)' }}>
                        {new Date(cm.created_at).toLocaleString()}
                      </span>
                    </div>
                    <div style={{ fontSize: 13, whiteSpace: 'pre-wrap' }}>{cm.body_md}</div>
                  </div>
                ))
              )}
            </div>
            <form onSubmit={handleCommentSubmit}>
              <div className="inline-row" style={{ gap: 10, marginBottom: 10 }}>
                <div className="field" style={{ flex: 1, marginBottom: 0 }}>
                  <label htmlFor="comment-kind">Kind</label>
                  <select
                    id="comment-kind"
                    className="select"
                    value={commentKind}
                    onChange={(e) => setCommentKind(e.target.value as TaskCommentKind)}
                  >
                    <option value="note">note</option>
                    <option value="review_approved">review_approved</option>
                    <option value="changes_requested">changes_requested</option>
                    <option value="issue_found">issue_found</option>
                    <option value="needs_human">needs_human (escalates)</option>
                  </select>
                </div>
                <div className="field" style={{ flex: 1, marginBottom: 0 }}>
                  <label htmlFor="comment-severity">Severity</label>
                  <select
                    id="comment-severity"
                    className="select"
                    value={commentSeverity}
                    onChange={(e) => setCommentSeverity(e.target.value as TaskCommentSeverity)}
                  >
                    <option value="info">info</option>
                    <option value="warning">warning</option>
                    <option value="blocker">blocker (escalates)</option>
                  </select>
                </div>
              </div>
              <div className="field">
                <label htmlFor="comment-body">Review note / finding</label>
                <textarea
                  id="comment-body"
                  className="textarea"
                  placeholder="Describe what was checked, what was missed, or why a human decision is needed…"
                  value={commentBody}
                  onChange={(e) => setCommentBody(e.target.value)}
                  required
                />
              </div>
              <button id="btn-post-comment" type="submit" className="btn btn-primary btn-block">
                Post Comment
              </button>
            </form>
          </div>
        </div>
      )}
    </div>
  );
}
