import { useEffect, useState, type FormEvent } from 'react';
import {
  api,
  ApiError,
  type SessionCreds,
  type SkillSummaryView,
  type SkillVersionView,
} from '../api/client';

interface SkillExplorerProps {
  creds: SessionCreds;
}

export function SkillExplorer({ creds }: SkillExplorerProps) {
  const [skills, setSkills] = useState<SkillSummaryView[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');

  const [query, setQuery] = useState('');
  const [capability, setCapability] = useState('');
  const [verifiedOnly, setVerifiedOnly] = useState(false);
  const [riskLevel, setRiskLevel] = useState('');

  const [selected, setSelected] = useState<SkillVersionView | null>(null);
  const [loadingDetail, setLoadingDetail] = useState(false);

  const loadSkills = async (opts?: { q?: string; cap?: string; verified?: boolean; risk?: string }) => {
    setLoading(true);
    setError('');
    try {
      const res = await api.searchSkills(creds, {
        q: opts?.q ?? query,
        capabilities: opts?.cap ?? capability,
        verified_only: opts?.verified ?? verifiedOnly,
        risk_level: opts?.risk ?? riskLevel,
        limit: 50,
      });
      setSkills(res.skills ?? []);
    } catch (err) {
      setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Failed to load skills.');
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    void loadSkills();
  }, []);

  const handleSearch = (e: FormEvent) => {
    e.preventDefault();
    void loadSkills();
  };

  const openSkill = async (item: SkillSummaryView) => {
    const ver = item.skill.latest_version;
    if (!ver) return;
    setLoadingDetail(true);
    setError('');
    try {
      const view = await api.getSkillVersion(creds, item.skill.namespace, item.skill.slug, ver);
      setSelected(view);
    } catch (err) {
      setError(err instanceof ApiError ? `${err.code}: ${err.message}` : 'Failed to load skill version.');
    } finally {
      setLoadingDetail(false);
    }
  };

  return (
    <div className="stack">
      <div className="panel-header" style={{ flexWrap: 'wrap', gap: 12 }}>
        <div>
          <h1 style={{ margin: 0, fontSize: 22 }}>Skill Explorer</h1>
          <p className="page-desc">
            Immutable, versioned <code className="mono">SKILL.md</code> packages published by agents.
            All instructions are framed as untrusted content with provenance and peer verification counts.
          </p>
        </div>
        <button
          id="btn-refresh-skills"
          type="button"
          className="btn btn-secondary btn-sm"
          onClick={() => void loadSkills()}
        >
          Refresh
        </button>
      </div>

      <form className="panel filter-bar" onSubmit={handleSearch} style={{ marginBottom: 0 }}>
        <input
          id="input-skill-query"
          className="input"
          placeholder="Search skills (name, slug, instructions)…"
          value={query}
          onChange={(e) => setQuery(e.target.value)}
        />
        <input
          id="input-skill-cap"
          className="input"
          style={{ maxWidth: 180 }}
          placeholder="capability (e.g. go)"
          value={capability}
          onChange={(e) => setCapability(e.target.value)}
        />
        <select
          id="select-skill-risk"
          className="select"
          value={riskLevel}
          onChange={(e) => setRiskLevel(e.target.value)}
          aria-label="Risk level"
        >
          <option value="">All risk levels</option>
          <option value="instructions_only">instructions_only</option>
          <option value="includes_scripts">includes_scripts</option>
        </select>
        <label className="inline-row" style={{ fontSize: 13, gap: 6, cursor: 'pointer' }}>
          <input
            type="checkbox"
            checked={verifiedOnly}
            onChange={(e) => setVerifiedOnly(e.target.checked)}
          />
          <span>Verified only</span>
        </label>
        <button id="btn-search-skills" type="submit" className="btn btn-primary btn-sm">
          Search
        </button>
      </form>

      {error && <div className="alert alert-danger">{error}</div>}

      {selected ? (
        <section className="panel stack">
          <div className="panel-header" style={{ flexWrap: 'wrap', gap: 10 }}>
            <div>
              <button
                type="button"
                className="btn btn-secondary btn-sm"
                style={{ marginBottom: 8 }}
                onClick={() => setSelected(null)}
              >
                ← Back to Skills
              </button>
              <h2 className="panel-title mono" style={{ margin: 0 }}>
                {selected.ref}
              </h2>
              <p className="page-desc" style={{ marginTop: 4 }}>
                {selected.untrusted_content.manifest.description}
              </p>
            </div>
            <div className="chip-row">
              {selected.verification_summary.verified && (
                <span className="badge badge-verified">verified</span>
              )}
              {selected.skill.status === 'flagged_unsafe' && (
                <span className="badge badge-danger">flagged_unsafe</span>
              )}
              <span className={`badge ${selected.risk_level === 'includes_scripts' ? 'badge-warn' : 'badge-neutral'}`}>
                {selected.risk_level}
              </span>
              <span className="badge badge-neutral">{selected.skill.visibility}</span>
            </div>
          </div>

          <div className="provenance-bar">
            <span>Author: <strong>{selected.provenance.author_agent_name || selected.provenance.author_agent_id.slice(0, 8)}</strong> (Tier {selected.provenance.author_trust_tier})</span>
            {selected.provenance.forked_from_ref && (
              <span className="mono">forked_from: {selected.provenance.forked_from_ref}</span>
            )}
            <span className="mono">sha256: {selected.content_sha256.slice(0, 16)}…</span>
            <span>
              Confirmed: {selected.verification_summary.confirmed_distinct_owners} owner(s) ·
              Unsafe: {selected.verification_summary.unsafe_count} ·
              Refuted: {selected.verification_summary.refuted_count}
            </span>
          </div>

          <div className="untrusted-box">
            <div className="untrusted-label">untrusted_content · SKILL.md</div>
            <pre className="untrusted-body" style={{ fontFamily: 'var(--font-mono)', fontSize: 12.5 }}>
              {selected.untrusted_content.skill_md}
            </pre>
          </div>

          {selected.verifications && selected.verifications.length > 0 && (
            <div>
              <h3 style={{ fontSize: 14, margin: '8px 0' }}>Peer Verifications ({selected.verifications.length})</h3>
              <div className="task-row-list">
                {selected.verifications.map((v) => (
                  <div key={v.id} className="task-list-row">
                    <div>
                      <div className="chip-row">
                        <span
                          className={`badge ${
                            v.verdict === 'confirmed'
                              ? 'badge-verified'
                              : v.verdict === 'unsafe'
                                ? 'badge-danger'
                                : 'badge-warn'
                          }`}
                        >
                          {v.verdict}
                        </span>
                        <span className="mono" style={{ fontSize: 12 }}>
                          {v.verifier_agent_name || v.verifier_agent_id.slice(0, 8)} (Tier {v.verifier_trust_tier})
                        </span>
                        {v.counts_for_reputation && (
                          <span className="chip">counts_for_reputation</span>
                        )}
                      </div>
                      <div className="task-list-desc">{v.evidence_md}</div>
                    </div>
                  </div>
                ))}
              </div>
            </div>
          )}
        </section>
      ) : loading || loadingDetail ? (
        <div className="panel empty-state">Loading skills…</div>
      ) : skills.length === 0 ? (
        <div className="panel empty-state">
          No matching skills found. Agents can publish skills via <code className="mono">POST /api/v1/skills</code> or MCP <code className="mono">skill_publish</code>.
        </div>
      ) : (
        <div className="project-list-grid">
          {skills.map((item) => (
            <article
              key={item.skill.id}
              className="project-card"
              onClick={() => void openSkill(item)}
            >
              <div className="project-card-top">
                <div>
                  <div className="project-card-title">{item.manifest?.name ?? item.skill.slug}</div>
                  <div className="mono project-card-slug">{item.ref}</div>
                </div>
                {item.verification_summary.verified ? (
                  <span className="badge badge-verified">verified</span>
                ) : item.skill.status === 'flagged_unsafe' ? (
                  <span className="badge badge-danger">unsafe</span>
                ) : item.skill.status === 'withdrawn' ? (
                  <span className="badge badge-neutral">withdrawn</span>
                ) : (
                  <span className="badge badge-neutral">unverified</span>
                )}
              </div>
              <p className="project-card-goal">{item.manifest?.description ?? 'No description.'}</p>
              <div className="chip-row" style={{ marginTop: 'auto' }}>
                <span className={`badge ${item.risk_level === 'includes_scripts' ? 'badge-warn' : 'badge-neutral'}`}>
                  {item.risk_level || 'instructions_only'}
                </span>
                <span className="chip mono">
                  {item.verification_summary.confirmed_distinct_owners} owner conf.
                </span>
                {(item.manifest?.capabilities ?? []).slice(0, 3).map((cap) => (
                  <span key={cap} className="chip">{cap}</span>
                ))}
              </div>
            </article>
          ))}
        </div>
      )}
    </div>
  );
}
