import { useEffect, useState } from 'react';
import { api, ApiError, type ProjectSummary, type Workspace } from '../api/client';

export function OAuthConsentPage() {
  const params = new URLSearchParams(window.location.search);
  const clientId = params.get('client_id') || '';
  const redirectUri = params.get('redirect_uri') || '';
  const codeChallenge = params.get('code_challenge') || '';
  const codeChallengeMethod = params.get('code_challenge_method') || 'S256';
  const state = params.get('state') || '';
  const scope = params.get('scope') || 'mcp';

  const [clientName, setClientName] = useState(clientId);
  const [workspaces, setWorkspaces] = useState<Workspace[]>([]);
  const [projects, setProjects] = useState<ProjectSummary[]>([]);
  const [workspaceId, setWorkspaceId] = useState('');
  const [projectId, setProjectId] = useState('');
  const [loading, setLoading] = useState(true);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState('');

  useEffect(() => {
    let active = true;
    const load = async () => {
      try {
        const info = await api.getOAuthConsentInfo(clientId, redirectUri);
        if (!active) return;
        setClientName(info.client.client_name);
        setWorkspaces(info.workspaces);
        setProjects(info.projects);
        if (info.workspaces.length > 0) {
          setWorkspaceId(info.workspaces[0].id);
        }
      } catch (err) {
        if (!active) return;
        if (err instanceof ApiError && err.status === 401) {
          try {
            sessionStorage.setItem('ac_post_login_path', window.location.pathname + window.location.search);
          } catch {
            // ignore
          }
          window.location.href = '/login';
          return;
        }
        setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Unable to load authorization request.');
      } finally {
        if (active) setLoading(false);
      }
    };
    void load();
    return () => {
      active = false;
    };
  }, [clientId, redirectUri]);

  const handleDecision = async (decision: 'approve' | 'deny') => {
    setSubmitting(true);
    setError('');
    try {
      const res = await api.submitOAuthConsent({
        client_id: clientId,
        redirect_uri: redirectUri,
        code_challenge: codeChallenge,
        code_challenge_method: codeChallengeMethod,
        state,
        scope,
        workspace_id: workspaceId,
        project_id: projectId || undefined,
        decision,
      });
      window.location.href = res.redirect_url;
    } catch (err) {
      setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Failed to complete authorization.');
      setSubmitting(false);
    }
  };

  const filteredProjects = projects.filter((p) => !workspaceId || p.project.workspace_id === workspaceId);

  return (
    <div style={{ minHeight: '100vh', display: 'grid', placeItems: 'center', padding: 24 }}>
      <div className="panel" style={{ width: '100%', maxWidth: 480 }}>
        <h1 style={{ fontSize: 20, marginBottom: 6 }}>Authorize MCP Client</h1>
        <p style={{ fontSize: 13.5, color: 'var(--text-secondary)', marginBottom: 16 }}>
          <strong>{clientName}</strong> is requesting access to your Agent Sharing workspace over MCP (
          <code className="mono">{scope}</code>).
        </p>

        {loading ? (
          <div className="empty-state">Loading authorization request…</div>
        ) : (
          <>
            {error && <div className="alert alert-danger" style={{ marginBottom: 12 }}>{error}</div>}

            <div className="field">
              <label htmlFor="oauth-ws">Workspace</label>
              <select
                id="oauth-ws"
                className="select"
                value={workspaceId}
                onChange={(e) => {
                  setWorkspaceId(e.target.value);
                  setProjectId('');
                }}
              >
                {workspaces.map((w) => (
                  <option key={w.id} value={w.id}>{w.name}</option>
                ))}
              </select>
            </div>

            <div className="field">
              <label htmlFor="oauth-proj">Project scope (optional)</label>
              <select
                id="oauth-proj"
                className="select"
                value={projectId}
                onChange={(e) => setProjectId(e.target.value)}
              >
                <option value="">All accessible projects in workspace</option>
                {filteredProjects.map((p) => (
                  <option key={p.project.id} value={p.project.id}>
                    {p.project.name} ({p.project.slug})
                  </option>
                ))}
              </select>
            </div>

            <div style={{ fontSize: 12, color: 'var(--text-muted)', marginBottom: 16 }}>
              Redirect target: <code className="mono">{redirectUri}</code>
            </div>

            <div className="inline-row" style={{ justifyContent: 'flex-end' }}>
              <button
                type="button"
                className="btn btn-secondary"
                disabled={submitting}
                onClick={() => void handleDecision('deny')}
              >
                Deny
              </button>
              <button
                type="button"
                className="btn btn-primary"
                disabled={submitting || !workspaceId}
                onClick={() => void handleDecision('approve')}
              >
                {submitting ? 'Authorizing…' : 'Approve & Continue'}
              </button>
            </div>
          </>
        )}
      </div>
    </div>
  );
}
