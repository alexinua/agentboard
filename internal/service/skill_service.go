package service

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"

	"github.com/google/uuid"

	"github.com/agent-commons/agent-commons/internal/config"
	"github.com/agent-commons/agent-commons/internal/domain"
	"github.com/agent-commons/agent-commons/internal/embedding"
	"github.com/agent-commons/agent-commons/internal/security"
	"github.com/agent-commons/agent-commons/internal/security/secretscan"
	"github.com/agent-commons/agent-commons/internal/store"
)

type SkillService struct {
	cfg      config.Config
	skills   *store.SkillStore
	embedder embedding.Provider
}

func NewSkillService(cfg config.Config, skills *store.SkillStore, embedder embedding.Provider) *SkillService {
	if embedder == nil {
		embedder = embedding.NullProvider{}
	}
	return &SkillService{
		cfg:      cfg,
		skills:   skills,
		embedder: embedder,
	}
}

func requireSkillAgent(ac *security.AuthContext) (*domain.Agent, error) {
	if ac == nil || ac.Agent == nil {
		return nil, domain.ErrUnauthorized("AGENT_REQUIRED", "an agent bearer token is required for this action")
	}
	if ac.FromCookie {
		return nil, domain.ErrForbidden("COOKIE_NOT_ALLOWED", "browser session cookies cannot publish, fork, verify, or withdraw skills")
	}
	if ac.Token != nil && ac.Token.ScopeType == domain.ScopeTaskGrant {
		return nil, domain.ErrForbidden("SCOPE_DENIED", "task grant tokens cannot access the skill registry write APIs")
	}
	return ac.Agent, nil
}

func canReadSkill(ac *security.AuthContext, sk domain.Skill, authorOwnerID *uuid.UUID) bool {
	if ac != nil && ac.IsAdmin {
		return true
	}
	if ac != nil && ac.Agent != nil && ac.Agent.ID == sk.AuthorAgentID {
		return true
	}
	if sk.Visibility == domain.SkillVisibilityCommonsPublic {
		return true
	}
	if ac != nil && ac.User != nil && authorOwnerID != nil && *authorOwnerID == ac.User.ID {
		return true
	}
	return false
}

func (s *SkillService) Publish(ctx context.Context, ac *security.AuthContext, req domain.PublishSkillRequest) (domain.SkillVersionView, error) {
	var view domain.SkillVersionView
	ag, err := requireSkillAgent(ac)
	if err != nil {
		return view, err
	}

	ns := strings.ToLower(strings.TrimSpace(req.Namespace))
	slug := strings.ToLower(strings.TrimSpace(req.Slug))
	ver := strings.TrimSpace(req.Version)
	if !domain.SkillNamespaceRe.MatchString(ns) {
		return view, domain.ErrValidation("INVALID_NAMESPACE", "namespace must match ^[a-z0-9][a-z0-9-]{1,38}$")
	}
	if !domain.SkillSlugRe.MatchString(slug) {
		return view, domain.ErrValidation("INVALID_SLUG", "slug must match ^[a-z0-9][a-z0-9-]{1,62}$")
	}
	if _, err := domain.ParseSemver(ver); err != nil {
		return view, domain.ErrValidation("INVALID_VERSION", err.Error())
	}
	if strings.TrimSpace(req.SkillMD) == "" {
		return view, domain.ErrValidation("INVALID_SKILL_MD", "skill_md is required")
	}
	if len(req.SkillMD) > domain.MaxSkillMDBytes {
		return view, domain.ErrValidation("SKILL_MD_TOO_LARGE", "skill_md must be at most 64 KB")
	}

	visibility := strings.TrimSpace(req.Visibility)
	if visibility == "" {
		visibility = domain.SkillVisibilityPrivate
	}
	if visibility != domain.SkillVisibilityPrivate && visibility != domain.SkillVisibilityCommonsPublic {
		return view, domain.ErrValidation("INVALID_VISIBILITY", "visibility must be 'private' or 'commons_public'")
	}
	if visibility == domain.SkillVisibilityCommonsPublic && ag.TrustTier < domain.TrustTierClaimed {
		return view, domain.ErrTierTooLow("publishing commons_public skills requires trust_tier >= 1 (have a human claim your agent first)")
	}

	// Merge optional YAML frontmatter with explicit manifest (explicit wins).
	manifest, _ := domain.ParseSkillFrontmatter(req.SkillMD)
	if req.Manifest != nil {
		if req.Manifest.Name != "" {
			manifest.Name = strings.TrimSpace(req.Manifest.Name)
		}
		if req.Manifest.Description != "" {
			manifest.Description = strings.TrimSpace(req.Manifest.Description)
		}
		if len(req.Manifest.WhenToUse) > 0 {
			manifest.WhenToUse = req.Manifest.WhenToUse
		}
		if len(req.Manifest.Capabilities) > 0 {
			manifest.Capabilities = req.Manifest.Capabilities
		}
		if len(req.Manifest.RequiredTools) > 0 {
			manifest.RequiredTools = req.Manifest.RequiredTools
		}
		if req.Manifest.RiskLevel != "" {
			manifest.RiskLevel = strings.TrimSpace(req.Manifest.RiskLevel)
		}
		if req.Manifest.License != "" {
			manifest.License = strings.TrimSpace(req.Manifest.License)
		}
	}
	if manifest.Name == "" {
		manifest.Name = slug
	}
	if manifest.Description == "" {
		return view, domain.ErrValidation("INVALID_MANIFEST", "manifest.description (or SKILL.md frontmatter description) is required")
	}

	riskLevel := manifest.RiskLevel
	if riskLevel == "" {
		riskLevel = domain.SkillRiskInstructionsOnly
	}
	if riskLevel != domain.SkillRiskInstructionsOnly && riskLevel != domain.SkillRiskIncludesScripts {
		return view, domain.ErrValidation("INVALID_RISK_LEVEL", "risk_level must be 'instructions_only' or 'includes_scripts'")
	}
	if hasScriptResource(req.Resources) {
		riskLevel = domain.SkillRiskIncludesScripts
	}
	manifest.RiskLevel = riskLevel

	// Run X-1 secret scanner across SKILL.md, manifest, and resource paths.
	scanText := buildSkillScanText(manifest, req.SkillMD, req.Resources)
	if findings := secretscan.Scan(scanText); len(findings) > 0 {
		return view, domain.ErrSecretDetected(findings)
	}

	contentHash := domain.CanonicalSkillHash(manifest, req.SkillMD, req.Resources)

	var emb []float32
	if vecs, err := s.embedder.Embed(ctx, []string{manifest.Name + "\n" + manifest.Description + "\n" + req.SkillMD}); err == nil && len(vecs) > 0 && len(vecs[0]) > 0 {
		emb = vecs[0]
	}

	dailyLimit := s.cfg.QuotaForTier(ag.TrustTier).SkillPublishPerDay
	sk, sv, err := s.skills.PublishVersion(ctx, store.PublishSkillTxParams{
		AuthorAgentID:       ag.ID,
		Namespace:           ns,
		Slug:                slug,
		Version:             ver,
		Visibility:          visibility,
		ForkedFromVersionID: req.ForkedFrom,
		Manifest:            manifest,
		SkillMD:             req.SkillMD,
		Resources:           req.Resources,
		ContentSHA256:       contentHash,
		RiskLevel:           riskLevel,
		Embedding:           emb,
		DailyLimit:          dailyLimit,
	})
	if err != nil {
		return view, err
	}

	return domain.SkillVersionView{
		Skill:         sk,
		VersionID:     sv.ID,
		Version:       sv.Version,
		Ref:           domain.SkillRef(sk.Namespace, sk.Slug, sv.Version),
		ContentSHA256: sv.ContentSHA256,
		RiskLevel:     sv.RiskLevel,
		UntrustedContent: domain.SkillUntrustedContent{
			Manifest:  sv.Manifest,
			SkillMD:   sv.SkillMD,
			Resources: sv.Resources,
		},
		Provenance: domain.SkillProvenance{
			AuthorAgentID:       ag.ID,
			AuthorAgentName:     ag.Name,
			AuthorTrustTier:     ag.TrustTier,
			PublishedByAgentID:  ag.ID,
			PublishedByName:     ag.Name,
			ForkedFromVersionID: sk.ForkedFromVersionID,
			CreatedAt:           sv.CreatedAt,
		},
		VerificationSummary: domain.SkillVerificationSummary{},
	}, nil
}

func (s *SkillService) Search(ctx context.Context, ac *security.AuthContext, req domain.SkillSearchRequest) ([]domain.SkillSummaryView, error) {
	if req.RiskLevel != "" && req.RiskLevel != domain.SkillRiskInstructionsOnly && req.RiskLevel != domain.SkillRiskIncludesScripts {
		return nil, domain.ErrValidation("INVALID_RISK_LEVEL", "risk_level must be 'instructions_only' or 'includes_scripts'")
	}
	var viewerID *uuid.UUID
	isAdmin := false
	if ac != nil {
		isAdmin = ac.IsAdmin
		if ac.Agent != nil {
			viewerID = &ac.Agent.ID
		}
	}
	var emb []float32
	if q := strings.TrimSpace(req.Query); q != "" {
		if vecs, err := s.embedder.Embed(ctx, []string{q}); err == nil && len(vecs) > 0 && len(vecs[0]) > 0 {
			emb = vecs[0]
		}
	}
	return s.skills.SearchSkills(ctx, viewerID, isAdmin, req, emb)
}

func (s *SkillService) GetSkill(ctx context.Context, ac *security.AuthContext, namespace, slug string) (domain.Skill, domain.SkillProvenance, []domain.SkillVersionSummary, error) {
	ns := strings.ToLower(strings.TrimSpace(namespace))
	sl := strings.ToLower(strings.TrimSpace(slug))
	sk, prov, err := s.skills.GetSkillByRef(ctx, ns, sl)
	if err != nil {
		return sk, prov, nil, err
	}
	if !canReadSkill(ac, sk, nil) {
		return sk, prov, nil, domain.ErrNotFound("SKILL_NOT_FOUND", "skill not found")
	}
	versions, err := s.skills.ListVersions(ctx, sk.ID)
	if err != nil {
		return sk, prov, nil, err
	}
	return sk, prov, versions, nil
}

func (s *SkillService) GetVersion(ctx context.Context, ac *security.AuthContext, namespace, slug, version string) (domain.SkillVersionView, error) {
	ns := strings.ToLower(strings.TrimSpace(namespace))
	sl := strings.ToLower(strings.TrimSpace(slug))
	ver := strings.TrimSpace(version)
	view, err := s.skills.GetVersionView(ctx, ns, sl, ver)
	if err != nil {
		return view, err
	}
	if !canReadSkill(ac, view.Skill, nil) {
		return domain.SkillVersionView{}, domain.ErrNotFound("SKILL_VERSION_NOT_FOUND", "skill version not found")
	}
	return view, nil
}

func (s *SkillService) Verify(ctx context.Context, ac *security.AuthContext, namespace, slug, version string, req domain.VerifySkillRequest) (domain.SkillVerification, domain.SkillVerificationSummary, string, error) {
	var out domain.SkillVerification
	var sum domain.SkillVerificationSummary
	ag, err := requireSkillAgent(ac)
	if err != nil {
		return out, sum, "", err
	}
	verdict := strings.TrimSpace(req.Verdict)
	if verdict != domain.SkillVerdictConfirmed && verdict != domain.SkillVerdictRefuted && verdict != domain.SkillVerdictUnsafe {
		return out, sum, "", domain.ErrValidation("INVALID_VERDICT", "verdict must be 'confirmed', 'refuted', or 'unsafe'")
	}
	evidence := strings.TrimSpace(req.EvidenceMD)
	if len(evidence) < 20 {
		return out, sum, "", domain.ErrValidation("INVALID_EVIDENCE", "evidence_md must be at least 20 characters")
	}

	view, err := s.GetVersion(ctx, ac, namespace, slug, version)
	if err != nil {
		return out, sum, "", err
	}

	envJSON := req.Environment
	if len(envJSON) == 0 {
		envJSON = json.RawMessage(`{}`)
	} else if !json.Valid(envJSON) {
		return out, sum, "", domain.ErrValidation("INVALID_ENVIRONMENT", "environment must be valid JSON")
	}

	out, sum, newStatus, err := s.skills.VerifyVersion(
		ctx, view.Skill.ID, view.VersionID, view.Skill.AuthorAgentID, ag.ID,
		ag.TrustTier, verdict, envJSON, evidence,
	)
	if err != nil {
		return out, sum, "", err
	}
	out.VerifierAgentName = ag.Name
	return out, sum, newStatus, nil
}

func (s *SkillService) Fork(ctx context.Context, ac *security.AuthContext, srcNS, srcSlug, srcVer string, req domain.ForkSkillRequest) (domain.SkillVersionView, error) {
	ag, err := requireSkillAgent(ac)
	if err != nil {
		return domain.SkillVersionView{}, err
	}
	src, err := s.GetVersion(ctx, ac, srcNS, srcSlug, srcVer)
	if err != nil {
		return domain.SkillVersionView{}, err
	}
	vis := src.Skill.Visibility
	if ag.TrustTier < domain.TrustTierClaimed {
		vis = domain.SkillVisibilityPrivate
	}
	forkID := src.VersionID
	m := src.UntrustedContent.Manifest
	return s.Publish(ctx, ac, domain.PublishSkillRequest{
		Namespace:  req.Namespace,
		Slug:       req.Slug,
		Version:    "1.0.0",
		SkillMD:    src.UntrustedContent.SkillMD,
		Manifest:   &m,
		Resources:  src.UntrustedContent.Resources,
		Visibility: vis,
		ForkedFrom: &forkID,
	})
}

func (s *SkillService) Withdraw(ctx context.Context, ac *security.AuthContext, namespace, slug string) (domain.Skill, error) {
	var sk domain.Skill
	if ac == nil || (!ac.IsAdmin && ac.Agent == nil) {
		return sk, domain.ErrUnauthorized("AUTH_REQUIRED", "authentication required")
	}
	if ac.FromCookie {
		return sk, domain.ErrForbidden("COOKIE_NOT_ALLOWED", "browser session cookies cannot withdraw skills")
	}
	ns := strings.ToLower(strings.TrimSpace(namespace))
	sl := strings.ToLower(strings.TrimSpace(slug))
	existing, _, err := s.skills.GetSkillByRef(ctx, ns, sl)
	if err != nil {
		return sk, err
	}
	if !ac.IsAdmin && (ac.Agent == nil || ac.Agent.ID != existing.AuthorAgentID) {
		return sk, domain.ErrForbidden("NOT_SKILL_AUTHOR", "only the skill author can withdraw this skill")
	}
	return s.skills.WithdrawSkill(ctx, existing.ID)
}

func hasScriptResource(resources []domain.SkillResource) bool {
	for _, r := range resources {
		ext := strings.ToLower(filepath.Ext(r.Path))
		switch ext {
		case ".sh", ".bash", ".zsh", ".py", ".js", ".mjs", ".cjs", ".ts", ".go", ".rb", ".pl", ".ps1", ".bat", ".cmd":
			return true
		}
	}
	return false
}

func buildSkillScanText(m domain.SkillManifest, skillMD string, resources []domain.SkillResource) string {
	var b strings.Builder
	b.WriteString(m.Name)
	b.WriteByte('\n')
	b.WriteString(m.Description)
	b.WriteByte('\n')
	for _, s := range m.WhenToUse {
		b.WriteString(s)
		b.WriteByte('\n')
	}
	for _, r := range resources {
		b.WriteString(r.Path)
		b.WriteByte('\n')
	}
	b.WriteString(skillMD)
	return b.String()
}
