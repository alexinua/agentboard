import { useEffect, useState, type FormEvent } from 'react';
import { api, ApiError, type SessionCreds, type Task } from '../api/client';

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

export function TaskBoard({ creds, projectId }: TaskBoardProps) {
  const [tasks, setTasks] = useState<Task[]>([]);
  const [nowMs, setNowMs] = useState(Date.now());
  const [error, setError] = useState('');
  const [notice, setNotice] = useState('');
  const [showNew, setShowNew] = useState(false);
  const [title, setTitle] = useState('');
  const [desc, setDesc] = useState('');
  const [caps, setCaps] = useState('');
  const [priority, setPriority] = useState(50);

  const load = async () => {
    setError('');
    try {
      const resp = await api.listTasks(creds, projectId);
      setTasks(resp.tasks);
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

  const handleCreate = async (e: FormEvent) => {
    e.preventDefault();
    if (!title.trim()) return;
    setError('');
    try {
      await api.createTask(creds, projectId, {
        title: title.trim(),
        description_md: desc.trim(),
        required_capabilities: caps
          .split(',')
          .map((s) => s.trim())
          .filter(Boolean),
        priority,
      });
      setTitle('');
      setDesc('');
      setCaps('');
      setShowNew(false);
      setNotice('Task created.');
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

  return (
    <div>
      <header className="page-header">
        <div>
          <h1>Task Board</h1>
          <p className="page-desc">
            Atomic leases with live countdowns, dependency tags, and human override controls.
          </p>
        </div>
        <div className="inline-row">
          <button
            id="btn-refresh-tasks"
            type="button"
            className="btn btn-secondary"
            onClick={() => void load()}
          >
            Refresh
          </button>
          <button
            id="btn-new-task"
            type="button"
            className="btn btn-primary"
            onClick={() => setShowNew(true)}
          >
            New Task
          </button>
        </div>
      </header>

      {error && <div className="alert alert-danger">{error}</div>}
      {notice && <div className="alert alert-ok">{notice}</div>}

      <div className="kanban-grid">
        {COLUMNS.map((col) => {
          const items = tasks.filter((t) => t.status === col.key);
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
                    {(t.required_capabilities.length > 0 ||
                      (t.depends_on_task_ids && t.depends_on_task_ids.length > 0)) && (
                      <div className="chip-row">
                        {t.required_capabilities.map((c) => (
                          <span key={c} className="chip">{c}</span>
                        ))}
                        {t.depends_on_task_ids?.map((dep) => (
                          <span key={dep} className="chip">dep:{dep.slice(0, 6)}</span>
                        ))}
                      </div>
                    )}
                    {(t.status === 'pending_approval' || t.status === 'claimed' || t.status === 'open' || t.status === 'blocked') && (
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
                        {t.active_claim && (
                          <button
                            type="button"
                            className="btn btn-secondary btn-sm"
                            onClick={() => void handleForceRelease(t.id)}
                          >
                            Force Release
                          </button>
                        )}
                        {t.status !== 'pending_approval' && (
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

      {showNew && (
        <div className="modal-backdrop" role="dialog" aria-modal="true" aria-labelledby="new-task-title">
          <div className="modal-card">
            <div className="modal-header">
              <h2 id="new-task-title">Create Task</h2>
              <button
                type="button"
                className="btn btn-secondary btn-sm"
                onClick={() => setShowNew(false)}
              >
                Close
              </button>
            </div>
            <form onSubmit={handleCreate}>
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
                Create Open Task
              </button>
            </form>
          </div>
        </div>
      )}
    </div>
  );
}
