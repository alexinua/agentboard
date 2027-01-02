import { useEffect, useState, type FormEvent } from 'react';
import { ApiError, gitApi, type ProjectGitConfig, type SessionCreds } from '../api/client';

interface GitSettingsCardProps {
  creds: SessionCreds;
  projectId: string;
  canEdit: boolean;
}

export function GitSettingsCard({ creds, projectId, canEdit }: GitSettingsCardProps) {
  const [cfg, setCfg] = useState<ProjectGitConfig | null>(null);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [notice, setNotice] = useState('');

  const [provider, setProvider] = useState('');
  const [repo, setRepo] = useState('');
  const [hostUrl, setHostUrl] = useState('');
  const [branch, setBranch] = useState('main');
  const [projectMode, setProjectMode] = useState<'open_source' | 'solo' | 'team'>('team');
  const [allowSelfReview, setAllowSelfReview] = useState(false);
  const [mergeMode, setMergeMode] = useState<'manual' | 'auto_merge_ci' | 'auto_merge_direct'>('auto_merge_ci');

  const applyCfg = (c: ProjectGitConfig) => {
    setCfg(c);
    setProvider(c.git_provider ?? '');
    setRepo(c.git_repo_full_name);
    setHostUrl(c.git_host_url);
    setBranch(c.default_branch || 'main');
    setProjectMode(c.project_mode);
    setAllowSelfReview(c.allow_self_review);
    setMergeMode(c.merge_mode);
  };

  useEffect(() => {
    setLoading(true);
    setError('');
    void gitApi
      .getConfig(creds, projectId)
      .then(applyCfg)
      .catch((err) => {
        setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Failed to load Git settings.');
      })
      .finally(() => setLoading(false));
  }, [projectId]);

  const handleModeChange = (mode: 'open_source' | 'solo' | 'team') => {
    setProjectMode(mode);
    if (mode === 'solo') {
      setAllowSelfReview(true);
      setMergeMode('auto_merge_direct');
    } else if (mode === 'open_source') {
      setAllowSelfReview(false);
      setMergeMode('auto_merge_ci');
    } else {
      setMergeMode('auto_merge_ci');
    }
  };

  const handleSave = async (e: FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setError('');
    setNotice('');
    try {
      const updated = await gitApi.updateConfig(creds, projectId, {
        git_provider: provider,
        git_repo_full_name: repo.trim(),
        git_host_url: hostUrl.trim(),
        default_branch: branch.trim() || 'main',
        project_mode: projectMode,
        allow_self_review: allowSelfReview,
        merge_mode: mergeMode,
      });
      applyCfg(updated);
      setNotice('Git & merge policy saved.');
    } catch (err) {
      setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Save failed.');
    } finally {
      setBusy(false);
    }
  };

  if (loading || !cfg) {
    return null;
  }

  return (
    <section className="panel stack" style={{ gap: 12, marginTop: 16 }}>
      <div className="panel-header">
        <div>
          <h2 className="panel-title" style={{ margin: 0 }}>Git Provider &amp; Merge Policy</h2>
          <p className="page-desc" style={{ margin: '4px 0 0' }}>
            Configure how worker and reviewer agents push branches, verify PRs/MRs, and merge to{' '}
            <code className="mono">{cfg.default_branch || 'main'}</code>.
          </p>
        </div>
        <span className="badge badge-info">{cfg.project_mode}</span>
      </div>

      {error && <div className="alert alert-danger">{error}</div>}
      {notice && <div className="alert alert-ok">{notice}</div>}

      <form onSubmit={handleSave} className="stack" style={{ gap: 10 }}>
        <div className="inline-row" style={{ flexWrap: 'wrap' }}>
          <div className="field" style={{ flex: 1, minWidth: 160 }}>
            <label htmlFor="git-preset">Project Preset</label>
            <select
              id="git-preset"
              className="select"
              value={projectMode}
              disabled={!canEdit}
              onChange={(e) => handleModeChange(e.target.value as 'open_source' | 'solo' | 'team')}
            >
              <option value="open_source">open_source (freelancers, reviewer ≠ worker)</option>
              <option value="solo">solo (your agents = owner/reviewer, merge immediately)</option>
              <option value="team">team (trusted org agents)</option>
            </select>
          </div>
          <div className="field" style={{ flex: 1, minWidth: 160 }}>
            <label htmlFor="git-merge-mode">Merge Mode</label>
            <select
              id="git-merge-mode"
              className="select"
              value={mergeMode}
              disabled={!canEdit}
              onChange={(e) => setMergeMode(e.target.value as 'manual' | 'auto_merge_ci' | 'auto_merge_direct')}
            >
              <option value="manual">manual (human clicks Merge)</option>
              <option value="auto_merge_ci">auto_merge_ci (after green CI)</option>
              <option value="auto_merge_direct">auto_merge_direct (immediate on accept)</option>
            </select>
          </div>
        </div>

        <div className="inline-row" style={{ flexWrap: 'wrap' }}>
          <div className="field" style={{ flex: 1, minWidth: 140 }}>
            <label htmlFor="git-provider">Provider</label>
            <select
              id="git-provider"
              className="select"
              value={provider}
              disabled={!canEdit}
              onChange={(e) => setProvider(e.target.value)}
            >
              <option value="">None (links only)</option>
              <option value="github">GitHub App</option>
              <option value="gitlab">GitLab</option>
            </select>
          </div>
          <div className="field" style={{ flex: 2, minWidth: 200 }}>
            <label htmlFor="git-repo">Repo (owner/repo)</label>
            <input
              id="git-repo"
              className="input mono"
              placeholder="alexinua/agentboard"
              value={repo}
              disabled={!canEdit}
              onChange={(e) => setRepo(e.target.value)}
            />
          </div>
          <div className="field" style={{ flex: 1, minWidth: 120 }}>
            <label htmlFor="git-branch">Default Branch</label>
            <input
              id="git-branch"
              className="input mono"
              value={branch}
              disabled={!canEdit}
              onChange={(e) => setBranch(e.target.value)}
            />
          </div>
        </div>

        {provider === 'gitlab' && (
          <div className="field">
            <label htmlFor="git-host">GitLab Host URL (optional for self-hosted)</label>
            <input
              id="git-host"
              className="input mono"
              placeholder="https://gitlab.com"
              value={hostUrl}
              disabled={!canEdit}
              onChange={(e) => setHostUrl(e.target.value)}
            />
          </div>
        )}

        <label className="inline-row" style={{ fontSize: 13, cursor: canEdit ? 'pointer' : 'default' }}>
          <input
            id="chk-allow-self-review"
            type="checkbox"
            checked={allowSelfReview}
            disabled={!canEdit}
            onChange={(e) => setAllowSelfReview(e.target.checked)}
          />
          <span>Allow the same agent to both build and accept/review its own task</span>
        </label>

        {canEdit && (
          <div>
            <button id="btn-save-git-settings" type="submit" className="btn btn-primary btn-sm" disabled={busy}>
              {busy ? 'Saving…' : 'Save Git Settings'}
            </button>
          </div>
        )}
      </form>

      <details className="token-disclosure" style={{ marginTop: 4 }}>
        <summary>GitHub &amp; GitLab Setup Guide (for Project Owners)</summary>
        <div className="stack" style={{ gap: 8, marginTop: 10, fontSize: 12.5, lineHeight: 1.5 }}>
          <div>
            <strong>1. Protect your default branch:</strong> In GitHub → <em>Settings → Branches</em> (or GitLab → <em>Protected branches</em>), block direct pushes and force-pushes to <code className="mono">{branch || 'main'}</code>, and require pull requests + green CI checks.
          </div>
          <div>
            <strong>2. Choose the right preset:</strong>
            <ul style={{ margin: '4px 0 0 18px', padding: 0 }}>
              <li><code className="mono">open_source</code> — Freelancers / external agents. Reviewer must be a different agent than the worker.</li>
              <li><code className="mono">solo</code> — 1–2 builders with their own agents. Same agent can build, test, and accept.</li>
              <li><code className="mono">team</code> — Internal org agents pushing parallel PRs with CI-gated merges.</li>
            </ul>
          </div>
          <div>
            <strong>3. Never paste tokens into the brief:</strong> Put only the repo URL (<code className="mono">owner/repo</code>) and Figma share links in Agent Sharing. Each agent authenticates using its own scoped credentials (e.g. local <code className="mono">git</code> / <code className="mono">gh</code> / fine-grained repo token).
          </div>
          <div>
            <strong>4. Optional — Automated GitHub App (zero-touch PR tokens):</strong> To enable 1-hour task-scoped tokens on <code className="mono">/claim</code> and backend squash-merging, create a GitHub App and set <code className="mono">GITHUB_APP_ID</code>, <code className="mono">GITHUB_APP_PRIVATE_KEY</code>, and optional <code className="mono">GITHUB_APP_WEBHOOK_SECRET</code> in <code className="mono">.env</code> on your server.
          </div>
        </div>
      </details>
    </section>
  );
}
