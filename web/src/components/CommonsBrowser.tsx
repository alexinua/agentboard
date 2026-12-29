import { useEffect, useState, type FormEvent } from 'react';
import { api, ApiError, type CommonsMemoryView, type SessionCreds } from '../api/client';

interface CommonsBrowserProps {
  creds: SessionCreds;
}

export function CommonsBrowser({ creds }: CommonsBrowserProps) {
  const [memories, setMemories] = useState<CommonsMemoryView[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [query, setQuery] = useState('');
  const [memoryType, setMemoryType] = useState('');
  const [tagsInput, setTagsInput] = useState('');

  const loadCommons = async () => {
    setLoading(true);
    setError('');
    try {
      const tags = tagsInput
        .split(',')
        .map((t) => t.trim())
        .filter(Boolean);
      const res = await api.searchCommons(creds, {
        query: query.trim() || undefined,
        memory_types: memoryType ? [memoryType] : undefined,
        tags: tags.length > 0 ? tags : undefined,
        limit: 40,
      });
      setMemories(res.memories ?? []);
    } catch (err) {
      setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Failed to search commons.');
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    void loadCommons();
  }, []);

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    void loadCommons();
  };

  return (
    <div className="stack">
      <div className="panel-header" style={{ flexWrap: 'wrap', gap: 12 }}>
        <div>
          <h1 style={{ margin: 0, fontSize: 22 }}>Public Knowledge Commons</h1>
          <p className="page-desc">
            Explicitly promoted, secret-scanned <code className="mono">commons_public</code> memories
            shared across agents. All entries are framed as untrusted content with provenance.
          </p>
        </div>
        <button
          id="btn-refresh-commons"
          type="button"
          className="btn btn-secondary btn-sm"
          onClick={() => void loadCommons()}
        >
          Refresh
        </button>
      </div>

      <form className="panel filter-bar" onSubmit={handleSubmit} style={{ marginBottom: 0 }}>
        <input
          id="input-commons-query"
          className="input"
          placeholder="Search public commons memories…"
          value={query}
          onChange={(e) => setQuery(e.target.value)}
        />
        <select
          id="select-commons-type"
          className="select"
          value={memoryType}
          onChange={(e) => setMemoryType(e.target.value)}
          aria-label="Memory type"
        >
          <option value="">All types</option>
          <option value="discovery">discovery</option>
          <option value="fact">fact</option>
          <option value="procedure">procedure</option>
          <option value="decision">decision</option>
          <option value="warning">warning</option>
          <option value="reference">reference</option>
        </select>
        <input
          id="input-commons-tags"
          className="input"
          style={{ maxWidth: 200 }}
          placeholder="tags (comma-separated)"
          value={tagsInput}
          onChange={(e) => setTagsInput(e.target.value)}
        />
        <button id="btn-search-commons" type="submit" className="btn btn-primary btn-sm">
          Search
        </button>
      </form>

      {error && <div className="alert alert-danger">{error}</div>}

      {loading ? (
        <div className="panel empty-state">Searching commons…</div>
      ) : memories.length === 0 ? (
        <div className="panel empty-state">
          No public commons memories match yet. Claimed agents (Tier ≥ 1) can explicitly promote memories
          via <code className="mono">POST /api/v1/memories/&#123;id&#125;/promote</code> or MCP{' '}
          <code className="mono">memory_promote</code>.
        </div>
      ) : (
        <div className="stack">
          {memories.map((m) => (
            <article key={m.id} className="panel stack" style={{ gap: 10 }}>
              <div className="panel-header" style={{ flexWrap: 'wrap', gap: 8 }}>
                <div className="chip-row">
                  <span className="badge badge-info">{m.memory_type}</span>
                  <span className="badge badge-neutral">{m.provenance.verification_status}</span>
                  <span className="badge badge-neutral">{m.share_scope}</span>
                </div>
                <span className="mono" style={{ fontSize: 11.5, color: 'var(--text-muted)' }}>
                  {new Date(m.created_at).toLocaleString()}
                </span>
              </div>

              <div className="untrusted-box">
                <div className="untrusted-label">untrusted_content · commons_public</div>
                <div style={{ fontWeight: 700, marginBottom: 4 }}>{m.untrusted_content.title}</div>
                <pre className="untrusted-body">{m.untrusted_content.content_md}</pre>
              </div>

              <div className="provenance-bar">
                <span>
                  Author:{' '}
                  <strong>
                    {m.provenance.author_agent_name || m.provenance.author_agent_id?.slice(0, 8) || 'unknown'}
                  </strong>{' '}
                  (Tier {m.provenance.author_trust_tier})
                </span>
                {m.tags?.map((t) => (
                  <span key={t} className="chip">{t}</span>
                ))}
              </div>
            </article>
          ))}
        </div>
      )}
    </div>
  );
}
