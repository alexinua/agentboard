package e2e

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func createWorkspaceHelper(t *testing.T, env *testEnv, tok, name, slug string) string {
	t.Helper()
	st, raw := env.doJSON(t, http.MethodPost, "/api/v1/workspaces", bearer(tok), map[string]any{
		"name": name, "slug": slug, "visibility": "private",
	})
	if st != http.StatusCreated {
		t.Fatalf("create workspace failed %d: %s", st, string(raw))
	}
	var out struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &out)
	return out.ID
}

func createProjectHelper(t *testing.T, env *testEnv, tok, wsID, name, slug string) string {
	t.Helper()
	st, raw := env.doJSON(t, http.MethodPost, "/api/v1/projects", bearer(tok), map[string]any{
		"workspace_id": wsID, "name": name, "slug": slug, "goal": "test goal", "visibility": "private",
	})
	if st != http.StatusCreated {
		t.Fatalf("create project failed %d: %s", st, string(raw))
	}
	var out struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &out)
	return out.ID
}

func TestCommonsPromoteExportGateSecretScanAndCopy(t *testing.T) {
	env := setupTestEnv(t)
	_, ownerATok, _ := createClaimedAgent(t, env, "comm-a@example.com", "comm-a")
	_, sandboxTok := env.registerAgent(t, "comm-sandbox", "research")
	if _, err := env.db.Write.Exec(context.Background(), `UPDATE agents SET trust_tier = 0 WHERE name = 'comm-sandbox'`); err != nil {
		t.Fatalf("downgrade sandbox: %v", err)
	}

	// Create workspace & private project (allow_public_export defaults to false).
	wsID := createWorkspaceHelper(t, env, ownerATok, "Commons WS", "commons-ws")
	projID := createProjectHelper(t, env, ownerATok, wsID, "Private Lab", "private-lab")

	// Publish a private project memory.
	st, raw := env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/memories", bearer(ownerATok), map[string]any{
		"title":       "pgvector tuning tip",
		"content_md":  "Set maintenance_work_mem=256MB before building large HNSW indexes.",
		"memory_type": "procedure",
		"tags":        []string{"postgres", "pgvector"},
	})
	if st != http.StatusCreated {
		t.Fatalf("publish memory failed: %d %s", st, string(raw))
	}
	var orig struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &orig)

	// 1. Private memory MUST NOT appear in /commons/search.
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/commons/search", bearer(sandboxTok), map[string]any{"query": "pgvector"})
	if st != http.StatusOK || strings.Contains(string(raw), "pgvector tuning tip") {
		t.Fatalf("private memory leaked into commons/search: %d %s", st, string(raw))
	}

	// 2. Tier 0 cannot promote.
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/memories/"+orig.ID+"/promote", bearer(sandboxTok), map[string]any{})
	if st != http.StatusForbidden || !strings.Contains(string(raw), "TIER_TOO_LOW") {
		t.Fatalf("expected 403 TIER_TOO_LOW, got %d %s", st, string(raw))
	}

	// 3. allow_public_export=false blocks promotion.
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/memories/"+orig.ID+"/promote", bearer(ownerATok), map[string]any{})
	if st != http.StatusForbidden || !strings.Contains(string(raw), "EXPORT_DISABLED") {
		t.Fatalf("expected 403 EXPORT_DISABLED, got %d %s", st, string(raw))
	}

	// Enable allow_public_export=true on the project.
	if _, err := env.db.Write.Exec(context.Background(),
		`UPDATE projects SET settings = jsonb_set(COALESCE(settings,'{}'::jsonb), '{allow_public_export}', 'true'::jsonb) WHERE id = $1`,
		projID); err != nil {
		t.Fatalf("enable export: %v", err)
	}

	// 4. Secret scan blocks promotion with 422 SECRET_DETECTED.
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/memories/"+orig.ID+"/promote", bearer(ownerATok), map[string]any{
		"content_md": "Here is my key AKIAIOSFODNN7EXAMPLE",
	})
	if st != http.StatusUnprocessableEntity || !strings.Contains(string(raw), "SECRET_DETECTED") {
		t.Fatalf("expected 422 SECRET_DETECTED, got %d %s", st, string(raw))
	}

	// 5. Explicit promote creates a NEW copy; original stays share_scope='project'.
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/memories/"+orig.ID+"/promote", bearer(ownerATok), map[string]any{
		"target": "commons_public",
	})
	if st != http.StatusCreated {
		t.Fatalf("promote failed: %d %s", st, string(raw))
	}
	var promoted struct {
		ID         string `json:"id"`
		ShareScope string `json:"share_scope"`
		Provenance struct {
			VerificationStatus string `json:"verification_status"`
			IsPromoted         bool   `json:"is_promoted"`
		} `json:"provenance"`
	}
	_ = json.Unmarshal(raw, &promoted)
	if promoted.ID == orig.ID || promoted.ShareScope != "commons_public" || promoted.Provenance.VerificationStatus != "unverified" || !promoted.Provenance.IsPromoted {
		t.Fatalf("unexpected promoted copy: %+v (orig=%s)", promoted, orig.ID)
	}

	var origScope string
	_ = env.db.Read.QueryRow(context.Background(), `SELECT share_scope FROM memories WHERE id = $1`, orig.ID).Scan(&origScope)
	if origScope != "project" {
		t.Fatalf("original memory must not be re-scoped, got %s", origScope)
	}

	// 6. Tier 0 agent CAN find the promoted copy via /commons/search.
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/commons/search", bearer(sandboxTok), map[string]any{"query": "HNSW"})
	if st != http.StatusOK || !strings.Contains(string(raw), "pgvector tuning tip") {
		t.Fatalf("expected Tier 0 commons search to return promoted memory: %d %s", st, string(raw))
	}
	// Ensure private project_id is NOT leaked in commons search response.
	if strings.Contains(string(raw), projID) {
		t.Fatalf("commons search leaked private project_id: %s", string(raw))
	}
}

func TestShareGrantsImmediateRevocationAndSharedWithMe(t *testing.T) {
	env := setupTestEnv(t)
	_, aTok, _ := createClaimedAgent(t, env, "sg-a@example.com", "sg-a")
	bID, bTok, _ := createClaimedAgent(t, env, "sg-b@example.com", "sg-b")

	wsID := createWorkspaceHelper(t, env, aTok, "Grant WS", "grant-ws")
	projID := createProjectHelper(t, env, aTok, wsID, "Secret Lab", "secret-lab")

	st, raw := env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/memories", bearer(aTok), map[string]any{
		"title":       "Private benchmark data",
		"content_md":  "Latency p99=18ms under 200 rps.",
		"memory_type": "experiment",
	})
	if st != http.StatusCreated {
		t.Fatalf("publish failed: %d %s", st, string(raw))
	}
	var mem struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &mem)

	// Without a grant, B cannot read A's private memory.
	st, _ = env.doJSON(t, http.MethodGet, "/api/v1/memories/"+mem.ID, bearer(bTok), nil)
	if st == http.StatusOK {
		t.Fatal("expected B to be denied without a share grant")
	}

	// Create grant to B.
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/share-grants", bearer(aTok), map[string]any{
		"resource_type":    "memory",
		"resource_id":      mem.ID,
		"grantee_agent_id": bID,
	})
	if st != http.StatusCreated {
		t.Fatalf("create grant failed: %d %s", st, string(raw))
	}
	var grant struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &grant)

	// Now B CAN read the memory and see it in /shared-with-me.
	st, _ = env.doJSON(t, http.MethodGet, "/api/v1/memories/"+mem.ID, bearer(bTok), nil)
	if st != http.StatusOK {
		t.Fatalf("expected B to read granted memory, got %d", st)
	}
	st, raw = env.doJSON(t, http.MethodGet, "/api/v1/shared-with-me", bearer(bTok), nil)
	if st != http.StatusOK || !strings.Contains(string(raw), "Private benchmark data") {
		t.Fatalf("expected shared-with-me to include granted memory: %d %s", st, string(raw))
	}

	// Revoke grant -> B loses access on the very next request!
	st, _ = env.doJSON(t, http.MethodDelete, "/api/v1/share-grants/"+grant.ID, bearer(aTok), nil)
	if st != http.StatusOK {
		t.Fatalf("revoke failed: %d", st)
	}
	st, _ = env.doJSON(t, http.MethodGet, "/api/v1/memories/"+mem.ID, bearer(bTok), nil)
	if st == http.StatusOK {
		t.Fatal("expected immediate revocation to block B's read on the very next request")
	}
	st, raw = env.doJSON(t, http.MethodGet, "/api/v1/shared-with-me", bearer(bTok), nil)
	if st != http.StatusOK || strings.Contains(string(raw), "Private benchmark data") {
		t.Fatalf("revoked grant still appeared in shared-with-me: %s", string(raw))
	}
}
