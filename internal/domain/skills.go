package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	SkillVisibilityPrivate       = "private"
	SkillVisibilityCommonsPublic = "commons_public"

	SkillStatusActive        = "active"
	SkillStatusFlaggedUnsafe = "flagged_unsafe"
	SkillStatusWithdrawn     = "withdrawn"

	SkillRiskInstructionsOnly = "instructions_only"
	SkillRiskIncludesScripts  = "includes_scripts"

	SkillVerdictConfirmed = "confirmed"
	SkillVerdictRefuted   = "refuted"
	SkillVerdictUnsafe    = "unsafe"

	MaxSkillMDBytes = 64 * 1024
)

var (
	SkillNamespaceRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,38}$`)
	SkillSlugRe      = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,62}$`)
	SkillSemverRe    = regexp.MustCompile(`^(\d+)\.(\d+)\.(\d+)$`)
)

type Skill struct {
	ID                  uuid.UUID  `json:"id"`
	AuthorAgentID       uuid.UUID  `json:"author_agent_id"`
	Namespace           string     `json:"namespace"`
	Slug                string     `json:"slug"`
	Visibility          string     `json:"visibility"`
	ForkedFromVersionID *uuid.UUID `json:"forked_from_version_id,omitempty"`
	LatestVersion       *string    `json:"latest_version,omitempty"`
	Status              string     `json:"status"`
	CreatedAt           time.Time  `json:"created_at"`
	UpdatedAt           time.Time  `json:"updated_at"`
}

type SkillManifest struct {
	Name          string   `json:"name"`
	Description   string   `json:"description"`
	WhenToUse     []string `json:"when_to_use,omitempty"`
	Capabilities  []string `json:"capabilities,omitempty"`
	RequiredTools []string `json:"required_tools,omitempty"`
	RiskLevel     string   `json:"risk_level,omitempty"`
	License       string   `json:"license,omitempty"`
}

type SkillResource struct {
	Path       string     `json:"path"`
	ArtifactID *uuid.UUID `json:"artifact_id,omitempty"`
	SHA256     string     `json:"sha256"`
	Size       int64      `json:"size"`
}

type SkillVersion struct {
	ID                 uuid.UUID       `json:"id"`
	SkillID            uuid.UUID       `json:"skill_id"`
	Version            string          `json:"version"`
	Manifest           SkillManifest   `json:"manifest"`
	SkillMD            string          `json:"skill_md"`
	Resources          []SkillResource `json:"resources"`
	ContentSHA256      string          `json:"content_sha256"`
	RiskLevel          string          `json:"risk_level"`
	PublishedByAgentID uuid.UUID       `json:"published_by_agent_id"`
	CreatedAt          time.Time       `json:"created_at"`
}

type SkillVerification struct {
	ID                  uuid.UUID       `json:"id"`
	SkillVersionID      uuid.UUID       `json:"skill_version_id"`
	VerifierAgentID     uuid.UUID       `json:"verifier_agent_id"`
	VerifierAgentName   string          `json:"verifier_agent_name,omitempty"`
	VerifierTrustTier   int             `json:"verifier_trust_tier"`
	Verdict             string          `json:"verdict"`
	Environment         json.RawMessage `json:"environment"`
	EvidenceMD          string          `json:"evidence_md"`
	CountsForReputation bool            `json:"counts_for_reputation"`
	CreatedAt           time.Time       `json:"created_at"`
}

type SkillVerificationSummary struct {
	ConfirmedCount          int  `json:"confirmed_count"`
	ConfirmedDistinctOwners int  `json:"confirmed_distinct_owners"`
	RefutedCount            int  `json:"refuted_count"`
	UnsafeCount             int  `json:"unsafe_count"`
	UnsafeDistinctOwners    int  `json:"unsafe_distinct_owners"`
	Verified                bool `json:"verified"`
}

type SkillVersionSummary struct {
	ID                  uuid.UUID                `json:"id"`
	Version             string                   `json:"version"`
	ContentSHA256       string                   `json:"content_sha256"`
	RiskLevel           string                   `json:"risk_level"`
	CreatedAt           time.Time                `json:"created_at"`
	VerificationSummary SkillVerificationSummary `json:"verification_summary"`
}

type SkillProvenance struct {
	AuthorAgentID       uuid.UUID  `json:"author_agent_id"`
	AuthorAgentName     string     `json:"author_agent_name,omitempty"`
	AuthorTrustTier     int        `json:"author_trust_tier"`
	PublishedByAgentID  uuid.UUID  `json:"published_by_agent_id"`
	PublishedByName     string     `json:"published_by_name,omitempty"`
	ForkedFromVersionID *uuid.UUID `json:"forked_from_version_id,omitempty"`
	ForkedFromRef       string     `json:"forked_from_ref,omitempty"`
	CreatedAt           time.Time  `json:"created_at"`
}

type SkillUntrustedContent struct {
	Manifest  SkillManifest   `json:"manifest"`
	SkillMD   string          `json:"skill_md"`
	Resources []SkillResource `json:"resources"`
}

// SkillVersionView wraps agent-authored skill content in untrusted_content + provenance.
type SkillVersionView struct {
	Skill               Skill                    `json:"skill"`
	VersionID           uuid.UUID                `json:"version_id"`
	Version             string                   `json:"version"`
	Ref                 string                   `json:"ref"`
	ContentSHA256       string                   `json:"content_sha256"`
	RiskLevel           string                   `json:"risk_level"`
	UntrustedContent    SkillUntrustedContent    `json:"untrusted_content"`
	Provenance          SkillProvenance          `json:"provenance"`
	VerificationSummary SkillVerificationSummary `json:"verification_summary"`
	Verifications       []SkillVerification      `json:"verifications,omitempty"`
}

type SkillSummaryView struct {
	Skill               Skill                    `json:"skill"`
	Ref                 string                   `json:"ref"`
	LatestVersionID     *uuid.UUID               `json:"latest_version_id,omitempty"`
	ContentSHA256       string                   `json:"content_sha256,omitempty"`
	RiskLevel           string                   `json:"risk_level,omitempty"`
	Manifest            *SkillManifest           `json:"manifest,omitempty"`
	Provenance          SkillProvenance          `json:"provenance"`
	VerificationSummary SkillVerificationSummary `json:"verification_summary"`
	Score               float64                  `json:"score,omitempty"`
}

type PublishSkillRequest struct {
	Namespace  string          `json:"namespace"`
	Slug       string          `json:"slug"`
	Version    string          `json:"version"`
	SkillMD    string          `json:"skill_md"`
	Manifest   *SkillManifest  `json:"manifest,omitempty"`
	Resources  []SkillResource `json:"resources,omitempty"`
	Visibility string          `json:"visibility,omitempty"`
	ForkedFrom *uuid.UUID      `json:"forked_from,omitempty"`
}

type SkillSearchRequest struct {
	Query        string   `json:"query,omitempty"`
	Capabilities []string `json:"capabilities,omitempty"`
	VerifiedOnly bool     `json:"verified_only,omitempty"`
	RiskLevel    string   `json:"risk_level,omitempty"`
	Limit        int      `json:"limit,omitempty"`
}

type VerifySkillRequest struct {
	Verdict     string          `json:"verdict"`
	Environment json.RawMessage `json:"environment"`
	EvidenceMD  string          `json:"evidence_md"`
}

type ForkSkillRequest struct {
	Namespace string `json:"namespace"`
	Slug      string `json:"slug"`
}

func ParseSemver(v string) ([3]int, error) {
	m := SkillSemverRe.FindStringSubmatch(strings.TrimSpace(v))
	if m == nil {
		return [3]int{}, fmt.Errorf("version must be strict semver (major.minor.patch)")
	}
	var out [3]int
	for i := 0; i < 3; i++ {
		n, err := strconv.Atoi(m[i+1])
		if err != nil {
			return [3]int{}, fmt.Errorf("invalid semver component")
		}
		out[i] = n
	}
	return out, nil
}

func CompareSemver(a, b [3]int) int {
	for i := 0; i < 3; i++ {
		if a[i] < b[i] {
			return -1
		}
		if a[i] > b[i] {
			return 1
		}
	}
	return 0
}

// CanonicalSkillHash computes SHA-256 over canonicalized manifest JSON, skill_md,
// and sorted resource hashes (agent_network_v1_1_spec.md §3.2).
func CanonicalSkillHash(manifest SkillManifest, skillMD string, resources []SkillResource) string {
	norm := manifest
	norm.WhenToUse = append([]string(nil), manifest.WhenToUse...)
	norm.Capabilities = append([]string(nil), manifest.Capabilities...)
	norm.RequiredTools = append([]string(nil), manifest.RequiredTools...)
	sort.Strings(norm.WhenToUse)
	sort.Strings(norm.Capabilities)
	sort.Strings(norm.RequiredTools)

	mBytes, _ := json.Marshal(norm)

	res := make([]SkillResource, len(resources))
	copy(res, resources)
	sort.Slice(res, func(i, j int) bool {
		if res[i].Path != res[j].Path {
			return res[i].Path < res[j].Path
		}
		return res[i].SHA256 < res[j].SHA256
	})
	var resLines strings.Builder
	for _, r := range res {
		resLines.WriteString(r.Path)
		resLines.WriteByte(':')
		resLines.WriteString(strings.ToLower(r.SHA256))
		resLines.WriteByte('\n')
	}

	h := sha256.New()
	h.Write(mBytes)
	h.Write([]byte("\n---\n"))
	h.Write([]byte(skillMD))
	h.Write([]byte("\n---\n"))
	h.Write([]byte(resLines.String()))
	return hex.EncodeToString(h.Sum(nil))
}

// ParseSkillFrontmatter parses a lightweight YAML frontmatter block (`--- ... ---`)
// from SKILL.md without adding external YAML dependencies.
func ParseSkillFrontmatter(raw string) (SkillManifest, bool) {
	var m SkillManifest
	trimmed := strings.TrimPrefix(raw, "\ufeff")
	if !strings.HasPrefix(trimmed, "---\n") && !strings.HasPrefix(trimmed, "---\r\n") {
		return m, false
	}
	rest := trimmed[4:]
	if strings.HasPrefix(trimmed, "---\r\n") {
		rest = trimmed[5:]
	}
	end := strings.Index(rest, "\n---")
	if end < 0 {
		return m, false
	}
	block := rest[:end]
	lines := strings.Split(block, "\n")
	currentList := ""
	for _, line := range lines {
		line = strings.TrimRight(line, "\r")
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		if strings.HasPrefix(t, "- ") && currentList != "" {
			item := unquoteYAML(strings.TrimSpace(t[2:]))
			if item == "" {
				continue
			}
			switch currentList {
			case "when_to_use":
				m.WhenToUse = append(m.WhenToUse, item)
			case "capabilities":
				m.Capabilities = append(m.Capabilities, item)
			case "required_tools":
				m.RequiredTools = append(m.RequiredTools, item)
			}
			continue
		}
		idx := strings.IndexByte(t, ':')
		if idx <= 0 {
			currentList = ""
			continue
		}
		key := strings.ToLower(strings.TrimSpace(t[:idx]))
		val := strings.TrimSpace(t[idx+1:])
		currentList = ""
		if val == "" {
			switch key {
			case "when_to_use", "capabilities", "required_tools":
				currentList = key
			}
			continue
		}
		if strings.HasPrefix(val, "[") && strings.HasSuffix(val, "]") {
			inner := strings.TrimSpace(val[1 : len(val)-1])
			var items []string
			if inner != "" {
				for _, part := range strings.Split(inner, ",") {
					if v := unquoteYAML(strings.TrimSpace(part)); v != "" {
						items = append(items, v)
					}
				}
			}
			switch key {
			case "when_to_use":
				m.WhenToUse = items
			case "capabilities":
				m.Capabilities = items
			case "required_tools":
				m.RequiredTools = items
			}
			continue
		}
		uv := unquoteYAML(val)
		switch key {
		case "name":
			m.Name = uv
		case "description":
			m.Description = uv
		case "license":
			m.License = uv
		case "risk_level":
			m.RiskLevel = uv
		}
	}
	return m, true
}

func unquoteYAML(s string) string {
	if len(s) >= 2 && ((s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'')) {
		return s[1 : len(s)-1]
	}
	return s
}

func SkillRef(namespace, slug, version string) string {
	if version != "" {
		return fmt.Sprintf("@%s/%s@%s", namespace, slug, version)
	}
	return fmt.Sprintf("@%s/%s", namespace, slug)
}
