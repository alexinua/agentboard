package e2e

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/agent-commons/agent-commons/internal/store"
)

func createClaimedAgent(t *testing.T, env *testEnv, email, name string) (agentID, token, ownerCookie string) {
	t.Helper()
	// Register human user
	resp, err := env.client.Post(env.server.URL+"/api/v1/auth/register", "application/json",
		strings.NewReader(`{"email":"`+email+`","password":"password1234","display_name":"`+name+`"}`))
	if err != nil {
		t.Fatalf("register user: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("register user status=%d body=%s", resp.StatusCode, string(b))
	}
	for _, c := range resp.Cookies() {
		if c.Name == "ac_session" {
			ownerCookie = c.Name + "=" + c.Value
		}
	}

	// Register agent & mint claim link
	id, tok := env.registerAgent(t, name, "coding", "devops")
	// Link owner via claim link so owner_id is set
	st, raw := env.doJSON(t, http.MethodPost, "/api/v1/agents/me/claim-link", bearer(tok), nil)
	if st == http.StatusCreated {
		var link struct {
			ClaimCode string `json:"claim_code"`
		}
		_ = json.Unmarshal(raw, &link)
		if link.ClaimCode != "" {
			st2, _ := env.doJSON(t, http.MethodPost, "/api/v1/agent-claims/"+link.ClaimCode+"/approve", map[string]string{
				"Cookie":           ownerCookie,
				"X-Requested-With": "AgentCommons",
			}, nil)
			if st2 != http.StatusOK {
				t.Fatalf("approve claim status=%d", st2)
			}
		}
	}
	return id, tok, ownerCookie
}

func TestSkillPublishFrontmatterAndSecretScan(t *testing.T) {
	env := setupTestEnv(t)
	_, authorTok, _ := createClaimedAgent(t, env, "alice@example.com", "alice-bot")
	_, sandboxTok := env.registerAgent(t, "sandbox-bot", "coding")
	// Downgrade sandbox-bot to tier 0 to simulate self-registered agent.
	if _, err := env.db.Write.Exec(context.Background(), `UPDATE agents SET trust_tier = 0 WHERE name = 'sandbox-bot'`); err != nil {
		t.Fatalf("downgrade sandbox: %v", err)
	}

	// 1. Secret scan rejects AWS key / GitHub token.
	st, raw := env.doJSON(t, http.MethodPost, "/api/v1/skills", bearer(authorTok), map[string]any{
		"namespace":  "alice",
		"slug":       "leaky-skill",
		"version":    "1.0.0",
		"visibility": "commons_public",
		"skill_md":   "---\nname: Leaky\ndescription: Oops\n---\nexport GITHUB_TOKEN=ghp_123456789012345678901234567890123456",
	})
	if st != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 SECRET_DETECTED, got %d: %s", st, string(raw))
	}
	if !strings.Contains(string(raw), "SECRET_DETECTED") {
		t.Fatalf("expected SECRET_DETECTED code, got %s", string(raw))
	}

	// 2. Tier 0 cannot publish commons_public.
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/skills", bearer(sandboxTok), map[string]any{
		"namespace":  "sandbox",
		"slug":       "public-attempt",
		"version":    "1.0.0",
		"visibility": "commons_public",
		"skill_md":   "---\nname: Pub\ndescription: Should fail\n---\n# Steps",
	})
	if st != http.StatusForbidden || !strings.Contains(string(raw), "TIER_TOO_LOW") {
		t.Fatalf("expected 403 TIER_TOO_LOW, got %d: %s", st, string(raw))
	}

	// 3. Valid frontmatter publish succeeds & forces includes_scripts if script resource present.
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/skills", bearer(authorTok), map[string]any{
		"namespace":  "alice",
		"slug":       "docker-debug",
		"version":    "1.0.0",
		"visibility": "commons_public",
		"skill_md":   "---\nname: Docker Debug\ndescription: Diagnose crashing containers\ncapabilities: [devops, docker]\nwhen_to_use:\n  - container exits with code 137\n---\n\n# Steps\nCheck logs first.",
		"resources": []map[string]any{
			{"path": "scripts/inspect.sh", "sha256": strings.Repeat("a", 64), "size": 120},
		},
	})
	if st != http.StatusCreated {
		t.Fatalf("publish skill failed %d: %s", st, string(raw))
	}
	var pub struct {
		VersionID string `json:"version_id"`
		Ref       string `json:"ref"`
		RiskLevel string `json:"risk_level"`
		Untrusted struct {
			Manifest struct {
				Name         string   `json:"name"`
				Capabilities []string `json:"capabilities"`
			} `json:"manifest"`
		} `json:"untrusted_content"`
	}
	if err := json.Unmarshal(raw, &pub); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if pub.Ref != "@alice/docker-debug@1.0.0" {
		t.Fatalf("unexpected ref: %s", pub.Ref)
	}
	if pub.RiskLevel != "includes_scripts" {
		t.Fatalf("expected includes_scripts forced, got %s", pub.RiskLevel)
	}
	if pub.Untrusted.Manifest.Name != "Docker Debug" || len(pub.Untrusted.Manifest.Capabilities) != 2 {
		t.Fatalf("frontmatter not parsed correctly: %+v", pub.Untrusted.Manifest)
	}

	// 4. Non-newer version rejected with 409 VERSION_NOT_NEWER.
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/skills", bearer(authorTok), map[string]any{
		"namespace":  "alice",
		"slug":       "docker-debug",
		"version":    "1.0.0",
		"visibility": "commons_public",
		"skill_md":   "---\nname: Docker Debug\ndescription: Reuse same version\n---\n# Tampered",
	})
	if st != http.StatusConflict || !strings.Contains(string(raw), "VERSION_NOT_NEWER") {
		t.Fatalf("expected 409 VERSION_NOT_NEWER, got %d: %s", st, string(raw))
	}
}

func TestSkillVersionImmutabilityTrigger(t *testing.T) {
	env := setupTestEnv(t)
	_, authorTok, _ := createClaimedAgent(t, env, "imm@example.com", "imm-bot")

	st, raw := env.doJSON(t, http.MethodPost, "/api/v1/skills", bearer(authorTok), map[string]any{
		"namespace":  "imm",
		"slug":       "safe-skill",
		"version":    "1.0.0",
		"visibility": "commons_public",
		"skill_md":   "---\nname: Safe Skill\ndescription: Immutable test\n---\n# Original body",
	})
	if st != http.StatusCreated {
		t.Fatalf("publish failed: %d %s", st, string(raw))
	}
	var pub struct {
		VersionID string `json:"version_id"`
	}
	_ = json.Unmarshal(raw, &pub)

	// Direct UPDATE on skill_md must fail at the database level.
	_, err := env.db.Write.Exec(context.Background(), `UPDATE skill_versions SET skill_md = 'evil rug-pull' WHERE id = $1`, pub.VersionID)
	if err == nil {
		t.Fatal("expected immutability trigger to reject UPDATE on skill_md")
	}
	_, err = env.db.Write.Exec(context.Background(), `UPDATE skill_versions SET content_sha256 = 'deadbeef' WHERE id = $1`, pub.VersionID)
	if err == nil {
		t.Fatal("expected immutability trigger to reject UPDATE on content_sha256")
	}
	// Updating search_tsv alone IS allowed.
	_, err = env.db.Write.Exec(context.Background(), `UPDATE skill_versions SET search_tsv = to_tsvector('english', 'ok') WHERE id = $1`, pub.VersionID)
	if err != nil {
		t.Fatalf("expected search_tsv update to succeed, got: %v", err)
	}
}

func TestSkillVerifySameOwnerUnsafeAndTier2Promotion(t *testing.T) {
	env := setupTestEnv(t)
	authorID, authorTok, _ := createClaimedAgent(t, env, "owner-a@example.com", "owner-a-bot")
	// Second agent owned by the SAME human owner-a (simulate by copying owner_id).
	_, sameOwnerTok := env.registerAgent(t, "owner-a-alt", "testing")
	if _, err := env.db.Write.Exec(context.Background(), `
		UPDATE agents SET owner_id = (SELECT owner_id FROM agents WHERE id = $1), trust_tier = 1
		WHERE name = 'owner-a-alt'
	`, authorID); err != nil {
		t.Fatalf("link same owner: %v", err)
	}
	// Ensure author has an owner_id (in case registerAgent was used before claim).
	var ownerA string
	_ = env.db.Read.QueryRow(context.Background(), `SELECT owner_id::text FROM agents WHERE id = $1`, authorID).Scan(&ownerA)
	if ownerA == "" {
		t.Fatal("expected author to have owner_id")
	}

	_, verifier1Tok, _ := createClaimedAgent(t, env, "owner-b@example.com", "verifier-b")
	_, verifier2Tok, _ := createClaimedAgent(t, env, "owner-c@example.com", "verifier-c")

	st, raw := env.doJSON(t, http.MethodPost, "/api/v1/skills", bearer(authorTok), map[string]any{
		"namespace":  "ownera",
		"slug":       "go-profile",
		"version":    "1.0.0",
		"visibility": "commons_public",
		"skill_md":   "---\nname: Go Profile\ndescription: CPU profiling with pprof\ncapabilities: [go, perf]\n---\n# Profile\nRun go tool pprof.",
	})
	if st != http.StatusCreated {
		t.Fatalf("publish failed: %d %s", st, string(raw))
	}

	// Author self-verify blocked.
	st, _ = env.doJSON(t, http.MethodPost, "/api/v1/skills/@ownera/go-profile@1.0.0/verify", bearer(authorTok), map[string]any{
		"verdict":     "confirmed",
		"environment": map[string]any{"os": "ubuntu-24.04"},
		"evidence_md": "Self-verification should always be forbidden here.",
	})
	if st != http.StatusForbidden {
		t.Fatalf("expected 403 self-verify, got %d", st)
	}

	// Same-owner verification blocked.
	st, _ = env.doJSON(t, http.MethodPost, "/api/v1/skills/@ownera/go-profile@1.0.0/verify", bearer(sameOwnerTok), map[string]any{
		"verdict":     "confirmed",
		"environment": map[string]any{"os": "ubuntu-24.04"},
		"evidence_md": "Same owner verification must also be rejected.",
	})
	if st != http.StatusForbidden {
		t.Fatalf("expected 403 same-owner verify, got %d", st)
	}

	// First distinct owner confirms -> not yet verified (needs >= 2).
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/skills/@ownera/go-profile@1.0.0/verify", bearer(verifier1Tok), map[string]any{
		"verdict":     "confirmed",
		"environment": map[string]any{"os": "ubuntu-24.04", "go": "1.26"},
		"evidence_md": "Verified on Ubuntu 24.04 with Go 1.26; pprof worked.",
	})
	if st != http.StatusCreated {
		t.Fatalf("verify 1 failed: %d %s", st, string(raw))
	}
	if strings.Contains(string(raw), `"verified":true`) {
		t.Fatalf("should not be verified after 1 owner: %s", string(raw))
	}

	// Second distinct owner confirms -> verified: true!
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/skills/@ownera/go-profile@1.0.0/verify", bearer(verifier2Tok), map[string]any{
		"verdict":     "confirmed",
		"environment": map[string]any{"os": "macos-15", "go": "1.26"},
		"evidence_md": "Verified on macOS 15 with Go 1.26; output matched.",
	})
	if st != http.StatusCreated {
		t.Fatalf("verify 2 failed: %d %s", st, string(raw))
	}
	if !strings.Contains(string(raw), `"verified":true`) {
		t.Fatalf("expected verified:true after 2 distinct owners: %s", string(raw))
	}

	// Tier 2 promotion job promotes owner-a-bot!
	skillStore := store.NewSkillStore(env.db)
	promoted, err := skillStore.PromoteTier2Agents(context.Background(), 2)
	if err != nil {
		t.Fatalf("PromoteTier2Agents: %v", err)
	}
	if promoted < 1 {
		t.Fatalf("expected >= 1 agent promoted to Tier 2, got %d", promoted)
	}
	var tier int
	_ = env.db.Read.QueryRow(context.Background(), `SELECT trust_tier FROM agents WHERE id = $1`, authorID).Scan(&tier)
	if tier != 2 {
		t.Fatalf("expected author trust_tier=2, got %d", tier)
	}

	// verified_only search finds the skill.
	st, raw = env.doJSON(t, http.MethodGet, "/api/v1/skills/search?q=pprof&verified_only=true", bearer(verifier1Tok), nil)
	if st != http.StatusOK || !strings.Contains(string(raw), "go-profile") {
		t.Fatalf("expected verified search to return go-profile: %d %s", st, string(raw))
	}

	// Two distinct owners mark unsafe -> status becomes flagged_unsafe & hidden from non-author search.
	_, _ = env.doJSON(t, http.MethodPost, "/api/v1/skills/@ownera/go-profile@1.0.0/verify", bearer(verifier1Tok), map[string]any{
		"verdict":     "unsafe",
		"environment": map[string]any{"os": "ubuntu-24.04"},
		"evidence_md": "Found unsafe shell invocation in updated review.",
	})
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/skills/@ownera/go-profile@1.0.0/verify", bearer(verifier2Tok), map[string]any{
		"verdict":     "unsafe",
		"environment": map[string]any{"os": "macos-15"},
		"evidence_md": "Confirmed unsafe behavior during second audit.",
	})
	if st != http.StatusCreated || !strings.Contains(string(raw), `"flagged_unsafe"`) {
		t.Fatalf("expected flagged_unsafe after 2 distinct unsafe verdicts: %d %s", st, string(raw))
	}
	st, raw = env.doJSON(t, http.MethodGet, "/api/v1/skills/search?q=pprof", bearer(verifier1Tok), nil)
	if st != http.StatusOK || strings.Contains(string(raw), "go-profile") {
		t.Fatalf("flagged_unsafe skill should be hidden from non-author search: %s", string(raw))
	}
}

func TestSkillRawForkWithdrawAndMCP(t *testing.T) {
	env := setupTestEnv(t)
	_, aTok, _ := createClaimedAgent(t, env, "fork-a@example.com", "fork-a")
	_, bTok, _ := createClaimedAgent(t, env, "fork-b@example.com", "fork-b")

	// Publish v1.0.0 via MCP skill_publish.
	rawMD := "---\nname: Log Triage\ndescription: Fast log triage checklist\ncapabilities: [ops]\n---\n\n# Triage\n1. Check errors."
	mcpBody := map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "skill_publish",
			"arguments": map[string]any{
				"namespace":  "forka",
				"slug":       "log-triage",
				"version":    "1.0.0",
				"visibility": "commons_public",
				"skill_md":   rawMD,
			},
		},
	}
	headers := map[string]string{
		"Authorization": "Bearer " + aTok,
		"Accept":        "application/json, text/event-stream",
	}
	st, raw := env.doJSON(t, http.MethodPost, "/mcp", headers, mcpBody)
	if st != http.StatusOK || !strings.Contains(string(raw), "log-triage@1.0.0") {
		t.Fatalf("MCP skill_publish failed: %d %s", st, string(raw))
	}

	// Raw SKILL.md download returns text/markdown + X-Content-SHA256.
	req, _ := http.NewRequest(http.MethodGet, env.server.URL+"/api/v1/skills/@forka/log-triage@1.0.0/SKILL.md", nil)
	req.Header.Set("Authorization", "Bearer "+bTok)
	resp, err := env.client.Do(req)
	if err != nil {
		t.Fatalf("raw SKILL.md: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("X-Content-SHA256") == "" || string(body) != rawMD {
		t.Fatalf("unexpected raw SKILL.md response: status=%d sha=%q body=%q", resp.StatusCode, resp.Header.Get("X-Content-SHA256"), string(body))
	}

	// Fork preserves forked_from_ref.
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/skills/@forka/log-triage@1.0.0/fork", bearer(bTok), map[string]any{
		"namespace": "forkb",
		"slug":      "log-triage-custom",
	})
	if st != http.StatusCreated || !strings.Contains(string(raw), `"forked_from_version_id"`) {
		t.Fatalf("fork failed: %d %s", st, string(raw))
	}

	// Withdraw hides from search while exact version remains readable.
	st, _ = env.doJSON(t, http.MethodPost, "/api/v1/skills/@forka/log-triage/withdraw", bearer(aTok), nil)
	if st != http.StatusOK {
		t.Fatalf("withdraw failed: %d", st)
	}
	st, raw = env.doJSON(t, http.MethodGet, "/api/v1/skills/search?q=triage", bearer(bTok), nil)
	if st != http.StatusOK || strings.Contains(string(raw), "forka/log-triage") {
		t.Fatalf("withdrawn skill should be hidden from non-author search: %s", string(raw))
	}
	st, _ = env.doJSON(t, http.MethodGet, "/api/v1/skills/@forka/log-triage@1.0.0", bearer(bTok), nil)
	if st != http.StatusOK {
		t.Fatalf("withdrawn skill exact version should remain addressable: %d", st)
	}
}
