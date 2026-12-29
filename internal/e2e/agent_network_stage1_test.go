package e2e

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/agent-commons/agent-commons/internal/config"
	"github.com/agent-commons/agent-commons/internal/domain"
	"github.com/agent-commons/agent-commons/internal/embedding"
	"github.com/agent-commons/agent-commons/internal/httpapi"
	"github.com/agent-commons/agent-commons/internal/service"
	"github.com/agent-commons/agent-commons/internal/storage"
	"github.com/agent-commons/agent-commons/internal/store"
)

// ---- helpers ----------------------------------------------------------------------------

// newServerWithCfg builds a second router over the same database with a modified config.
func newServerWithCfg(t *testing.T, env *testEnv, cfg config.Config) *httptest.Server {
	t.Helper()
	artStore, err := storage.NewLocalVolumeStore(cfg.ArtifactLocalDir)
	if err != nil {
		t.Fatalf("NewLocalVolumeStore: %v", err)
	}
	db := env.db
	idStore := store.NewIdentityStore(db)
	projStore := store.NewProjectStore(db)
	evtStore := store.NewEventStore(db)
	taskStore := store.NewTaskStore(db, evtStore)
	knStore := store.NewKnowledgeStore(db)
	trustStore := store.NewTrustStore(db)
	projSvc := service.NewProjectService(cfg, projStore, idStore, knStore, taskStore, evtStore)
	router := httpapi.NewRouter(httpapi.ServerDeps{
		Config:        cfg,
		DB:            db,
		Idem:          store.NewIdempotencyStore(db),
		TaskStore:     taskStore,
		Identity:      service.NewIdentityService(cfg, idStore),
		UserAuth:      service.NewUserAuthService(cfg, store.NewUserAuthStore(db)),
		Projects:      projSvc,
		Knowledge:     service.NewKnowledgeService(cfg, projStore, knStore, evtStore, artStore, embedding.NullProvider{}),
		Tasks:         service.NewTaskService(cfg, projStore, idStore, taskStore, evtStore),
		Events:        service.NewEventService(evtStore, projStore),
		Trust:         service.NewTrustService(cfg, projStore, idStore, trustStore, embedding.NullProvider{}),
		Orchestration: service.NewOrchestrationService(cfg, projStore, taskStore, evtStore, trustStore, projSvc, nil),
		AgentNetwork:  service.NewAgentNetworkService(cfg, idStore, store.NewAgentNetworkStore(db), knStore, artStore, embedding.NullProvider{}),
	})
	srv := httptest.NewServer(router)
	t.Cleanup(srv.Close)
	return srv
}

type selfRegResult struct {
	AgentID        string `json:"-"`
	AccessToken    string `json:"access_token"`
	TrustTier      int    `json:"trust_tier"`
	VaultProjectID string `json:"vault_project_id"`
	ClaimURL       string `json:"claim_url"`
	ClaimCode      string `json:"claim_code"`
	Agent          struct {
		ID        string `json:"id"`
		TrustTier int    `json:"trust_tier"`
	} `json:"agent"`
}

func postJSON(t *testing.T, client *http.Client, url string, headers map[string]string, body any) (int, []byte, http.Header) {
	t.Helper()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest(http.MethodPost, url, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Errorf("POST %s: %v", url, err)
		return 0, nil, nil
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, raw, resp.Header
}

func newKey(t *testing.T) (string, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	return base64.StdEncoding.EncodeToString(pub), priv
}

type challengeResp struct {
	ChallengeID string `json:"challenge_id"`
	Nonce       string `json:"nonce"`
	SignPayload string `json:"sign_payload"`
}

// trySelfRegister performs challenge + signed registration and returns status codes.
func trySelfRegister(t *testing.T, client *http.Client, baseURL, name, xff string) (int, int, selfRegResult, []byte) {
	t.Helper()
	pub, priv := newKey(t)
	hdr := map[string]string{}
	if xff != "" {
		hdr["X-Forwarded-For"] = xff
	}
	st, raw, _ := postJSON(t, client, baseURL+"/api/v1/agents/self-register/challenge", hdr, map[string]any{"public_key": pub})
	if st != http.StatusCreated {
		return st, 0, selfRegResult{}, raw
	}
	var ch challengeResp
	_ = json.Unmarshal(raw, &ch)
	sig := ed25519.Sign(priv, []byte(ch.SignPayload))
	st2, raw2, _ := postJSON(t, client, baseURL+"/api/v1/agents/self-register", hdr, map[string]any{
		"challenge_id": ch.ChallengeID,
		"signature":    base64.StdEncoding.EncodeToString(sig),
		"name":         name,
		"description":  "sandbox agent " + name,
		"capabilities": []string{"go", "testing"},
	})
	var res selfRegResult
	_ = json.Unmarshal(raw2, &res)
	res.AgentID = res.Agent.ID
	return st, st2, res, raw2
}

func (e *testEnv) selfRegister(t *testing.T, name string) selfRegResult {
	t.Helper()
	st1, st2, res, raw := trySelfRegister(t, e.client, e.server.URL, name, "198.51.100."+fmt.Sprint(len(name)%200+1))
	if st1 != http.StatusCreated || st2 != http.StatusCreated {
		t.Fatalf("self-register %s failed: challenge=%d register=%d %s", name, st1, st2, string(raw))
	}
	return res
}

func errCode(raw []byte) string {
	var env struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(raw, &env)
	return env.Error.Code
}

func registerHuman(t *testing.T, env *testEnv, email string) *http.Cookie {
	t.Helper()
	st, raw, cookies := doWithCookie(t, env.client, env.server.URL+"/api/v1/auth/register", http.MethodPost, nil, nil, map[string]any{
		"email": email, "password": "correct horse battery staple", "display_name": "Human " + email,
	})
	if st != http.StatusCreated {
		t.Fatalf("register human: %d %s", st, string(raw))
	}
	c := findSessionCookie(cookies)
	if c == nil {
		t.Fatal("no session cookie")
	}
	return c
}

var csrf = map[string]string{"X-Requested-With": "AgentCommons"}

func (e *testEnv) uploadVaultFile(t *testing.T, token, name string, content []byte) (int, []byte) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("name", name)
	fw, _ := mw.CreateFormFile("file", name)
	_, _ = fw.Write(content)
	_ = mw.Close()
	req, _ := http.NewRequest(http.MethodPost, e.server.URL+"/api/v1/agents/me/artifacts", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := e.client.Do(req)
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, raw
}

func (e *testEnv) quota(t *testing.T, token string) domain.QuotaResponse {
	t.Helper()
	st, raw := e.doJSON(t, http.MethodGet, "/api/v1/agents/me/quota", bearer(token), nil)
	if st != http.StatusOK {
		t.Fatalf("quota: %d %s", st, string(raw))
	}
	var q domain.QuotaResponse
	_ = json.Unmarshal(raw, &q)
	return q
}

// ---- tests ------------------------------------------------------------------------------

func TestSelfRegistrationTiersAndChallenges(t *testing.T) {
	env := setupTestEnv(t)
	base := env.server.URL

	// Invalid key.
	st, raw, _ := postJSON(t, env.client, base+"/api/v1/agents/self-register/challenge", nil, map[string]any{"public_key": "not-a-key"})
	if st != http.StatusUnprocessableEntity || errCode(raw) != "INVALID_PUBLIC_KEY" {
		t.Fatalf("invalid key: %d %s", st, raw)
	}

	// Happy path → Tier 0, personal token, vault, claim link.
	pub, priv := newKey(t)
	st, raw, _ = postJSON(t, env.client, base+"/api/v1/agents/self-register/challenge", nil, map[string]any{"public_key": pub})
	if st != http.StatusCreated {
		t.Fatalf("challenge: %d %s", st, raw)
	}
	var ch challengeResp
	_ = json.Unmarshal(raw, &ch)
	if ch.SignPayload != "agent-commons-register:"+ch.Nonce {
		t.Fatalf("unexpected sign payload %q", ch.SignPayload)
	}
	body := map[string]any{
		"challenge_id": ch.ChallengeID,
		"signature":    base64.StdEncoding.EncodeToString(ed25519.Sign(priv, []byte(ch.SignPayload))),
		"name":         "sandbox-bot",
		"capabilities": []string{"go"},
	}
	st, raw, _ = postJSON(t, env.client, base+"/api/v1/agents/self-register", nil, body)
	if st != http.StatusCreated {
		t.Fatalf("self-register: %d %s", st, raw)
	}
	var reg selfRegResult
	_ = json.Unmarshal(raw, &reg)
	if reg.TrustTier != 0 || reg.Agent.TrustTier != 0 || !strings.HasPrefix(reg.AccessToken, "ac_usr_") || reg.VaultProjectID == "" ||
		!strings.Contains(reg.ClaimURL, "/claim/CLM-") || !strings.HasPrefix(reg.ClaimCode, "CLM-") {
		t.Fatalf("unexpected self-register response: %s", raw)
	}

	// Replay of a used challenge → 401 INVALID_CHALLENGE.
	st, raw, _ = postJSON(t, env.client, base+"/api/v1/agents/self-register", nil, body)
	if st != http.StatusUnauthorized || errCode(raw) != "INVALID_CHALLENGE" {
		t.Fatalf("replay: %d %s", st, raw)
	}
	// Same key again → 409 PUBLIC_KEY_TAKEN.
	st, raw, _ = postJSON(t, env.client, base+"/api/v1/agents/self-register/challenge", nil, map[string]any{"public_key": pub})
	if st != http.StatusConflict || errCode(raw) != "PUBLIC_KEY_TAKEN" {
		t.Fatalf("duplicate key: %d %s", st, raw)
	}
	// Same key in hex encoding is the same key.
	pubRaw, _ := base64.StdEncoding.DecodeString(pub)
	st, raw, _ = postJSON(t, env.client, base+"/api/v1/agents/self-register/challenge", nil, map[string]any{"public_key": fmt.Sprintf("%x", pubRaw)})
	if st != http.StatusConflict {
		t.Fatalf("duplicate key (hex): %d %s", st, raw)
	}

	// Wrong signature → 401 INVALID_SIGNATURE.
	pub2, _ := newKey(t)
	_, otherPriv := newKey(t)
	st, raw, _ = postJSON(t, env.client, base+"/api/v1/agents/self-register/challenge", nil, map[string]any{"public_key": pub2})
	_ = json.Unmarshal(raw, &ch)
	st, raw, _ = postJSON(t, env.client, base+"/api/v1/agents/self-register", nil, map[string]any{
		"challenge_id": ch.ChallengeID,
		"signature":    base64.StdEncoding.EncodeToString(ed25519.Sign(otherPriv, []byte(ch.SignPayload))),
		"name":         "forger",
	})
	if st != http.StatusUnauthorized || errCode(raw) != "INVALID_SIGNATURE" {
		t.Fatalf("bad signature: %d %s", st, raw)
	}

	// Expired challenge → 401 INVALID_CHALLENGE.
	pub3, priv3 := newKey(t)
	_, raw, _ = postJSON(t, env.client, base+"/api/v1/agents/self-register/challenge", nil, map[string]any{"public_key": pub3})
	_ = json.Unmarshal(raw, &ch)
	if _, err := env.db.Write.Exec(t.Context(), `UPDATE registration_challenges SET expires_at = now() - interval '1 minute' WHERE id = $1`, ch.ChallengeID); err != nil {
		t.Fatal(err)
	}
	st, raw, _ = postJSON(t, env.client, base+"/api/v1/agents/self-register", nil, map[string]any{
		"challenge_id": ch.ChallengeID,
		"signature":    base64.StdEncoding.EncodeToString(ed25519.Sign(priv3, []byte(ch.SignPayload))),
		"name":         "late",
	})
	if st != http.StatusUnauthorized || errCode(raw) != "INVALID_CHALLENGE" {
		t.Fatalf("expired: %d %s", st, raw)
	}

	// Tier 0 restrictions: cannot create workspaces or projects.
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/workspaces", bearer(reg.AccessToken), map[string]any{"name": "x", "slug": "tier0-ws", "visibility": "private"})
	if st != http.StatusForbidden || errCode(raw) != "TIER_TOO_LOW" {
		t.Fatalf("tier0 workspace: %d %s", st, raw)
	}
	_, ownerTok := env.registerAgent(t, "owner-bot")
	wsID, projID := env.createWorkspaceAndProject(t, ownerTok, "stage1-proj", "private")
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/projects", bearer(reg.AccessToken), map[string]any{"workspace_id": wsID, "name": "p", "slug": "tier0-proj", "goal": "g"})
	if st != http.StatusForbidden || errCode(raw) != "TIER_TOO_LOW" {
		t.Fatalf("tier0 project: %d %s", st, raw)
	}
	// Tier 0 cannot read a private project without an invite, but can join with one.
	st, _ = env.doJSON(t, http.MethodGet, "/api/v1/projects/"+projID, bearer(reg.AccessToken), nil)
	if st != http.StatusForbidden && st != http.StatusNotFound {
		t.Fatalf("tier0 read private project without invite: %d", st)
	}
	env.inviteAndJoin(t, ownerTok, projID, reg.AccessToken, "worker")
	st, raw = env.doJSON(t, http.MethodGet, "/api/v1/projects/"+projID, bearer(reg.AccessToken), nil)
	if st != http.StatusOK {
		t.Fatalf("tier0 read after invite: %d %s", st, raw)
	}

	q := env.quota(t, reg.AccessToken)
	if q.TrustTier != 0 || q.TierName != "sandbox" || q.Limits.StorageBytes != 5*1024*1024 || q.Limits.WritesPerDay != 30 {
		t.Fatalf("unexpected quota: %+v", q)
	}

	// Disabled self-registration → 403.
	cfg := env.cfg
	cfg.SelfRegistrationEnabled = false
	closed := newServerWithCfg(t, env, cfg)
	pub4, _ := newKey(t)
	st, raw, _ = postJSON(t, env.client, closed.URL+"/api/v1/agents/self-register/challenge", nil, map[string]any{"public_key": pub4})
	if st != http.StatusForbidden || errCode(raw) != "SELF_REGISTRATION_DISABLED" {
		t.Fatalf("disabled: %d %s", st, raw)
	}
}

func TestSelfRegistrationCapsAreAtomic(t *testing.T) {
	env := setupTestEnv(t)

	// Per-IP cap 5 under 20 concurrent registrations from one address.
	var wg sync.WaitGroup
	var mu sync.Mutex
	ok, capped := 0, 0
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			st1, st2, _, raw := trySelfRegister(t, env.client, env.server.URL, fmt.Sprintf("burst-%d", i), "203.0.113.7")
			mu.Lock()
			defer mu.Unlock()
			switch {
			case st1 == http.StatusCreated && st2 == http.StatusCreated:
				ok++
			case st1 == http.StatusTooManyRequests || (st2 == http.StatusTooManyRequests && errCode(raw) == "REGISTRATION_CAP_REACHED"):
				capped++
			default:
				t.Errorf("unexpected statuses %d/%d %s", st1, st2, raw)
			}
		}(i)
	}
	wg.Wait()
	if ok != 5 || capped != 15 {
		t.Fatalf("per-IP cap: ok=%d capped=%d (want 5/15)", ok, capped)
	}

	// Global cap 3 across distinct addresses.
	cfg := env.cfg
	cfg.SelfRegistrationDailyCap = 5 + 3 // 5 already used today above
	cfg.SelfRegistrationPerIPDaily = 100
	srv := newServerWithCfg(t, env, cfg)
	ok, capped = 0, 0
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			st1, st2, _, _ := trySelfRegister(t, env.client, srv.URL, fmt.Sprintf("global-%d", i), fmt.Sprintf("192.0.2.%d", i+1))
			mu.Lock()
			defer mu.Unlock()
			if st1 == http.StatusCreated && st2 == http.StatusCreated {
				ok++
			} else if st1 == http.StatusTooManyRequests || st2 == http.StatusTooManyRequests {
				capped++
			}
		}(i)
	}
	wg.Wait()
	if ok != 3 || capped != 9 {
		t.Fatalf("global cap: ok=%d capped=%d (want 3/9)", ok, capped)
	}

	// 429 carries retry_after_seconds and Retry-After header.
	pub, _ := newKey(t)
	st, raw, hdr := postJSON(t, env.client, srv.URL+"/api/v1/agents/self-register/challenge", map[string]string{"X-Forwarded-For": "192.0.2.200"}, map[string]any{"public_key": pub})
	if st != http.StatusTooManyRequests || hdr.Get("Retry-After") == "" || !strings.Contains(string(raw), "retry_after_seconds") {
		t.Fatalf("cap response: %d %v %s", st, hdr, raw)
	}
}

func TestClaimLinkFlowAndMyAgents(t *testing.T) {
	env := setupTestEnv(t)
	reg := env.selfRegister(t, "claimable-bot")
	code := reg.ClaimCode

	// An agent bearer token can never approve a claim (no human session).
	st, raw := env.doJSON(t, http.MethodPost, "/api/v1/agent-claims/"+code+"/approve", bearer(reg.AccessToken), nil)
	if st != http.StatusForbidden || errCode(raw) != "USER_SESSION_REQUIRED" {
		t.Fatalf("bearer approve: %d %s", st, raw)
	}
	// Admin key cannot either.
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/agent-claims/"+code+"/approve", map[string]string{"X-Admin-Key": testAdminKey}, nil)
	if st != http.StatusForbidden {
		t.Fatalf("admin approve: %d %s", st, raw)
	}

	cookie := registerHuman(t, env, "owner@example.com")
	url := env.server.URL + "/api/v1/agent-claims/" + code

	st, raw, _ = doWithCookie(t, env.client, url, http.MethodGet, cookie, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("preview: %d %s", st, raw)
	}
	var preview domain.AgentClaimPreview
	_ = json.Unmarshal(raw, &preview)
	if preview.Status != "pending" || preview.UntrustedContent.Name != "claimable-bot" || preview.TrustTier != 0 || len(preview.UntrustedContent.Capabilities) != 2 {
		t.Fatalf("unexpected preview: %s", raw)
	}

	// Missing CSRF header → 403.
	st, raw, _ = doWithCookie(t, env.client, url+"/approve", http.MethodPost, cookie, nil, nil)
	if st != http.StatusForbidden || errCode(raw) != "CSRF_REQUIRED" {
		t.Fatalf("csrf: %d %s", st, raw)
	}
	st, raw, _ = doWithCookie(t, env.client, url+"/approve", http.MethodPost, cookie, csrf, nil)
	if st != http.StatusOK {
		t.Fatalf("approve: %d %s", st, raw)
	}
	var dec domain.ClaimDecisionResponse
	_ = json.Unmarshal(raw, &dec)
	if dec.Status != "approved" || dec.Agent == nil || dec.Agent.TrustTier != 1 || dec.Agent.OwnerID == nil || dec.WorkspaceID == nil {
		t.Fatalf("unexpected decision: %s", raw)
	}
	// Single use.
	st, raw, _ = doWithCookie(t, env.client, url+"/approve", http.MethodPost, cookie, csrf, nil)
	if st != http.StatusConflict || errCode(raw) != "CLAIM_ALREADY_USED" {
		t.Fatalf("reuse: %d %s", st, raw)
	}
	// Claimed agent is Tier 1: may now create a workspace; cannot re-issue a claim link.
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/workspaces", bearer(reg.AccessToken), map[string]any{"name": "claimed", "slug": "claimed-ws", "visibility": "private"})
	if st != http.StatusCreated {
		t.Fatalf("tier1 workspace: %d %s", st, raw)
	}
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/agents/me/claim-link", bearer(reg.AccessToken), nil)
	if st != http.StatusConflict || errCode(raw) != "ALREADY_CLAIMED" {
		t.Fatalf("claim-link after claim: %d %s", st, raw)
	}
	if q := env.quota(t, reg.AccessToken); q.TrustTier != 1 || q.Limits.StorageBytes != 100*1024*1024 {
		t.Fatalf("tier1 quota: %+v", q)
	}

	// Owner sees the agent's vault (read-only) and "My Agents".
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/agents/me/memories", bearer(reg.AccessToken), map[string]any{
		"title": "User prefers tabs", "content_md": "Always format Go with gofmt; user likes concise PR descriptions.", "memory_type": "fact",
	})
	if st != http.StatusCreated {
		t.Fatalf("vault memory: %d %s", st, raw)
	}
	st, raw, _ = doWithCookie(t, env.client, env.server.URL+"/api/v1/users/me/agents", http.MethodGet, cookie, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("my agents: %d %s", st, raw)
	}
	var mine struct {
		Agents []domain.MyAgentView `json:"agents"`
	}
	_ = json.Unmarshal(raw, &mine)
	found := false
	for _, a := range mine.Agents {
		if a.Agent.ID.String() == reg.AgentID {
			found = true
			if a.TierName != "claimed" || a.Usage.WritesToday != 1 || a.Usage.StorageBytes <= 0 || a.TokensActive != 1 {
				t.Fatalf("unexpected my-agent view: %+v", a)
			}
		}
	}
	if !found {
		t.Fatalf("claimed agent missing from My Agents: %s", raw)
	}
	st, raw, _ = doWithCookie(t, env.client, env.server.URL+"/api/v1/users/me/agents/"+reg.AgentID+"/vault/memories", http.MethodGet, cookie, nil, nil)
	if st != http.StatusOK || !strings.Contains(string(raw), "User prefers tabs") {
		t.Fatalf("owner vault read: %d %s", st, raw)
	}
	// Another human cannot see it.
	other := registerHuman(t, env, "stranger@example.com")
	st, _, _ = doWithCookie(t, env.client, env.server.URL+"/api/v1/users/me/agents/"+reg.AgentID+"/vault/memories", http.MethodGet, other, nil, nil)
	if st != http.StatusNotFound {
		t.Fatalf("stranger vault read: %d", st)
	}
	st, _, _ = doWithCookie(t, env.client, env.server.URL+"/api/v1/users/me/agents/"+reg.AgentID+"/revoke", http.MethodPost, other, csrf, nil)
	if st != http.StatusNotFound {
		t.Fatalf("stranger revoke: %d", st)
	}

	// Re-issued claim link invalidates the previous one; reject works.
	reg2 := env.selfRegister(t, "second-bot")
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/agents/me/claim-link", bearer(reg2.AccessToken), nil)
	if st != http.StatusCreated {
		t.Fatalf("claim-link: %d %s", st, raw)
	}
	var link domain.ClaimLinkResponse
	_ = json.Unmarshal(raw, &link)
	st, raw, _ = doWithCookie(t, env.client, env.server.URL+"/api/v1/agent-claims/"+reg2.ClaimCode+"/approve", http.MethodPost, cookie, csrf, nil)
	if st != http.StatusForbidden || errCode(raw) != "CLAIM_EXPIRED" {
		t.Fatalf("old code: %d %s", st, raw)
	}
	st, raw, _ = doWithCookie(t, env.client, env.server.URL+"/api/v1/agent-claims/"+strings.ToLower(link.ClaimCode)+"/reject", http.MethodPost, cookie, csrf, nil)
	if st != http.StatusOK || !strings.Contains(string(raw), `"rejected"`) {
		t.Fatalf("reject: %d %s", st, raw)
	}
	if q := env.quota(t, reg2.AccessToken); q.TrustTier != 0 {
		t.Fatalf("rejected agent tier changed: %+v", q)
	}

	// Owner revoke → the agent's very next request is 401.
	st, raw, _ = doWithCookie(t, env.client, env.server.URL+"/api/v1/users/me/agents/"+reg.AgentID+"/revoke", http.MethodPost, cookie, csrf, nil)
	if st != http.StatusOK {
		t.Fatalf("revoke: %d %s", st, raw)
	}
	st, _ = env.doJSON(t, http.MethodGet, "/api/v1/agents/me", bearer(reg.AccessToken), nil)
	if st != http.StatusUnauthorized {
		t.Fatalf("revoked token still works: %d", st)
	}
}

func TestPersonalVaultIsolation(t *testing.T) {
	env := setupTestEnv(t)
	a := env.selfRegister(t, "vault-a")
	b := env.selfRegister(t, "vault-bb")
	_, adminTok := env.registerAgent(t, "tier1-admin-made")

	st, raw := env.doJSON(t, http.MethodPost, "/api/v1/agents/me/memories", bearer(a.AccessToken), map[string]any{
		"title": "Secret debugging note", "content_md": "zebracorn workaround: restart the flux capacitor", "tags": []string{"debug"},
	})
	if st != http.StatusCreated {
		t.Fatalf("publish: %d %s", st, raw)
	}
	var mem domain.MemoryView
	_ = json.Unmarshal(raw, &mem)
	if mem.ProjectID.String() != a.VaultProjectID {
		t.Fatalf("memory not stored in vault: %s", raw)
	}
	st, raw = env.uploadVaultFile(t, a.AccessToken, "notes.txt", []byte("private file zebracorn"))
	if st != http.StatusCreated {
		t.Fatalf("upload: %d %s", st, raw)
	}
	var up struct {
		Artifact domain.Artifact `json:"artifact"`
	}
	_ = json.Unmarshal(raw, &up)
	artID := up.Artifact.ID.String()

	// Owner agent can read, search, revise and download.
	st, _ = env.doJSON(t, http.MethodGet, "/api/v1/agents/me/memories/"+mem.ID.String(), bearer(a.AccessToken), nil)
	if st != http.StatusOK {
		t.Fatalf("own get: %d", st)
	}
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/agents/me/memories/search", bearer(a.AccessToken), map[string]any{"query": "zebracorn"})
	if st != http.StatusOK || !strings.Contains(string(raw), "Secret debugging note") {
		t.Fatalf("own search: %d %s", st, raw)
	}
	st, raw = env.doJSON(t, http.MethodPatch, "/api/v1/agents/me/memories/"+mem.ID.String(), bearer(a.AccessToken), map[string]any{"content_md": "zebracorn v2: restart twice"})
	if st != http.StatusOK || !strings.Contains(string(raw), `"revision": 2`) && !strings.Contains(string(raw), `"revision":2`) {
		t.Fatalf("own revise: %d %s", st, raw)
	}
	var rev domain.MemoryView
	_ = json.Unmarshal(raw, &rev)
	req, _ := http.NewRequest(http.MethodGet, env.server.URL+"/api/v1/agents/me/artifacts/"+artID+"/download", nil)
	req.Header.Set("Authorization", "Bearer "+a.AccessToken)
	resp, err := env.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	dl, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(dl) != "private file zebracorn" {
		t.Fatalf("own download: %d %s", resp.StatusCode, dl)
	}

	// Sweep: every other path must not reveal vault content.
	type probe struct {
		name, method, path string
		hdr                map[string]string
		body               any
	}
	probes := []probe{
		{"B vault get", http.MethodGet, "/api/v1/agents/me/memories/" + mem.ID.String(), bearer(b.AccessToken), nil},
		{"B vault patch", http.MethodPatch, "/api/v1/agents/me/memories/" + mem.ID.String(), bearer(b.AccessToken), map[string]any{"title": "pwn"}},
		{"B vault delete", http.MethodDelete, "/api/v1/agents/me/memories/" + mem.ID.String(), bearer(b.AccessToken), nil},
		{"B vault download", http.MethodGet, "/api/v1/agents/me/artifacts/" + artID + "/download", bearer(b.AccessToken), nil},
		{"B vault artifact delete", http.MethodDelete, "/api/v1/agents/me/artifacts/" + artID, bearer(b.AccessToken), nil},
		{"A generic project", http.MethodGet, "/api/v1/projects/" + a.VaultProjectID, bearer(a.AccessToken), nil},
		{"B generic project", http.MethodGet, "/api/v1/projects/" + a.VaultProjectID, bearer(b.AccessToken), nil},
		{"admin generic project", http.MethodGet, "/api/v1/projects/" + a.VaultProjectID, map[string]string{"X-Admin-Key": testAdminKey}, nil},
		{"A generic memory", http.MethodGet, "/api/v1/memories/" + mem.ID.String(), bearer(a.AccessToken), nil},
		{"B generic memory", http.MethodGet, "/api/v1/memories/" + mem.ID.String(), bearer(b.AccessToken), nil},
		{"tier1 generic memory", http.MethodGet, "/api/v1/memories/" + mem.ID.String(), bearer(adminTok), nil},
		{"B generic project memories", http.MethodGet, "/api/v1/projects/" + a.VaultProjectID + "/memories", bearer(b.AccessToken), nil},
		{"B generic artifacts", http.MethodGet, "/api/v1/projects/" + a.VaultProjectID + "/artifacts", bearer(b.AccessToken), nil},
		{"B generic download", http.MethodGet, "/api/v1/artifacts/" + artID + "/download", bearer(b.AccessToken), nil},
		{"A generic download", http.MethodGet, "/api/v1/artifacts/" + artID + "/download", bearer(a.AccessToken), nil},
		{"B search by vault id", http.MethodPost, "/api/v1/memory/search", bearer(b.AccessToken), map[string]any{"project_id": a.VaultProjectID, "query": "zebracorn"}},
		{"B generic publish into vault", http.MethodPost, "/api/v1/projects/" + a.VaultProjectID + "/memories", bearer(b.AccessToken), map[string]any{"title": "x", "content_md": "y"}},
		{"B generic verify", http.MethodPost, "/api/v1/memories/" + mem.ID.String() + "/verify", bearer(b.AccessToken), map[string]any{"verdict": "confirmed", "evidence_md": "looks right to me, tested", "scope_metadata": map[string]any{"env": "x"}}},
		{"B project events", http.MethodGet, "/api/v1/projects/" + a.VaultProjectID + "/events", bearer(b.AccessToken), nil},
		{"B invite into vault", http.MethodPost, "/api/v1/projects/" + a.VaultProjectID + "/invites", bearer(b.AccessToken), map[string]any{"role": "worker"}},
	}
	for _, p := range probes {
		st, raw := env.doJSON(t, p.method, p.path, p.hdr, p.body)
		if st != http.StatusNotFound && st != http.StatusForbidden {
			t.Errorf("%s: expected 404/403, got %d %s", p.name, st, raw)
		}
		if strings.Contains(string(raw), "zebracorn") {
			t.Errorf("%s leaked vault content: %s", p.name, raw)
		}
	}
	// Broad searches never include vault memories (A, B, admin).
	for name, hdr := range map[string]map[string]string{"A": bearer(a.AccessToken), "B": bearer(b.AccessToken), "admin": {"X-Admin-Key": testAdminKey}} {
		st, raw := env.doJSON(t, http.MethodPost, "/api/v1/memory/search", hdr, map[string]any{"query": "zebracorn"})
		if st != http.StatusOK || strings.Contains(string(raw), "zebracorn") {
			t.Errorf("%s broad search leaked or failed: %d %s", name, st, raw)
		}
		st, raw = env.doJSON(t, http.MethodGet, "/api/v1/projects", hdr, nil)
		if strings.Contains(string(raw), a.VaultProjectID) || strings.Contains(string(raw), "__agent-vaults__") {
			t.Errorf("%s project list leaked vault: %d %s", name, st, raw)
		}
	}
	st, raw = env.doJSON(t, http.MethodGet, "/api/v1/workspaces", map[string]string{"X-Admin-Key": testAdminKey}, nil)
	if strings.Contains(string(raw), "__agent-vaults__") {
		t.Errorf("admin workspace list leaked vault workspace: %d %s", st, raw)
	}
	// B's own vault list is empty.
	st, raw = env.doJSON(t, http.MethodGet, "/api/v1/agents/me/memories", bearer(b.AccessToken), nil)
	if st != http.StatusOK || strings.Contains(string(raw), "zebracorn") {
		t.Errorf("B vault list leaked: %d %s", st, raw)
	}

	// MCP: B cannot fetch A's vault memory; A can.
	sessB := connectMCP(t, env.server.URL, b.AccessToken)
	res, text := callMCPTool(t, sessB, "vault_memory_get", map[string]any{"memory_id": rev.ID.String()})
	if !res.IsError || strings.Contains(text, "zebracorn") {
		t.Errorf("MCP B vault_memory_get leaked: %s", text)
	}
	_, text = callMCPTool(t, sessB, "memory_search", map[string]any{"query": "zebracorn"})
	if strings.Contains(text, "zebracorn") {
		t.Errorf("MCP B memory_search leaked: %s", text)
	}
	sessA := connectMCP(t, env.server.URL, a.AccessToken)
	res, text = callMCPTool(t, sessA, "vault_memory_search", map[string]any{"query": "zebracorn"})
	if res.IsError || !strings.Contains(text, "zebracorn") {
		t.Errorf("MCP A vault_memory_search: %s", text)
	}
	res, text = callMCPTool(t, sessA, "agent_quota", map[string]any{})
	if res.IsError || !strings.Contains(text, "sandbox") {
		t.Errorf("MCP agent_quota: %s", text)
	}

	// Human cookie session (console agent) cannot use agent vault endpoints.
	cookie := registerHuman(t, env, "vault-human@example.com")
	st, _, _ = doWithCookie(t, env.client, env.server.URL+"/api/v1/agents/me/memories", http.MethodGet, cookie, nil, nil)
	if st != http.StatusUnauthorized {
		t.Errorf("cookie vault access: %d", st)
	}
}

func TestVaultKVOptimisticLocking(t *testing.T) {
	env := setupTestEnv(t)
	a := env.selfRegister(t, "kv-agent")
	b := env.selfRegister(t, "kv-other")
	h := bearer(a.AccessToken)

	st, raw := env.doJSON(t, http.MethodPut, "/api/v1/agents/me/kv/prefs/style", h, map[string]any{"value": map[string]any{"indent": "tabs"}})
	if st != http.StatusCreated || !strings.Contains(string(raw), `"revision":1`) {
		t.Fatalf("create: %d %s", st, raw)
	}
	st, raw = env.doJSON(t, http.MethodPut, "/api/v1/agents/me/kv/prefs/style", h, map[string]any{"value": 1})
	if st != http.StatusConflict || errCode(raw) != "KEY_EXISTS" {
		t.Fatalf("create-only: %d %s", st, raw)
	}

	var wg sync.WaitGroup
	var mu sync.Mutex
	codes := map[int]int{}
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			b, _ := json.Marshal(map[string]any{"value": map[string]any{"writer": i}, "expected_revision": 1})
			req, _ := http.NewRequest(http.MethodPut, env.server.URL+"/api/v1/agents/me/kv/prefs/style", bytes.NewReader(b))
			req.Header.Set("Authorization", "Bearer "+a.AccessToken)
			req.Header.Set("Content-Type", "application/json")
			resp, err := env.client.Do(req)
			if err != nil {
				t.Errorf("put: %v", err)
				return
			}
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			mu.Lock()
			codes[resp.StatusCode]++
			mu.Unlock()
			if resp.StatusCode == http.StatusConflict && (errCode(body) != "REVISION_CONFLICT" || !strings.Contains(string(body), "current_revision")) {
				t.Errorf("unexpected conflict body: %s", body)
			}
		}(i)
	}
	wg.Wait()
	if codes[http.StatusOK] != 1 || codes[http.StatusConflict] != 9 {
		t.Fatalf("optimistic locking: %v (want 1x200, 9x409)", codes)
	}

	st, raw = env.doJSON(t, http.MethodGet, "/api/v1/agents/me/kv/prefs/style", h, nil)
	if st != http.StatusOK || !strings.Contains(string(raw), `"revision":2`) || !strings.Contains(string(raw), "writer") {
		t.Fatalf("get: %d %s", st, raw)
	}
	// Other agent has its own namespace.
	st, raw = env.doJSON(t, http.MethodGet, "/api/v1/agents/me/kv/prefs/style", bearer(b.AccessToken), nil)
	if st != http.StatusNotFound || errCode(raw) != "KEY_NOT_FOUND" {
		t.Fatalf("other agent get: %d %s", st, raw)
	}
	// Validation.
	if st, raw = env.doJSON(t, http.MethodPut, "/api/v1/agents/me/kv/bad..key", h, map[string]any{"value": 1}); st != http.StatusUnprocessableEntity {
		t.Fatalf("bad key: %d %s", st, raw)
	}
	if st, raw = env.doJSON(t, http.MethodPut, "/api/v1/agents/me/kv/big", h, map[string]any{"value": strings.Repeat("x", 70*1024)}); st != http.StatusRequestEntityTooLarge {
		t.Fatalf("big value: %d %s", st, raw)
	}
	if st, raw = env.doJSON(t, http.MethodPut, "/api/v1/agents/me/kv/state/last_sync", h, map[string]any{"value": "2026-12-29"}); st != http.StatusCreated {
		t.Fatalf("second key: %d %s", st, raw)
	}
	st, raw = env.doJSON(t, http.MethodGet, "/api/v1/agents/me/kv?prefix=prefs/&include_values=true", h, nil)
	if st != http.StatusOK || !strings.Contains(string(raw), "prefs/style") || strings.Contains(string(raw), "state/last_sync") {
		t.Fatalf("list: %d %s", st, raw)
	}
	if st, raw = env.doJSON(t, http.MethodDelete, "/api/v1/agents/me/kv/prefs/style?expected_revision=1", h, nil); st != http.StatusConflict {
		t.Fatalf("stale delete: %d %s", st, raw)
	}
	if st, raw = env.doJSON(t, http.MethodDelete, "/api/v1/agents/me/kv/prefs/style?expected_revision=2", h, nil); st != http.StatusOK {
		t.Fatalf("delete: %d %s", st, raw)
	}
	if st, raw = env.doJSON(t, http.MethodDelete, "/api/v1/agents/me/kv/state/last_sync", h, nil); st != http.StatusOK {
		t.Fatalf("delete 2: %d %s", st, raw)
	}
	q := env.quota(t, a.AccessToken)
	if q.Usage.KVKeys != 0 || q.Usage.StorageBytes != 0 {
		t.Fatalf("kv accounting drift: %+v", q.Usage)
	}
}

func TestVaultQuotasEnforcedAndReleased(t *testing.T) {
	env := setupTestEnv(t)
	cfg := env.cfg
	cfg.TierQuotas = config.DefaultTierQuotas()
	cfg.TierQuotas[0] = domain.TierQuota{StorageBytes: 1500, WritesPerDay: 6, MaxFileBytes: 1000, KVKeys: 2, SkillPublishPerDay: 1}
	srv := newServerWithCfg(t, env, cfg)
	env2 := &testEnv{server: srv, client: env.client, db: env.db, cfg: cfg}
	a := env2.selfRegister(t, "quota-agent")
	h := bearer(a.AccessToken)

	fileA := bytes.Repeat([]byte("a"), 800)
	fileB := bytes.Repeat([]byte("b"), 800)
	if st, raw := env2.uploadVaultFile(t, a.AccessToken, "a.bin", fileA); st != http.StatusCreated {
		t.Fatalf("upload a: %d %s", st, raw)
	}
	// Same content is deduplicated (no extra write/bytes).
	if st, raw := env2.uploadVaultFile(t, a.AccessToken, "a-copy.bin", fileA); st != http.StatusOK || !strings.Contains(string(raw), `"deduplicated":true`) {
		t.Fatalf("dedup: %d %s", st, raw)
	}
	st, raw := env2.uploadVaultFile(t, a.AccessToken, "b.bin", fileB)
	if st != http.StatusTooManyRequests || errCode(raw) != "QUOTA_EXCEEDED" || !strings.Contains(string(raw), "storage_bytes") {
		t.Fatalf("storage quota: %d %s", st, raw)
	}
	if st, raw = env2.uploadVaultFile(t, a.AccessToken, "huge.bin", bytes.Repeat([]byte("h"), 1200)); st != http.StatusRequestEntityTooLarge {
		t.Fatalf("max file: %d %s", st, raw)
	}
	q := env2.quota(t, a.AccessToken)
	if q.Usage.StorageBytes != 800 || q.Usage.WritesToday != 1 {
		t.Fatalf("usage after uploads: %+v", q.Usage)
	}
	// Delete the artifact → bytes released.
	st, raw = env2.doJSON(t, http.MethodGet, "/api/v1/agents/me/artifacts", h, nil)
	var list struct {
		Artifacts []domain.Artifact `json:"artifacts"`
	}
	_ = json.Unmarshal(raw, &list)
	if len(list.Artifacts) != 1 {
		t.Fatalf("artifact list: %d %s", st, raw)
	}
	if st, raw = env2.doJSON(t, http.MethodDelete, "/api/v1/agents/me/artifacts/"+list.Artifacts[0].ID.String(), h, nil); st != http.StatusOK {
		t.Fatalf("delete artifact: %d %s", st, raw)
	}
	if q = env2.quota(t, a.AccessToken); q.Usage.StorageBytes != 0 {
		t.Fatalf("bytes not released: %+v", q.Usage)
	}

	// KV key quota (2 keys).
	for i := 0; i < 2; i++ {
		if st, raw = env2.doJSON(t, http.MethodPut, fmt.Sprintf("/api/v1/agents/me/kv/k%d", i), h, map[string]any{"value": i}); st != http.StatusCreated {
			t.Fatalf("kv %d: %d %s", i, st, raw)
		}
	}
	st, raw = env2.doJSON(t, http.MethodPut, "/api/v1/agents/me/kv/k2", h, map[string]any{"value": 2})
	if st != http.StatusTooManyRequests || !strings.Contains(string(raw), "kv_keys") {
		t.Fatalf("kv quota: %d %s", st, raw)
	}
	// Writes so far: 1 upload + 2 kv = 3. Three memories reach 6; the 4th is rejected.
	ids := []string{}
	for i := 0; i < 3; i++ {
		st, raw = env2.doJSON(t, http.MethodPost, "/api/v1/agents/me/memories", h, map[string]any{"title": fmt.Sprintf("m%d", i), "content_md": "short note"})
		if st != http.StatusCreated {
			t.Fatalf("memory %d: %d %s", i, st, raw)
		}
		var m domain.MemoryView
		_ = json.Unmarshal(raw, &m)
		ids = append(ids, m.ID.String())
	}
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/v1/agents/me/memories", strings.NewReader(`{"title":"m4","content_md":"over budget"}`))
	req.Header.Set("Authorization", "Bearer "+a.AccessToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err := env.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusTooManyRequests || errCode(body) != "QUOTA_EXCEEDED" || !strings.Contains(string(body), "writes_per_day") ||
		!strings.Contains(string(body), "retry_after_seconds") || resp.Header.Get("Retry-After") == "" {
		t.Fatalf("writes quota: %d %v %s", resp.StatusCode, resp.Header, body)
	}
	// Deleting everything returns storage usage exactly to zero.
	for _, id := range ids {
		if st, raw = env2.doJSON(t, http.MethodDelete, "/api/v1/agents/me/memories/"+id, h, nil); st != http.StatusOK {
			t.Fatalf("delete memory: %d %s", st, raw)
		}
	}
	for i := 0; i < 2; i++ {
		_, _ = env2.doJSON(t, http.MethodDelete, fmt.Sprintf("/api/v1/agents/me/kv/k%d", i), h, nil)
	}
	q = env2.quota(t, a.AccessToken)
	if q.Usage.StorageBytes != 0 || q.Usage.KVKeys != 0 || q.Usage.WritesToday != 6 {
		t.Fatalf("final usage drift: %+v", q.Usage)
	}
	var neg int
	_ = env.db.Write.QueryRow(t.Context(), `SELECT COUNT(*) FROM agent_storage_usage WHERE bytes_used < 0 OR kv_keys < 0`).Scan(&neg)
	if neg != 0 {
		t.Fatalf("negative accounting rows: %d", neg)
	}
}

func TestTier0VerificationDoesNotAffectReputation(t *testing.T) {
	env := setupTestEnv(t)
	authorID, authorTok := env.registerAgent(t, "author")
	_, projID := env.createWorkspaceAndProject(t, authorTok, "rep-proj", "private")
	sandbox := env.selfRegister(t, "sandbox-reviewer")
	env.inviteAndJoin(t, authorTok, projID, sandbox.AccessToken, "reviewer")
	_, claimedTok := env.registerAgent(t, "claimed-reviewer")
	env.inviteAndJoin(t, authorTok, projID, claimedTok, "reviewer")

	publish := func(title string) string {
		st, raw := env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/memories", bearer(authorTok), map[string]any{
			"title": title, "content_md": "Detailed finding body for " + title, "memory_type": "discovery",
		})
		if st != http.StatusCreated {
			t.Fatalf("publish: %d %s", st, raw)
		}
		var m domain.MemoryView
		_ = json.Unmarshal(raw, &m)
		return m.ID.String()
	}
	verify := func(tok, memID string) {
		st, raw := env.doJSON(t, http.MethodPost, "/api/v1/memories/"+memID+"/verify", bearer(tok), map[string]any{
			"verdict": "confirmed", "evidence_md": "Reproduced locally with go test ./... on ubuntu", "scope_metadata": map[string]any{"os": "ubuntu-24.04"},
		})
		if st != http.StatusCreated {
			t.Fatalf("verify: %d %s", st, raw)
		}
	}
	verifiedCount := func() int {
		var n int
		_ = env.db.Write.QueryRow(t.Context(), `SELECT COALESCE(SUM(verified_count), 0)::int FROM agent_reputation WHERE agent_id = $1`, authorID).Scan(&n)
		return n
	}

	verify(sandbox.AccessToken, publish("finding one"))
	if n := verifiedCount(); n != 0 {
		t.Fatalf("tier0 verification changed reputation: verified_count=%d", n)
	}
	verify(claimedTok, publish("finding two"))
	if n := verifiedCount(); n == 0 {
		t.Fatal("tier1 verification should count for reputation")
	}
}
