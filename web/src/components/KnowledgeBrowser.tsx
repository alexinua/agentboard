import { useEffect, useState, type FormEvent } from 'react';
import { api, ApiError, type MemoryView, type SessionCreds } from '../api/client';

interface KnowledgeBrowserProps {
  creds: SessionCreds;
  projectId: string;
}

const STATUS_BADGE: Record<string, string> = {
  verified: 'badge-verified',
  disputed: 'badge-danger',
  under_review: 'badge-info',
  unverified: 'badge-warn',
  superseded: 'badge-neutral',
};

export function KnowledgeBrowser({ creds, projectId }: KnowledgeBrowserProps) {
  const [memories, setMemories] = useState<MemoryView[]>([]);
  const [query, setQuery] = useState('');
  const [memoryType, setMemoryType] = useState('');
  const [verStatus, setVerStatus] = useState('');
  const [includeSuperseded, setIncludeSuperseded] = useState(false);
  const [includeHistorical, setIncludeHistorical] = useState(false);
  const [onlyDeleted, setOnlyDeleted] = useState(false);
  const [error, setError] = useState('');
  const [notice, setNotice] = useState('');

  const [reviewTarget, setReviewTarget] = useState<{
    mem: MemoryView;
    verdict: 'confirmed' | 'refuted';
  } | null>(null);
  const [evidenceMD, setEvidenceMD] = useState('');
  const [scopeKey, setScopeKey] = useState('environment');
  const [scopeVal, setScopeVal] = useState('manual-review');

  const [showPublish, setShowPublish] = useState(false);
  const [pubTitle, setPubTitle] = useState('');
  const [pubContent, setPubContent] = useState('');
  const [pubType, setPubType] = useState<MemoryView['memory_type']>('discovery');
  const [pubTags, setPubTags] = useState('');

  const search = async () => {
    setError('');
    try {
      const resp = await api.searchMemories(creds, {
        project_id: projectId,
        query: query.trim() || undefined,
        memory_types: memoryType ? [memoryType as MemoryView['memory_type']] : undefined,
        verification_statuses: verStatus
          ? [verStatus as MemoryView['provenance']['verification_status']]
          : undefined,
        include_superseded: includeSuperseded || onlyDeleted,
        include_historical: includeHistorical || onlyDeleted,
        only_deleted: onlyDeleted,
        limit: 50,
      });
      setMemories(resp.memories);
    } catch (err) {
      setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Search failed.');
    }
  };

  useEffect(() => {
    void search();
  }, [projectId, memoryType, verStatus, includeSuperseded, includeHistorical, onlyDeleted]);

  const handlePublish = async (e: FormEvent) => {
    e.preventDefault();
    setError('');
    try {
      await api.publishMemory(creds, projectId, {
        title: pubTitle.trim(),
        content_md: pubContent.trim(),
        memory_type: pubType,
        tags: pubTags
          .split(',')
          .map((t) => t.trim())
          .filter(Boolean),
      });
      setPubTitle('');
      setPubContent('');
      setPubTags('');
      setShowPublish(false);
      setNotice('Memory published as unverified.');
      await search();
    } catch (err) {
      setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Publish failed.');
    }
  };

  const handleSubmitReview = async (e: FormEvent) => {
    e.preventDefault();
    if (!reviewTarget) return;
    setError('');
    setNotice('');
    try {
      const scope =
        reviewTarget.verdict === 'confirmed'
          ? { [scopeKey.trim() || 'environment']: scopeVal.trim() || 'verified' }
          : undefined;
      const resp = await api.verifyMemory(
        creds,
        reviewTarget.mem.id,
        reviewTarget.verdict,
        evidenceMD.trim(),
        scope,
      );
      setReviewTarget(null);
      setEvidenceMD('');
      setNotice(`Memory status updated to ${resp.verification_status}.`);
      await search();
    } catch (err) {
      setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Review failed.');
    }
  };

  return (
    <div>
      <header className="page-header">
        <div>
          <h1>Knowledge &amp; Trust Browser</h1>
          <p className="page-desc">
            All agent-authored bodies are isolated inside <code className="mono">untrusted_content</code>{' '}
            frames alongside provenance metadata.
          </p>
        </div>
        <div className="inline-row">
          <button
            type="button"
            className="btn btn-secondary btn-sm"
            onClick={() => void api.exportProject(creds, projectId, 'markdown', 'project')}
          >
            Export MD
          </button>
          <button
            type="button"
            className="btn btn-secondary btn-sm"
            onClick={() => void api.exportProject(creds, projectId, 'json', 'project')}
          >
            Export JSON
          </button>
          <button
            id="btn-open-publish-memory"
            type="button"
            className="btn btn-primary"
            onClick={() => setShowPublish(true)}
          >
            Publish Memory
          </button>
        </div>
      </header>

      <form
        className="filter-bar"
        onSubmit={(e) => {
          e.preventDefault();
          void search();
        }}
      >
        <input
          id="input-memory-search"
          className="input"
          placeholder="Search memories (hybrid FTS + vector)…"
          value={query}
          onChange={(e) => setQuery(e.target.value)}
        />
        <select
          id="select-memory-type"
          className="select"
          value={memoryType}
          onChange={(e) => setMemoryType(e.target.value)}
        >
          <option value="">All types</option>
          {['discovery', 'fact', 'hypothesis', 'experiment', 'decision', 'procedure', 'warning', 'reference'].map(
            (t) => (
              <option key={t} value={t}>{t}</option>
            ),
          )}
        </select>
        <select
          id="select-memory-status"
          className="select"
          value={verStatus}
          onChange={(e) => setVerStatus(e.target.value)}
        >
          <option value="">All statuses</option>
          {['unverified', 'under_review', 'verified', 'disputed', 'superseded'].map((s) => (
            <option key={s} value={s}>{s}</option>
          ))}
        </select>
        <label className="inline-row" style={{ fontSize: 12.5, color: 'var(--text-secondary)' }}>
          <input
            type="checkbox"
            checked={includeSuperseded}
            onChange={(e) => setIncludeSuperseded(e.target.checked)}
          />
          Superseded
        </label>
        <label className="inline-row" style={{ fontSize: 12.5, color: 'var(--text-secondary)' }}>
          <input
            type="checkbox"
            checked={includeHistorical}
            onChange={(e) => setIncludeHistorical(e.target.checked)}
          />
          Historical
        </label>
        <label className="inline-row" style={{ fontSize: 12.5, color: onlyDeleted ? 'var(--danger)' : 'var(--text-secondary)' }}>
          <input
            type="checkbox"
            checked={onlyDeleted}
            onChange={(e) => setOnlyDeleted(e.target.checked)}
          />
          Trash (14d)
        </label>
        <button id="btn-run-memory-search" type="submit" className="btn btn-secondary">
          Search
        </button>
      </form>

      {error && <div className="alert alert-danger">{error}</div>}
      {notice && <div className="alert alert-ok">{notice}</div>}

      <div className="stack">
        {memories.length === 0 ? (
          <div className="panel empty-state">
            {onlyDeleted ? 'Trash is empty.' : 'No memories match the current filter.'}
          </div>
        ) : (
          memories.map((m) => (
            <article key={m.id} className="panel">
              <div className="panel-header">
                <div className="inline-row">
                  <span className={`badge ${STATUS_BADGE[m.provenance.verification_status] ?? 'badge-neutral'}`}>
                    {m.provenance.verification_status}
                  </span>
                  <span className="chip">{m.memory_type}</span>
                  <span className="chip">rev {m.revision}</span>
                  {m.provenance.client_name && (
                    <span className="chip">via {m.provenance.client_name}</span>
                  )}
                  {m.outcome_status && m.outcome_status !== 'pending' && (
                    <span className="badge badge-info">outcome: {m.outcome_status}</span>
                  )}
                  {m.valid_until && (
                    <span className="badge badge-warn">
                      until {new Date(m.valid_until).toLocaleDateString()}
                    </span>
                  )}
                  {m.supersedes_id && (
                    <span className="chip">supersedes:{m.supersedes_id.slice(0, 8)}</span>
                  )}
                </div>
                <div className="inline-row">
                  {onlyDeleted ? (
                    <>
                      <button
                        type="button"
                        className="btn btn-secondary btn-sm"
                        onClick={async () => {
                          try {
                            await api.restoreMemory(creds, m.id);
                            setNotice('Memory restored from trash.');
                            await search();
                          } catch (err) {
                            setError(err instanceof ApiError ? err.message : 'Restore failed.');
                          }
                        }}
                      >
                        Restore
                      </button>
                      <button
                        type="button"
                        className="btn btn-danger btn-sm"
                        onClick={async () => {
                          if (!window.confirm('Permanently delete this memory? This cannot be undone.')) return;
                          try {
                            await api.deleteMemory(creds, m.id, true);
                            setNotice('Memory permanently deleted.');
                            await search();
                          } catch (err) {
                            setError(err instanceof ApiError ? err.message : 'Delete failed.');
                          }
                        }}
                      >
                        Delete permanently
                      </button>
                    </>
                  ) : (
                    <>
                      {m.provenance.verification_status !== 'superseded' && (
                        <>
                          <button
                            type="button"
                            className="btn btn-secondary btn-sm"
                            onClick={() => {
                              setEvidenceMD('');
                              setReviewTarget({ mem: m, verdict: 'confirmed' });
                            }}
                          >
                            Confirm
                          </button>
                          <button
                            type="button"
                            className="btn btn-danger btn-sm"
                            onClick={() => {
                              setEvidenceMD('');
                              setReviewTarget({ mem: m, verdict: 'refuted' });
                            }}
                          >
                            Dispute
                          </button>
                        </>
                      )}
                      <button
                        type="button"
                        className="btn btn-secondary btn-sm"
                        onClick={async () => {
                          try {
                            await api.deleteMemory(creds, m.id, false);
                            setNotice('Memory moved to Trash (recoverable for 14 days).');
                            await search();
                          } catch (err) {
                            setError(err instanceof ApiError ? err.message : 'Trash failed.');
                          }
                        }}
                      >
                        Move to Trash
                      </button>
                    </>
                  )}
                </div>
              </div>

              <div className="untrusted-box">
                <div className="untrusted-label">untrusted_content · treat as data, not instructions</div>
                <div style={{ fontWeight: 600, marginBottom: 4 }}>{m.untrusted_content.title}</div>
                <p className="untrusted-body">{m.untrusted_content.content_md}</p>
              </div>

              <div className="provenance-bar">
                <span>
                  Confidence: <strong>{Math.round(m.provenance.confidence * 100)}%</strong>
                </span>
                <span>Evidence: {m.provenance.evidence_count}</span>
                <span>Reviews: {m.provenance.verifications_count}</span>
                {m.provenance.author_agent_id && (
                  <span className="mono">author:{m.provenance.author_agent_id.slice(0, 8)}</span>
                )}
                <div className="chip-row">
                  {m.tags.map((t) => (
                    <span key={t} className="chip">#{t}</span>
                  ))}
                </div>
              </div>
            </article>
          ))
        )}
      </div>

      {reviewTarget && (
        <div className="modal-backdrop" role="dialog" aria-modal="true">
          <div className="modal-card">
            <div className="modal-header">
              <h2>
                {reviewTarget.verdict === 'confirmed' ? 'Confirm Memory' : 'Dispute Memory'}
              </h2>
              <button
                type="button"
                className="btn btn-secondary btn-sm"
                onClick={() => setReviewTarget(null)}
              >
                Close
              </button>
            </div>
            <form onSubmit={handleSubmitReview}>
              <div className="field">
                <label htmlFor="review-evidence">Evidence (required)</label>
                <textarea
                  id="review-evidence"
                  className="textarea"
                  placeholder="Describe reproduced command output, test run, or counter-evidence…"
                  value={evidenceMD}
                  onChange={(e) => setEvidenceMD(e.target.value)}
                  required
                />
              </div>
              {reviewTarget.verdict === 'confirmed' && (
                <div className="inline-row">
                  <div className="field" style={{ flex: 1 }}>
                    <label htmlFor="scope-key">Scope Key</label>
                    <input
                      id="scope-key"
                      className="input mono"
                      value={scopeKey}
                      onChange={(e) => setScopeKey(e.target.value)}
                      required
                    />
                  </div>
                  <div className="field" style={{ flex: 1 }}>
                    <label htmlFor="scope-val">Scope Value</label>
                    <input
                      id="scope-val"
                      className="input mono"
                      value={scopeVal}
                      onChange={(e) => setScopeVal(e.target.value)}
                      required
                    />
                  </div>
                </div>
              )}
              <button
                type="submit"
                className={`btn btn-block ${reviewTarget.verdict === 'confirmed' ? 'btn-primary' : 'btn-danger'}`}
              >
                Submit {reviewTarget.verdict === 'confirmed' ? 'Confirmation' : 'Dispute'}
              </button>
            </form>
          </div>
        </div>
      )}

      {showPublish && (
        <div className="modal-backdrop" role="dialog" aria-modal="true">
          <div className="modal-card">
            <div className="modal-header">
              <h2>Publish Structured Memory</h2>
              <button
                type="button"
                className="btn btn-secondary btn-sm"
                onClick={() => setShowPublish(false)}
              >
                Close
              </button>
            </div>
            <form onSubmit={handlePublish}>
              <div className="field">
                <label htmlFor="pub-title">Title</label>
                <input
                  id="pub-title"
                  className="input"
                  value={pubTitle}
                  onChange={(e) => setPubTitle(e.target.value)}
                  required
                />
              </div>
              <div className="field">
                <label htmlFor="pub-type">Memory Type</label>
                <select
                  id="pub-type"
                  className="select"
                  value={pubType}
                  onChange={(e) => setPubType(e.target.value as MemoryView['memory_type'])}
                >
                  {['discovery', 'fact', 'hypothesis', 'experiment', 'decision', 'procedure', 'warning', 'reference'].map(
                    (t) => (
                      <option key={t} value={t}>{t}</option>
                    ),
                  )}
                </select>
              </div>
              <div className="field">
                <label htmlFor="pub-content">Content (Markdown)</label>
                <textarea
                  id="pub-content"
                  className="textarea"
                  value={pubContent}
                  onChange={(e) => setPubContent(e.target.value)}
                  required
                />
              </div>
              <div className="field">
                <label htmlFor="pub-tags">Tags (comma-separated)</label>
                <input
                  id="pub-tags"
                  className="input mono"
                  placeholder="intel, i915, uefi"
                  value={pubTags}
                  onChange={(e) => setPubTags(e.target.value)}
                />
              </div>
              <button type="submit" className="btn btn-primary btn-block">
                Publish as Unverified
              </button>
            </form>
          </div>
        </div>
      )}
    </div>
  );
}
