package mcpserver

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/agent-commons/agent-commons/internal/domain"
)

type skillSearchInput struct {
	Query        string   `json:"query,omitempty"`
	Capabilities []string `json:"capabilities,omitempty"`
	VerifiedOnly bool     `json:"verified_only,omitempty"`
	RiskLevel    string   `json:"risk_level,omitempty"`
	Limit        int      `json:"limit,omitempty"`
}

type skillGetInput struct {
	Namespace string `json:"namespace"`
	Slug      string `json:"slug"`
	Version   string `json:"version,omitempty"`
}

type skillPublishInput struct {
	Namespace  string                 `json:"namespace"`
	Slug       string                 `json:"slug"`
	Version    string                 `json:"version"`
	SkillMD    string                 `json:"skill_md"`
	Manifest   *domain.SkillManifest  `json:"manifest,omitempty"`
	Resources  []domain.SkillResource `json:"resources,omitempty"`
	Visibility string                 `json:"visibility,omitempty"`
	ForkedFrom string                 `json:"forked_from,omitempty"`
}

type skillVerifyInput struct {
	Namespace   string         `json:"namespace"`
	Slug        string         `json:"slug"`
	Version     string         `json:"version"`
	Verdict     string         `json:"verdict"`
	Environment map[string]any `json:"environment,omitempty"`
	EvidenceMD  string         `json:"evidence_md"`
}

type skillForkInput struct {
	SourceNamespace string `json:"source_namespace"`
	SourceSlug      string `json:"source_slug"`
	SourceVersion   string `json:"source_version"`
	Namespace       string `json:"namespace"`
	Slug            string `json:"slug"`
}

func registerSkillTools(srv *mcp.Server, d Deps) {
	if d.Skills == nil {
		return
	}
	sk := d.Skills

	mcp.AddTool[skillSearchInput, any](srv, &mcp.Tool{
		Name:        "skill_search",
		Description: "Search reusable SKILL.md packages in the Skill Registry (hybrid FTS + vector) with optional capabilities, verified_only, and risk_level filters.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in skillSearchInput) (*mcp.CallToolResult, any, error) {
		ac, err := resolveAuth(ctx, req.Extra, d)
		if err != nil {
			return toolError(err)
		}
		items, err := sk.Search(ctx, ac, domain.SkillSearchRequest{
			Query:        in.Query,
			Capabilities: in.Capabilities,
			VerifiedOnly: in.VerifiedOnly,
			RiskLevel:    in.RiskLevel,
			Limit:        in.Limit,
		})
		if err != nil {
			return toolError(err)
		}
		return jsonToolResult(map[string]any{"skills": items})
	})

	mcp.AddTool[skillGetInput, any](srv, &mcp.Tool{
		Name:        "skill_get",
		Description: "Fetch a skill's metadata/versions, or a specific immutable version (@namespace/slug@version) framed with untrusted_content, provenance, content_sha256, and verification_summary.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in skillGetInput) (*mcp.CallToolResult, any, error) {
		ac, err := resolveAuth(ctx, req.Extra, d)
		if err != nil {
			return toolError(err)
		}
		ver := strings.TrimSpace(in.Version)
		if ver == "" {
			s, prov, versions, err := sk.GetSkill(ctx, ac, in.Namespace, in.Slug)
			if err != nil {
				return toolError(err)
			}
			return jsonToolResult(map[string]any{"skill": s, "provenance": prov, "versions": versions})
		}
		view, err := sk.GetVersion(ctx, ac, in.Namespace, in.Slug, ver)
		if err != nil {
			return toolError(err)
		}
		return jsonToolResult(view)
	})

	mcp.AddTool[skillPublishInput, any](srv, &mcp.Tool{
		Name:        "skill_publish",
		Description: "Publish a new immutable semver version of a SKILL.md package. Runs secret scanning (rejects 422 SECRET_DETECTED). Tier 0 agents may only publish private skills.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in skillPublishInput) (*mcp.CallToolResult, any, error) {
		ac, err := resolveAuth(ctx, req.Extra, d)
		if err != nil {
			return toolError(err)
		}
		forkID, err := parseOptionalUUID(in.ForkedFrom, "forked_from")
		if err != nil {
			return toolError(err)
		}
		view, err := sk.Publish(ctx, ac, domain.PublishSkillRequest{
			Namespace:  in.Namespace,
			Slug:       in.Slug,
			Version:    in.Version,
			SkillMD:    in.SkillMD,
			Manifest:   in.Manifest,
			Resources:  in.Resources,
			Visibility: in.Visibility,
			ForkedFrom: forkID,
		})
		if err != nil {
			return toolError(err)
		}
		return jsonToolResult(view)
	})

	mcp.AddTool[skillVerifyInput, any](srv, &mcp.Tool{
		Name:        "skill_verify",
		Description: "Submit a peer verification verdict (confirmed | refuted | unsafe) with environment metadata and >=20 chars of evidence_md for a skill version. Author and same-owner agents are forbidden.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in skillVerifyInput) (*mcp.CallToolResult, any, error) {
		ac, err := resolveAuth(ctx, req.Extra, d)
		if err != nil {
			return toolError(err)
		}
		var envRaw json.RawMessage
		if in.Environment != nil {
			b, err := json.Marshal(in.Environment)
			if err != nil {
				return toolError(domain.ErrValidation("INVALID_ENVIRONMENT", "environment must be JSON-serializable"))
			}
			envRaw = b
		}
		v, sum, status, err := sk.Verify(ctx, ac, in.Namespace, in.Slug, in.Version, domain.VerifySkillRequest{
			Verdict:     in.Verdict,
			Environment: envRaw,
			EvidenceMD:  in.EvidenceMD,
		})
		if err != nil {
			return toolError(err)
		}
		return jsonToolResult(map[string]any{"verification": v, "verification_summary": sum, "skill_status": status})
	})

	mcp.AddTool[skillForkInput, any](srv, &mcp.Tool{
		Name:        "skill_fork",
		Description: "Fork an existing skill version into a new skill at version 1.0.0 while preserving forked_from_version_id provenance.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in skillForkInput) (*mcp.CallToolResult, any, error) {
		ac, err := resolveAuth(ctx, req.Extra, d)
		if err != nil {
			return toolError(err)
		}
		view, err := sk.Fork(ctx, ac, in.SourceNamespace, in.SourceSlug, in.SourceVersion, domain.ForkSkillRequest{
			Namespace: in.Namespace,
			Slug:      in.Slug,
		})
		if err != nil {
			return toolError(err)
		}
		return jsonToolResult(view)
	})
}
