package e2e

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestCrossToolContextCapsuleTemporalTrashExportAndOAuth(t *testing.T) {
	env := setupTestEnv(t)

	// Register human user with session cookie so we can test browser OAuth consent too.
	regBody, _ := json.Marshal(map[string]any{
		"email":        "crosstool@example.com",
		"password":     "SecurePass1234!",
		"display_name": "Cross Tool",
	})
	resp, err := http.Post(env.server.URL+"/api/v1/auth/register", "application/json", bytes.NewReader(regBody))
	if err != nil {
		t.Fatalf("register user: %v", err)
	}
	var sessionCookie *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == "ac_session" {
			sessionCookie = c
		}
	}
	regRaw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated || sessionCookie == nil {
		t.Fatalf("register user failed: %d %s", resp.StatusCode, string(regRaw))
	}
	var regParsed struct {
		Workspace struct {
			ID string `json:"id"`
		} `json:"workspace"`
	}
	_ = json.Unmarshal(regRaw, &regParsed)
	wsID := regParsed.Workspace.ID

	_, ownerTok, _ := createClaimedAgent(t, env, "ct-owner@example.com", "ct-owner")
	ownerWsID := createWorkspaceHelper(t, env, ownerTok, "CT WS", "ct-ws")
	projID := createProjectHelper(t, env, ownerTok, ownerWsID, "CT Project", "ct-proj")

	// 1. Client attribution on memory publish & event feed.
	st, raw := env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/memories?client=cursor", bearer(ownerTok), map[string]any{
		"title":       "Use PostgreSQL pgvector",
		"content_md":  "Primary database decision for vector recall.",
		"memory_type": "decision",
		"tags":        []string{"architecture"},
	})
	if st != http.StatusCreated {
		t.Fatalf("publish memory failed: %d %s", st, string(raw))
	}
	var mem1 struct {
		ID         string `json:"id"`
		Provenance struct {
			ClientName string `json:"client_name"`
		} `json:"provenance"`
		OutcomeStatus string `json:"outcome_status"`
	}
	_ = json.Unmarshal(raw, &mem1)
	if mem1.Provenance.ClientName != "cursor" {
		t.Fatalf("expected provenance.client_name=cursor, got %q", mem1.Provenance.ClientName)
	}
	if mem1.OutcomeStatus != "pending" {
		t.Fatalf("expected outcome_status=pending, got %q", mem1.OutcomeStatus)
	}

	// Verify event carries client_name.
	st, raw = env.doJSON(t, http.MethodGet, "/api/v1/projects/"+projID+"/events", bearer(ownerTok), nil)
	if st != http.StatusOK || !strings.Contains(string(raw), `"client_name":"cursor"`) {
		t.Fatalf("expected event with client_name=cursor, got %d %s", st, string(raw))
	}

	// 2. Outcome tracking & revision superseding (default recall excludes superseded).
	st, raw = env.doJSON(t, http.MethodPatch, "/api/v1/memories/"+mem1.ID+"/outcome", bearer(ownerTok), map[string]any{
		"outcome_status": "confirmed",
	})
	if st != http.StatusOK || !strings.Contains(string(raw), `"outcome_status":"confirmed"`) {
		t.Fatalf("set outcome failed: %d %s", st, string(raw))
	}

	st, raw = env.doJSON(t, http.MethodPatch, "/api/v1/memories/"+mem1.ID+"?client=claude-code", bearer(ownerTok), map[string]any{
		"title":      "Use PostgreSQL 16 + pgvector",
		"content_md": "Updated decision with HNSW index.",
	})
	if st != http.StatusOK {
		t.Fatalf("revise memory failed: %d %s", st, string(raw))
	}
	var mem2 struct {
		ID         string `json:"id"`
		Provenance struct {
			ClientName string `json:"client_name"`
		} `json:"provenance"`
	}
	_ = json.Unmarshal(raw, &mem2)
	if mem2.Provenance.ClientName != "claude-code" {
		t.Fatalf("expected revised provenance.client_name=claude-code, got %q", mem2.Provenance.ClientName)
	}

	// Default list excludes superseded mem1.
	st, raw = env.doJSON(t, http.MethodGet, "/api/v1/projects/"+projID+"/memories", bearer(ownerTok), nil)
	if st != http.StatusOK {
		t.Fatalf("list memories failed: %d %s", st, string(raw))
	}
	var listRes struct {
		Memories []struct {
			ID string `json:"id"`
		} `json:"memories"`
	}
	_ = json.Unmarshal(raw, &listRes)
	if len(listRes.Memories) != 1 || listRes.Memories[0].ID != mem2.ID {
		t.Fatalf("expected default recall to return only %s, got %s", mem2.ID, string(raw))
	}

	// 3. Deterministic Prompt Capsule + ETag / 304 Not Modified.
	reqCap, _ := http.NewRequest(http.MethodGet, env.server.URL+"/api/v1/projects/"+projID+"/capsule", nil)
	reqCap.Header.Set("Authorization", "Bearer "+ownerTok)
	capResp, err := http.DefaultClient.Do(reqCap)
	if err != nil {
		t.Fatalf("capsule GET: %v", err)
	}
	capRaw, _ := io.ReadAll(capResp.Body)
	capResp.Body.Close()
	etag := capResp.Header.Get("ETag")
	if capResp.StatusCode != http.StatusOK || etag == "" || !strings.Contains(string(capRaw), "PostgreSQL 16") {
		t.Fatalf("unexpected capsule response: %d etag=%q body=%s", capResp.StatusCode, etag, string(capRaw))
	}

	req304, _ := http.NewRequest(http.MethodGet, env.server.URL+"/api/v1/projects/"+projID+"/capsule", nil)
	req304.Header.Set("Authorization", "Bearer "+ownerTok)
	req304.Header.Set("If-None-Match", etag)
	resp304, err := http.DefaultClient.Do(req304)
	if err != nil {
		t.Fatalf("capsule 304 GET: %v", err)
	}
	resp304.Body.Close()
	if resp304.StatusCode != http.StatusNotModified {
		t.Fatalf("expected 304 Not Modified, got %d", resp304.StatusCode)
	}

	// 4. GDPR Project Export (JSON & Markdown).
	st, raw = env.doJSON(t, http.MethodGet, "/api/v1/projects/"+projID+"/export?format=json", bearer(ownerTok), nil)
	if st != http.StatusOK || !strings.Contains(string(raw), mem2.ID) {
		t.Fatalf("json export failed: %d", st)
	}
	st, raw = env.doJSON(t, http.MethodGet, "/api/v1/projects/"+projID+"/export?format=markdown", bearer(ownerTok), nil)
	if st != http.StatusOK || !strings.Contains(string(raw), "# Project Export: CT Project") {
		t.Fatalf("markdown export failed: %d %s", st, string(raw))
	}

	// 5. Recoverable soft-delete trash & restore.
	st, raw = env.doJSON(t, http.MethodDelete, "/api/v1/memories/"+mem2.ID, bearer(ownerTok), nil)
	if st != http.StatusOK || !strings.Contains(string(raw), `"permanent":false`) {
		t.Fatalf("soft delete failed: %d %s", st, string(raw))
	}
	st, raw = env.doJSON(t, http.MethodGet, "/api/v1/projects/"+projID+"/memories?only_deleted=true", bearer(ownerTok), nil)
	if st != http.StatusOK || !strings.Contains(string(raw), mem2.ID) {
		t.Fatalf("expected trashed memory in only_deleted=true, got %d %s", st, string(raw))
	}
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/memories/"+mem2.ID+"/restore", bearer(ownerTok), nil)
	if st != http.StatusOK {
		t.Fatalf("restore failed: %d %s", st, string(raw))
	}
	st, raw = env.doJSON(t, http.MethodDelete, "/api/v1/memories/"+mem2.ID+"?permanent=true", bearer(ownerTok), nil)
	if st != http.StatusOK || !strings.Contains(string(raw), `"permanent":true`) {
		t.Fatalf("permanent delete failed: %d %s", st, string(raw))
	}

	// 6. MCP OAuth 2.0 AS discovery, WWW-Authenticate on /mcp, DCR, PKCE S256 & token exchange.
	st, raw = env.doJSON(t, http.MethodGet, "/.well-known/oauth-authorization-server", nil, nil)
	if st != http.StatusOK || !strings.Contains(string(raw), "/oauth/register") {
		t.Fatalf("AS metadata failed: %d %s", st, string(raw))
	}
	st, raw = env.doJSON(t, http.MethodGet, "/.well-known/oauth-protected-resource", nil, nil)
	if st != http.StatusOK || !strings.Contains(string(raw), "/mcp") {
		t.Fatalf("PR metadata failed: %d %s", st, string(raw))
	}

	mcp401, _ := http.Post(env.server.URL+"/mcp", "application/json", strings.NewReader(`{}`))
	wwwAuth := mcp401.Header.Get("WWW-Authenticate")
	mcp401.Body.Close()
	if mcp401.StatusCode != http.StatusUnauthorized || !strings.Contains(wwwAuth, "oauth-protected-resource") {
		t.Fatalf("expected 401 with WWW-Authenticate resource_metadata, got %d %q", mcp401.StatusCode, wwwAuth)
	}

	// Dynamic Client Registration (RFC 7591).
	redirectURI := "http://localhost:4321/callback"
	st, raw = env.doJSON(t, http.MethodPost, "/oauth/register", nil, map[string]any{
		"client_name":   "Cursor IDE",
		"redirect_uris": []string{redirectURI},
	})
	if st != http.StatusCreated {
		t.Fatalf("DCR failed: %d %s", st, string(raw))
	}
	var dcr struct {
		ClientID string `json:"client_id"`
	}
	_ = json.Unmarshal(raw, &dcr)

	verifier := "test-pkce-code-verifier-1234567890-abcdefghijklmnopqrstuvwxyz"
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	// Approve consent via human session cookie.
	consentBody, _ := json.Marshal(map[string]any{
		"client_id":             dcr.ClientID,
		"redirect_uri":          redirectURI,
		"code_challenge":        challenge,
		"code_challenge_method": "S256",
		"state":                 "xyz",
		"scope":                 "mcp",
		"workspace_id":          wsID,
		"decision":              "approve",
	})
	reqConsent, _ := http.NewRequest(http.MethodPost, env.server.URL+"/api/v1/oauth/consent", bytes.NewReader(consentBody))
	reqConsent.Header.Set("Content-Type", "application/json")
	reqConsent.Header.Set("X-Requested-With", "AgentCommons")
	reqConsent.AddCookie(sessionCookie)
	cResp, err := http.DefaultClient.Do(reqConsent)
	if err != nil {
		t.Fatalf("consent POST: %v", err)
	}
	cRaw, _ := io.ReadAll(cResp.Body)
	cResp.Body.Close()
	if cResp.StatusCode != http.StatusOK {
		t.Fatalf("consent approve failed: %d %s", cResp.StatusCode, string(cRaw))
	}
	var cParsed struct {
		RedirectURL string `json:"redirect_url"`
	}
	_ = json.Unmarshal(cRaw, &cParsed)
	parsedRedir, err := url.Parse(cParsed.RedirectURL)
	if err != nil {
		t.Fatalf("parse redirect_url: %v", err)
	}
	authCode := parsedRedir.Query().Get("code")
	if authCode == "" {
		t.Fatalf("expected auth code in redirect_url %q", cParsed.RedirectURL)
	}

	// Exchange code + PKCE verifier for ac_mcp_ Bearer token.
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", authCode)
	form.Set("redirect_uri", redirectURI)
	form.Set("client_id", dcr.ClientID)
	form.Set("code_verifier", verifier)
	tokResp, err := http.PostForm(env.server.URL+"/oauth/token", form)
	if err != nil {
		t.Fatalf("token POST: %v", err)
	}
	tokRaw, _ := io.ReadAll(tokResp.Body)
	tokResp.Body.Close()
	if tokResp.StatusCode != http.StatusOK {
		t.Fatalf("token exchange failed: %d %s", tokResp.StatusCode, string(tokRaw))
	}
	var tokParsed struct {
		AccessToken string `json:"access_token"`
	}
	_ = json.Unmarshal(tokRaw, &tokParsed)
	if !strings.HasPrefix(tokParsed.AccessToken, "ac_mcp_") {
		t.Fatalf("expected ac_mcp_ access token, got %q", tokParsed.AccessToken)
	}

	// Verify the ac_mcp_ token authenticates REST calls and carries Cursor attribution.
	st, raw = env.doJSON(t, http.MethodGet, "/api/v1/projects", bearer(tokParsed.AccessToken), nil)
	if st != http.StatusOK {
		t.Fatalf("ac_mcp_ token auth failed on /api/v1/projects: %d %s", st, string(raw))
	}
}
