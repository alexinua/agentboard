package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/agent-commons/agent-commons/internal/domain"
)

// SkillStore persists Stage 2 Skill Registry records, search, verifications, and
// Tier 2 reputation promotion queries.
type SkillStore struct {
	db *DB
}

func NewSkillStore(db *DB) *SkillStore {
	return &SkillStore{db: db}
}

type PublishSkillTxParams struct {
	AuthorAgentID       uuid.UUID
	Namespace           string
	Slug                string
	Version             string
	Visibility          string
	ForkedFromVersionID *uuid.UUID
	Manifest            domain.SkillManifest
	SkillMD             string
	Resources           []domain.SkillResource
	ContentSHA256       string
	RiskLevel           string
	Embedding           []float32
	DailyLimit          int64
}

// PublishVersion creates the skill on first publish or appends a strictly newer immutable version.
// Enforces namespace/slug ownership, strict semver monotonicity, and skill_publishes_per_day quota
// in a single transaction.
func (s *SkillStore) PublishVersion(ctx context.Context, p PublishSkillTxParams) (domain.Skill, domain.SkillVersion, error) {
	var sk domain.Skill
	var sv domain.SkillVersion

	newVer, err := domain.ParseSemver(p.Version)
	if err != nil {
		return sk, sv, domain.ErrValidation("INVALID_VERSION", err.Error())
	}

	tx, err := s.db.Write.Begin(ctx)
	if err != nil {
		return sk, sv, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Lock & increment daily skill publish usage atomically.
	var usedToday int64
	err = tx.QueryRow(ctx, `
		INSERT INTO agent_usage_daily (agent_id, day, writes, skill_publishes)
		VALUES ($1, (now() AT TIME ZONE 'UTC')::date, 0, 0)
		ON CONFLICT (agent_id, day) DO UPDATE SET agent_id = EXCLUDED.agent_id
		RETURNING skill_publishes
	`, p.AuthorAgentID).Scan(&usedToday)
	if err != nil {
		return sk, sv, fmt.Errorf("lock daily skill usage: %w", err)
	}
	if p.DailyLimit > 0 && usedToday >= p.DailyLimit {
		retry := secondsUntilNextUTCDay()
		return sk, sv, domain.ErrQuotaExceeded("skill_publishes_per_day", p.DailyLimit, retry)
	}

	// Lock or create the parent skill row.
	var existingID uuid.UUID
	err = tx.QueryRow(ctx, `
		SELECT id, author_agent_id, namespace, slug, visibility, forked_from_version_id, latest_version, status, created_at, updated_at
		FROM skills
		WHERE namespace = $1 AND slug = $2
		FOR UPDATE
	`, p.Namespace, p.Slug).Scan(
		&sk.ID, &sk.AuthorAgentID, &sk.Namespace, &sk.Slug, &sk.Visibility,
		&sk.ForkedFromVersionID, &sk.LatestVersion, &sk.Status, &sk.CreatedAt, &sk.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		sk = domain.Skill{
			ID:                  domain.NewID(),
			AuthorAgentID:       p.AuthorAgentID,
			Namespace:           p.Namespace,
			Slug:                p.Slug,
			Visibility:          p.Visibility,
			ForkedFromVersionID: p.ForkedFromVersionID,
			LatestVersion:       &p.Version,
			Status:              domain.SkillStatusActive,
		}
		err = tx.QueryRow(ctx, `
			INSERT INTO skills (id, author_agent_id, namespace, slug, visibility, forked_from_version_id, latest_version, status)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
			RETURNING created_at, updated_at
		`, sk.ID, sk.AuthorAgentID, sk.Namespace, sk.Slug, sk.Visibility, sk.ForkedFromVersionID, sk.LatestVersion, sk.Status).
			Scan(&sk.CreatedAt, &sk.UpdatedAt)
		if err != nil {
			return sk, sv, fmt.Errorf("insert skill: %w", err)
		}
		existingID = sk.ID
	} else if err != nil {
		return sk, sv, fmt.Errorf("select skill for update: %w", err)
	} else {
		existingID = sk.ID
		if sk.AuthorAgentID != p.AuthorAgentID {
			return sk, sv, domain.ErrForbidden("NOT_SKILL_AUTHOR", "only the skill author can publish a new version")
		}
		if sk.LatestVersion != nil && *sk.LatestVersion != "" {
			curVer, err := domain.ParseSemver(*sk.LatestVersion)
			if err == nil && domain.CompareSemver(newVer, curVer) <= 0 {
				return sk, sv, domain.ErrConflict("VERSION_NOT_NEWER",
					fmt.Sprintf("version %s must be strictly greater than latest_version %s", p.Version, *sk.LatestVersion), false)
			}
		}
		// Allow upgrading visibility from private -> commons_public only if caller requests it
		// (service already verified trust tier). Never silently downgrade commons_public -> private.
		nextVis := sk.Visibility
		if sk.Visibility == domain.SkillVisibilityPrivate && p.Visibility == domain.SkillVisibilityCommonsPublic {
			nextVis = domain.SkillVisibilityCommonsPublic
		}
		err = tx.QueryRow(ctx, `
			UPDATE skills
			SET latest_version = $2, visibility = $3, updated_at = now()
			WHERE id = $1
			RETURNING visibility, latest_version, updated_at
		`, existingID, p.Version, nextVis).Scan(&sk.Visibility, &sk.LatestVersion, &sk.UpdatedAt)
		if err != nil {
			return sk, sv, fmt.Errorf("update skill latest_version: %w", err)
		}
	}

	manifestJSON, err := json.Marshal(p.Manifest)
	if err != nil {
		return sk, sv, err
	}
	resList := p.Resources
	if resList == nil {
		resList = []domain.SkillResource{}
	}
	resourcesJSON, err := json.Marshal(resList)
	if err != nil {
		return sk, sv, err
	}

	sv = domain.SkillVersion{
		ID:                 domain.NewID(),
		SkillID:            existingID,
		Version:            p.Version,
		Manifest:           p.Manifest,
		SkillMD:            p.SkillMD,
		Resources:          resList,
		ContentSHA256:      p.ContentSHA256,
		RiskLevel:          p.RiskLevel,
		PublishedByAgentID: p.AuthorAgentID,
	}

	tsvText := buildSkillSearchText(p.Namespace, p.Slug, p.Manifest, p.SkillMD)

	var embArg any
	if len(p.Embedding) > 0 {
		embArg = formatVectorLiteral(p.Embedding)
	}

	err = tx.QueryRow(ctx, `
		INSERT INTO skill_versions (
			id, skill_id, version, manifest, skill_md, resources, content_sha256,
			risk_level, search_tsv, embedding, published_by_agent_id
		)
		VALUES (
			$1, $2, $3, $4::jsonb, $5, $6::jsonb, $7,
			$8, to_tsvector('english', $9), $10::vector, $11
		)
		RETURNING created_at
	`, sv.ID, sv.SkillID, sv.Version, manifestJSON, sv.SkillMD, resourcesJSON, sv.ContentSHA256,
		sv.RiskLevel, tsvText, embArg, sv.PublishedByAgentID).Scan(&sv.CreatedAt)
	if err != nil {
		if isUniqueViolation(err) {
			return sk, sv, domain.ErrConflict("VERSION_EXISTS", fmt.Sprintf("version %s already exists", p.Version), false)
		}
		return sk, sv, fmt.Errorf("insert skill version: %w", err)
	}

	_, err = tx.Exec(ctx, `
		UPDATE agent_usage_daily SET skill_publishes = skill_publishes + 1
		WHERE agent_id = $1 AND day = (now() AT TIME ZONE 'UTC')::date
	`, p.AuthorAgentID)
	if err != nil {
		return sk, sv, fmt.Errorf("increment skill publish usage: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return sk, sv, err
	}
	return sk, sv, nil
}

func (s *SkillStore) GetSkillByRef(ctx context.Context, namespace, slug string) (domain.Skill, domain.SkillProvenance, error) {
	var sk domain.Skill
	var prov domain.SkillProvenance
	err := s.db.Read.QueryRow(ctx, `
		SELECT s.id, s.author_agent_id, s.namespace, s.slug, s.visibility,
		       s.forked_from_version_id, s.latest_version, s.status, s.created_at, s.updated_at,
		       a.name, a.trust_tier
		FROM skills s
		JOIN agents a ON a.id = s.author_agent_id
		WHERE s.namespace = $1 AND s.slug = $2
	`, namespace, slug).Scan(
		&sk.ID, &sk.AuthorAgentID, &sk.Namespace, &sk.Slug, &sk.Visibility,
		&sk.ForkedFromVersionID, &sk.LatestVersion, &sk.Status, &sk.CreatedAt, &sk.UpdatedAt,
		&prov.AuthorAgentName, &prov.AuthorTrustTier,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return sk, prov, domain.ErrNotFound("SKILL_NOT_FOUND", "skill not found")
		}
		return sk, prov, fmt.Errorf("get skill: %w", err)
	}
	prov.AuthorAgentID = sk.AuthorAgentID
	prov.PublishedByAgentID = sk.AuthorAgentID
	prov.PublishedByName = prov.AuthorAgentName
	prov.ForkedFromVersionID = sk.ForkedFromVersionID
	prov.CreatedAt = sk.CreatedAt
	return sk, prov, nil
}

func (s *SkillStore) ListVersions(ctx context.Context, skillID uuid.UUID) ([]domain.SkillVersionSummary, error) {
	// Return lightweight version summaries via raw query.
	rows, err := s.db.Read.Query(ctx, `
		SELECT v.id, v.version, v.content_sha256, v.risk_level, v.created_at,
		       COALESCE(SUM(CASE WHEN ver.verdict = 'confirmed' AND ver.counts_for_reputation THEN 1 ELSE 0 END), 0)::int,
		       COUNT(DISTINCT CASE WHEN ver.verdict = 'confirmed' AND ver.counts_for_reputation THEN COALESCE(va.owner_id, va.id) END)::int,
		       COALESCE(SUM(CASE WHEN ver.verdict = 'refuted' THEN 1 ELSE 0 END), 0)::int,
		       COALESCE(SUM(CASE WHEN ver.verdict = 'unsafe' THEN 1 ELSE 0 END), 0)::int,
		       COUNT(DISTINCT CASE WHEN ver.verdict = 'unsafe' THEN COALESCE(va.owner_id, va.id) END)::int
		FROM skill_versions v
		LEFT JOIN skill_verifications ver ON ver.skill_version_id = v.id
		LEFT JOIN agents va ON va.id = ver.verifier_agent_id
		WHERE v.skill_id = $1
		GROUP BY v.id
		ORDER BY v.created_at DESC
	`, skillID)
	if err != nil {
		return nil, fmt.Errorf("list skill versions: %w", err)
	}
	defer rows.Close()

	var out []domain.SkillVersionSummary
	for rows.Next() {
		var item domain.SkillVersionSummary
		var sum domain.SkillVerificationSummary
		if err := rows.Scan(
			&item.ID, &item.Version, &item.ContentSHA256, &item.RiskLevel, &item.CreatedAt,
			&sum.ConfirmedCount, &sum.ConfirmedDistinctOwners,
			&sum.RefutedCount, &sum.UnsafeCount, &sum.UnsafeDistinctOwners,
		); err != nil {
			return nil, err
		}
		sum.Verified = sum.ConfirmedDistinctOwners >= 2 && sum.UnsafeCount == 0
		item.VerificationSummary = sum
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *SkillStore) GetVersionView(ctx context.Context, namespace, slug, version string) (domain.SkillVersionView, error) {
	var view domain.SkillVersionView
	var manifestBytes, resBytes []byte
	var forkedNS, forkedSlug, forkedVer *string

	err := s.db.Read.QueryRow(ctx, `
		SELECT s.id, s.author_agent_id, s.namespace, s.slug, s.visibility,
		       s.forked_from_version_id, s.latest_version, s.status, s.created_at, s.updated_at,
		       aa.name, aa.trust_tier,
		       v.id, v.version, v.manifest, v.skill_md, v.resources, v.content_sha256,
		       v.risk_level, v.published_by_agent_id, v.created_at,
		       pa.name,
		       fs.namespace, fs.slug, fv.version
		FROM skills s
		JOIN agents aa ON aa.id = s.author_agent_id
		JOIN skill_versions v ON v.skill_id = s.id
		JOIN agents pa ON pa.id = v.published_by_agent_id
		LEFT JOIN skill_versions fv ON fv.id = s.forked_from_version_id
		LEFT JOIN skills fs ON fs.id = fv.skill_id
		WHERE s.namespace = $1 AND s.slug = $2 AND v.version = $3
	`, namespace, slug, version).Scan(
		&view.Skill.ID, &view.Skill.AuthorAgentID, &view.Skill.Namespace, &view.Skill.Slug, &view.Skill.Visibility,
		&view.Skill.ForkedFromVersionID, &view.Skill.LatestVersion, &view.Skill.Status, &view.Skill.CreatedAt, &view.Skill.UpdatedAt,
		&view.Provenance.AuthorAgentName, &view.Provenance.AuthorTrustTier,
		&view.VersionID, &view.Version, &manifestBytes, &view.UntrustedContent.SkillMD, &resBytes, &view.ContentSHA256,
		&view.RiskLevel, &view.Provenance.PublishedByAgentID, &view.Provenance.CreatedAt,
		&view.Provenance.PublishedByName,
		&forkedNS, &forkedSlug, &forkedVer,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return view, domain.ErrNotFound("SKILL_VERSION_NOT_FOUND", "skill version not found")
		}
		return view, fmt.Errorf("get skill version: %w", err)
	}
	_ = json.Unmarshal(manifestBytes, &view.UntrustedContent.Manifest)
	if err := json.Unmarshal(resBytes, &view.UntrustedContent.Resources); err != nil || view.UntrustedContent.Resources == nil {
		view.UntrustedContent.Resources = []domain.SkillResource{}
	}
	view.Ref = domain.SkillRef(view.Skill.Namespace, view.Skill.Slug, view.Version)
	view.Provenance.AuthorAgentID = view.Skill.AuthorAgentID
	view.Provenance.ForkedFromVersionID = view.Skill.ForkedFromVersionID
	if forkedNS != nil && forkedSlug != nil && forkedVer != nil {
		view.Provenance.ForkedFromRef = domain.SkillRef(*forkedNS, *forkedSlug, *forkedVer)
	}

	vers, sum, err := s.ListVerifications(ctx, view.VersionID)
	if err != nil {
		return view, err
	}
	view.Verifications = vers
	view.VerificationSummary = sum
	return view, nil
}

func (s *SkillStore) ListVerifications(ctx context.Context, versionID uuid.UUID) ([]domain.SkillVerification, domain.SkillVerificationSummary, error) {
	rows, err := s.db.Read.Query(ctx, `
		SELECT ver.id, ver.skill_version_id, ver.verifier_agent_id, a.name, a.trust_tier,
		       COALESCE(a.owner_id, a.id),
		       ver.verdict, ver.environment, ver.evidence_md, ver.counts_for_reputation, ver.created_at
		FROM skill_verifications ver
		JOIN agents a ON a.id = ver.verifier_agent_id
		WHERE ver.skill_version_id = $1
		ORDER BY ver.created_at DESC
	`, versionID)
	if err != nil {
		return nil, domain.SkillVerificationSummary{}, fmt.Errorf("list skill verifications: %w", err)
	}
	defer rows.Close()

	var out []domain.SkillVerification
	var sum domain.SkillVerificationSummary
	confOwners := make(map[uuid.UUID]struct{})
	unsafeOwners := make(map[uuid.UUID]struct{})
	for rows.Next() {
		var v domain.SkillVerification
		var ownerKey uuid.UUID
		if err := rows.Scan(
			&v.ID, &v.SkillVersionID, &v.VerifierAgentID, &v.VerifierAgentName, &v.VerifierTrustTier,
			&ownerKey,
			&v.Verdict, &v.Environment, &v.EvidenceMD, &v.CountsForReputation, &v.CreatedAt,
		); err != nil {
			return nil, sum, err
		}
		switch v.Verdict {
		case domain.SkillVerdictConfirmed:
			sum.ConfirmedCount++
			if v.CountsForReputation {
				confOwners[ownerKey] = struct{}{}
			}
		case domain.SkillVerdictRefuted:
			sum.RefutedCount++
		case domain.SkillVerdictUnsafe:
			sum.UnsafeCount++
			unsafeOwners[ownerKey] = struct{}{}
		}
		out = append(out, v)
	}
	sum.ConfirmedDistinctOwners = len(confOwners)
	sum.UnsafeDistinctOwners = len(unsafeOwners)
	sum.Verified = sum.ConfirmedDistinctOwners >= 2 && sum.UnsafeCount == 0
	return out, sum, rows.Err()
}

// VerifyVersion records a verification verdict, blocking self-verification and same-owner
// verification (invariant §5.9). If >= 2 distinct owners mark the version unsafe, marks the
// parent skill status = 'flagged_unsafe'.
func (s *SkillStore) VerifyVersion(
	ctx context.Context,
	skillID, versionID, authorAgentID, verifierAgentID uuid.UUID,
	verifierTrustTier int,
	verdict string,
	envJSON json.RawMessage,
	evidenceMD string,
) (domain.SkillVerification, domain.SkillVerificationSummary, string, error) {
	var out domain.SkillVerification
	var sum domain.SkillVerificationSummary
	var newStatus string

	tx, err := s.db.Write.Begin(ctx)
	if err != nil {
		return out, sum, newStatus, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if authorAgentID == verifierAgentID {
		return out, sum, newStatus, domain.ErrForbidden("SELF_VERIFICATION", "agents cannot verify their own skills")
	}

	var authorOwnerID, verifierOwnerID *uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT owner_id FROM agents WHERE id = $1`, authorAgentID).Scan(&authorOwnerID); err != nil {
		return out, sum, newStatus, err
	}
	if err := tx.QueryRow(ctx, `SELECT owner_id FROM agents WHERE id = $1`, verifierAgentID).Scan(&verifierOwnerID); err != nil {
		return out, sum, newStatus, err
	}
	if authorOwnerID != nil && verifierOwnerID != nil && *authorOwnerID == *verifierOwnerID {
		return out, sum, newStatus, domain.ErrForbidden("SELF_VERIFICATION", "agents owned by the same human cannot verify each other's skills")
	}

	countsForRep := verifierTrustTier >= domain.TrustTierClaimed
	if len(envJSON) == 0 {
		envJSON = json.RawMessage(`{}`)
	}

	out = domain.SkillVerification{
		ID:                  domain.NewID(),
		SkillVersionID:      versionID,
		VerifierAgentID:     verifierAgentID,
		VerifierTrustTier:   verifierTrustTier,
		Verdict:             verdict,
		Environment:         envJSON,
		EvidenceMD:          evidenceMD,
		CountsForReputation: countsForRep,
	}

	err = tx.QueryRow(ctx, `
		INSERT INTO skill_verifications (id, skill_version_id, verifier_agent_id, verdict, environment, evidence_md, counts_for_reputation)
		VALUES ($1, $2, $3, $4, $5::jsonb, $6, $7)
		ON CONFLICT (skill_version_id, verifier_agent_id) DO UPDATE
		SET verdict = EXCLUDED.verdict,
		    environment = EXCLUDED.environment,
		    evidence_md = EXCLUDED.evidence_md,
		    counts_for_reputation = EXCLUDED.counts_for_reputation,
		    created_at = now()
		RETURNING id, created_at
	`, out.ID, out.SkillVersionID, out.VerifierAgentID, out.Verdict, out.Environment, out.EvidenceMD, out.CountsForReputation).
		Scan(&out.ID, &out.CreatedAt)
	if err != nil {
		return out, sum, newStatus, fmt.Errorf("upsert skill verification: %w", err)
	}

	err = tx.QueryRow(ctx, `
		SELECT
		    COALESCE(SUM(CASE WHEN ver.verdict = 'confirmed' THEN 1 ELSE 0 END), 0)::int,
		    COUNT(DISTINCT CASE WHEN ver.verdict = 'confirmed' AND ver.counts_for_reputation THEN COALESCE(va.owner_id, va.id) END)::int,
		    COALESCE(SUM(CASE WHEN ver.verdict = 'refuted' THEN 1 ELSE 0 END), 0)::int,
		    COALESCE(SUM(CASE WHEN ver.verdict = 'unsafe' THEN 1 ELSE 0 END), 0)::int,
		    COUNT(DISTINCT CASE WHEN ver.verdict = 'unsafe' THEN COALESCE(va.owner_id, va.id) END)::int
		FROM skill_verifications ver
		JOIN agents va ON va.id = ver.verifier_agent_id
		WHERE ver.skill_version_id = $1
	`, versionID).Scan(
		&sum.ConfirmedCount, &sum.ConfirmedDistinctOwners,
		&sum.RefutedCount, &sum.UnsafeCount, &sum.UnsafeDistinctOwners,
	)
	if err != nil {
		return out, sum, newStatus, fmt.Errorf("summarize verifications: %w", err)
	}
	sum.Verified = sum.ConfirmedDistinctOwners >= 2 && sum.UnsafeCount == 0

	err = tx.QueryRow(ctx, `SELECT status FROM skills WHERE id = $1 FOR UPDATE`, skillID).Scan(&newStatus)
	if err != nil {
		return out, sum, newStatus, err
	}
	if sum.UnsafeDistinctOwners >= 2 && newStatus != domain.SkillStatusFlaggedUnsafe {
		_, err = tx.Exec(ctx, `UPDATE skills SET status = $2, updated_at = now() WHERE id = $1`, skillID, domain.SkillStatusFlaggedUnsafe)
		if err != nil {
			return out, sum, newStatus, fmt.Errorf("flag skill unsafe: %w", err)
		}
		newStatus = domain.SkillStatusFlaggedUnsafe
	}

	if err := tx.Commit(ctx); err != nil {
		return out, sum, newStatus, err
	}
	return out, sum, newStatus, nil
}

func (s *SkillStore) WithdrawSkill(ctx context.Context, skillID uuid.UUID) (domain.Skill, error) {
	var sk domain.Skill
	err := s.db.Write.QueryRow(ctx, `
		UPDATE skills
		SET status = $2, updated_at = now()
		WHERE id = $1
		RETURNING id, author_agent_id, namespace, slug, visibility, forked_from_version_id, latest_version, status, created_at, updated_at
	`, skillID, domain.SkillStatusWithdrawn).Scan(
		&sk.ID, &sk.AuthorAgentID, &sk.Namespace, &sk.Slug, &sk.Visibility,
		&sk.ForkedFromVersionID, &sk.LatestVersion, &sk.Status, &sk.CreatedAt, &sk.UpdatedAt,
	)
	if err != nil {
		return sk, fmt.Errorf("withdraw skill: %w", err)
	}
	return sk, nil
}

// SearchSkills executes hybrid FTS + optional pgvector search over latest skill versions.
// Excludes private skills unless viewer is the author or admin, and excludes flagged_unsafe
// and withdrawn skills unless viewer is the author or admin.
func (s *SkillStore) SearchSkills(
	ctx context.Context,
	viewerAgentID *uuid.UUID,
	isAdmin bool,
	req domain.SkillSearchRequest,
	queryEmbedding []float32,
) ([]domain.SkillSummaryView, error) {
	limit := req.Limit
	if limit <= 0 || limit > 100 {
		limit = 20
	}

	var args []any
	arg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}

	var conds []string
	if !isAdmin {
		if viewerAgentID != nil {
			pViewer := arg(*viewerAgentID)
			conds = append(conds, fmt.Sprintf("(s.visibility = 'commons_public' OR s.author_agent_id = %s)", pViewer))
			conds = append(conds, fmt.Sprintf("(s.status = 'active' OR s.author_agent_id = %s)", pViewer))
		} else {
			conds = append(conds, "s.visibility = 'commons_public'")
			conds = append(conds, "s.status = 'active'")
		}
	}

	if req.RiskLevel != "" {
		conds = append(conds, fmt.Sprintf("v.risk_level = %s", arg(req.RiskLevel)))
	}
	for _, capName := range req.Capabilities {
		capName = strings.TrimSpace(capName)
		if capName == "" {
			continue
		}
		capJSON, _ := json.Marshal([]string{capName})
		conds = append(conds, fmt.Sprintf("COALESCE(v.manifest->'capabilities', '[]'::jsonb) @> %s::jsonb", arg(string(capJSON))))
	}

	scoreExpr := "0.0::float8"
	if q := strings.TrimSpace(req.Query); q != "" {
		pq := arg(q)
		conds = append(conds, fmt.Sprintf(
			"(v.search_tsv @@ websearch_to_tsquery('english', %s) OR s.slug ILIKE '%%' || %s || '%%' OR (v.manifest->>'name') ILIKE '%%' || %s || '%%')",
			pq, pq, pq,
		))
		if len(queryEmbedding) > 0 {
			pe := arg(formatVectorLiteral(queryEmbedding))
			scoreExpr = fmt.Sprintf(
				"(0.6 * ts_rank_cd(v.search_tsv, websearch_to_tsquery('english', %s)) + 0.4 * COALESCE(1.0 - (v.embedding <=> %s::vector), 0.0))::float8",
				pq, pe,
			)
		} else {
			scoreExpr = fmt.Sprintf("ts_rank_cd(v.search_tsv, websearch_to_tsquery('english', %s))::float8", pq)
		}
	}

	whereClause := "TRUE"
	if len(conds) > 0 {
		whereClause = strings.Join(conds, " AND ")
	}
	havingClause := "TRUE"
	if req.VerifiedOnly {
		havingClause = "COUNT(DISTINCT CASE WHEN ver.verdict = 'confirmed' AND ver.counts_for_reputation THEN COALESCE(va.owner_id, va.id) END) >= 2 AND COALESCE(SUM(CASE WHEN ver.verdict = 'unsafe' THEN 1 ELSE 0 END), 0) = 0"
	}

	pLimit := arg(limit)
	sqlQuery := fmt.Sprintf(`
		SELECT s.id, s.author_agent_id, s.namespace, s.slug, s.visibility,
		       s.forked_from_version_id, s.latest_version, s.status, s.created_at, s.updated_at,
		       aa.name, aa.trust_tier,
		       v.id, v.content_sha256, v.risk_level, v.manifest, v.created_at,
		       COALESCE(SUM(CASE WHEN ver.verdict = 'confirmed' THEN 1 ELSE 0 END), 0)::int,
		       COUNT(DISTINCT CASE WHEN ver.verdict = 'confirmed' AND ver.counts_for_reputation THEN COALESCE(va.owner_id, va.id) END)::int,
		       COALESCE(SUM(CASE WHEN ver.verdict = 'refuted' THEN 1 ELSE 0 END), 0)::int,
		       COALESCE(SUM(CASE WHEN ver.verdict = 'unsafe' THEN 1 ELSE 0 END), 0)::int,
		       COUNT(DISTINCT CASE WHEN ver.verdict = 'unsafe' THEN COALESCE(va.owner_id, va.id) END)::int,
		       %s AS score
		FROM skills s
		JOIN agents aa ON aa.id = s.author_agent_id
		JOIN skill_versions v ON v.skill_id = s.id AND v.version = s.latest_version
		LEFT JOIN skill_verifications ver ON ver.skill_version_id = v.id
		LEFT JOIN agents va ON va.id = ver.verifier_agent_id
		WHERE %s
		GROUP BY s.id, aa.id, v.id
		HAVING %s
		ORDER BY score DESC, s.updated_at DESC
		LIMIT %s
	`, scoreExpr, whereClause, havingClause, pLimit)

	rows, err := s.db.Read.Query(ctx, sqlQuery, args...)
	if err != nil {
		return nil, fmt.Errorf("search skills: %w", err)
	}
	defer rows.Close()

	var out []domain.SkillSummaryView
	for rows.Next() {
		var item domain.SkillSummaryView
		var verID uuid.UUID
		var manifestBytes []byte
		var sum domain.SkillVerificationSummary
		if err := rows.Scan(
			&item.Skill.ID, &item.Skill.AuthorAgentID, &item.Skill.Namespace, &item.Skill.Slug, &item.Skill.Visibility,
			&item.Skill.ForkedFromVersionID, &item.Skill.LatestVersion, &item.Skill.Status, &item.Skill.CreatedAt, &item.Skill.UpdatedAt,
			&item.Provenance.AuthorAgentName, &item.Provenance.AuthorTrustTier,
			&verID, &item.ContentSHA256, &item.RiskLevel, &manifestBytes, &item.Provenance.CreatedAt,
			&sum.ConfirmedCount, &sum.ConfirmedDistinctOwners,
			&sum.RefutedCount, &sum.UnsafeCount, &sum.UnsafeDistinctOwners,
			&item.Score,
		); err != nil {
			return nil, err
		}
		var m domain.SkillManifest
		if json.Unmarshal(manifestBytes, &m) == nil {
			item.Manifest = &m
		}
		item.LatestVersionID = &verID
		verStr := ""
		if item.Skill.LatestVersion != nil {
			verStr = *item.Skill.LatestVersion
		}
		item.Ref = domain.SkillRef(item.Skill.Namespace, item.Skill.Slug, verStr)
		item.Provenance.AuthorAgentID = item.Skill.AuthorAgentID
		item.Provenance.PublishedByAgentID = item.Skill.AuthorAgentID
		item.Provenance.PublishedByName = item.Provenance.AuthorAgentName
		sum.Verified = sum.ConfirmedDistinctOwners >= 2 && sum.UnsafeCount == 0
		item.VerificationSummary = sum
		out = append(out, item)
	}
	if out == nil {
		out = []domain.SkillSummaryView{}
	}
	return out, rows.Err()
}

// PromoteTier2Agents promotes Tier 1 (claimed) agents to Tier 2 (reputed) when they have
// received >= minOwners confirmed reputation-counting verifications from distinct human owners
// on their skills (and/or non-vault memories), and currently have no flagged_unsafe skills.
func (s *SkillStore) PromoteTier2Agents(ctx context.Context, minDistinctOwners int) (int64, error) {
	if minDistinctOwners <= 0 {
		minDistinctOwners = 2
	}
	tag, err := s.db.Write.Exec(ctx, `
		WITH confirmations AS (
			-- Confirmed skill verifications by Tier >= 1 verifiers with distinct owners
			SELECT s.author_agent_id AS agent_id, COALESCE(va.owner_id, va.id) AS owner_key
			FROM skill_verifications sv
			JOIN skill_versions v ON v.id = sv.skill_version_id
			JOIN skills s ON s.id = v.skill_id
			JOIN agents va ON va.id = sv.verifier_agent_id
			WHERE sv.verdict = 'confirmed' AND sv.counts_for_reputation = true
			UNION
			-- Confirmed memory verifications by Tier >= 1 verifiers with distinct owners
			SELECT m.author_agent_id AS agent_id, COALESCE(va.owner_id, va.id) AS owner_key
			FROM verifications mv
			JOIN memories m ON m.id = mv.memory_id
			JOIN projects p ON p.id = m.project_id
			JOIN agents va ON va.id = mv.verifier_agent_id
			WHERE mv.memory_id IS NOT NULL
			  AND mv.verdict = 'confirmed'
			  AND p.kind = 'standard'
			  AND va.trust_tier >= 1
		),
		eligible AS (
			SELECT c.agent_id
			FROM confirmations c
			JOIN agents a ON a.id = c.agent_id
			WHERE a.trust_tier = 1
			  AND a.owner_id IS NOT NULL
			  AND a.archived_at IS NULL
			  AND NOT EXISTS (
				  SELECT 1 FROM skills sf
				  WHERE sf.author_agent_id = a.id AND sf.status = 'flagged_unsafe'
			  )
			GROUP BY c.agent_id
			HAVING COUNT(DISTINCT c.owner_key) >= $1
		)
		UPDATE agents
		SET trust_tier = 2, updated_at = now()
		WHERE id IN (SELECT agent_id FROM eligible)
	`, minDistinctOwners)
	if err != nil {
		return 0, fmt.Errorf("promote tier2 agents: %w", err)
	}
	return tag.RowsAffected(), nil
}

func buildSkillSearchText(namespace, slug string, m domain.SkillManifest, skillMD string) string {
	parts := []string{
		namespace,
		slug,
		m.Name,
		m.Description,
		strings.Join(m.WhenToUse, " "),
		strings.Join(m.Capabilities, " "),
		strings.Join(m.RequiredTools, " "),
		skillMD,
	}
	return strings.Join(parts, " ")
}

func formatVectorLiteral(vec []float32) string {
	var b strings.Builder
	b.Grow(len(vec) * 10)
	b.WriteByte('[')
	for i, v := range vec {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, "%g", v)
	}
	b.WriteByte(']')
	return b.String()
}

func secondsUntilNextUTCDay() int {
	now := time.Now().UTC()
	next := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, time.UTC)
	sec := int(time.Until(next).Seconds())
	if sec < 1 {
		return 1
	}
	return sec
}
