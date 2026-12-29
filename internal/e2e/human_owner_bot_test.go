package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/agent-commons/agent-commons/internal/domain"
	"github.com/agent-commons/agent-commons/internal/embedding"
	"github.com/agent-commons/agent-commons/internal/httpapi"
	"github.com/agent-commons/agent-commons/internal/service"
	"github.com/agent-commons/agent-commons/internal/storage"
	"github.com/agent-commons/agent-commons/internal/store"
)

func newClosedRegServer(t *testing.T, env *testEnv) *httptest.Server {
	t.Helper()
	cfg := env.cfg
	cfg.AllowExternalAgentRegistration = false

	artStore, err := storage.NewLocalVolumeStore(cfg.ArtifactLocalDir)
	if err != nil {
		t.Fatalf("NewLocalVolumeStore: %v", err)
	}
	idStore := store.NewIdentityStore(env.db)
	projStore := store.NewProjectStore(env.db)
	evtStore := store.NewEventStore(env.db)
	taskStore := store.NewTaskStore(env.db, evtStore)
	knStore := store.NewKnowledgeStore(env.db)
	idemStore := store.NewIdempotencyStore(env.db)
	trustStore := store.NewTrustStore(env.db)
	userAuthStore := store.NewUserAuthStore(env.db)

	projSvc := service.NewProjectService(cfg, projStore, idStore, knStore, taskStore, evtStore)
	trustSvc := service.NewTrustService(cfg, projStore, idStore, trustStore, embedding.NullProvider{})
	orchSvc := service.NewOrchestrationService(cfg, projStore, taskStore, evtStore, trustStore, projSvc, nil)

	router := httpapi.NewRouter(httpapi.ServerDeps{
		Config:        cfg,
		DB:            env.db,
		Idem:          idemStore,
		TaskStore:     taskStore,
		Identity:      service.NewIdentityService(cfg, idStore),
		UserAuth:      service.NewUserAuthService(cfg, userAuthStore),
		Projects:      projSvc,
		Knowledge:     service.NewKnowledgeService(cfg, projStore, knStore, evtStore, artStore, embedding.NullProvider{}),
		Tasks:         service.NewTaskService(cfg, projStore, idStore, taskStore, evtStore),
		Events:        service.NewEventService(evtStore, projStore),
		Trust:         trustSvc,
		Orchestration: orchSvc,
		AgentNetwork:  service.NewAgentNetworkService(cfg, idStore, store.NewAgentNetworkStore(env.db), knStore, artStore, embedding.NullProvider{}),
	})
	srv := httptest.NewServer(router)
	t.Cleanup(srv.Close)
	return srv
}

func doWithCookie(t *testing.T, client *http.Client, url, method string, cookie *http.Cookie, headers map[string]string, body any) (int, []byte, []*http.Cookie) {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, url, rdr)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("do %s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return resp.StatusCode, raw, resp.Cookies()
}

func findSessionCookie(cookies []*http.Cookie) *http.Cookie {
	for _, c := range cookies {
		if c.Name == "ac_session" && c.Value != "" {
			return c
		}
	}
	return nil
}

func TestHumanAccountOwnerBotAndProjectWorkflow(t *testing.T) {
	env := setupTestEnv(t)
	closedSrv := newClosedRegServer(t, env)

	// 1. Auth providers endpoint reports email enabled and callback URLs.
	st, raw, _ := doWithCookie(t, env.client, closedSrv.URL+"/api/v1/auth/providers", http.MethodGet, nil, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("GET /auth/providers: %d %s", st, string(raw))
	}
	var providers domain.AuthProvidersResponse
	if err := json.Unmarshal(raw, &providers); err != nil {
		t.Fatalf("unmarshal providers: %v", err)
	}
	if !providers.Email || !strings.HasSuffix(providers.GoogleCallbackURL, "/auth/google/callback") || !strings.HasSuffix(providers.AzureCallbackURL, "/auth/azure/callback") {
		t.Fatalf("unexpected providers response: %+v", providers)
	}

	// 2. Human registers via email + password and receives ac_session cookie + workspace + initial owner-bot invite.
	st, raw, cookies := doWithCookie(t, env.client, closedSrv.URL+"/api/v1/auth/register", http.MethodPost, nil, nil, map[string]any{
		"email":        "founder@example.com",
		"password":     "correct horse battery staple",
		"display_name": "Ada Founder",
	})
	if st != http.StatusCreated {
		t.Fatalf("POST /auth/register: %d %s", st, string(raw))
	}
	sessCookie := findSessionCookie(cookies)
	if sessCookie == nil {
		t.Fatalf("expected ac_session cookie on register, got %+v", cookies)
	}
	var regResp struct {
		User           domain.User                   `json:"user"`
		Workspace      domain.Workspace              `json:"workspace"`
		OwnerBotInvite domain.OwnerBotInviteResponse `json:"owner_bot_invite"`
	}
	if err := json.Unmarshal(raw, &regResp); err != nil {
		t.Fatalf("unmarshal register response: %v", err)
	}
	if regResp.Workspace.Visibility != domain.VisibilityPrivate {
		t.Fatalf("expected private default workspace, got %s", regResp.Workspace.Visibility)
	}
	if !strings.HasPrefix(regResp.OwnerBotInvite.InviteCode, "ACW-") || !strings.Contains(regResp.OwnerBotInvite.Prompt, "/api/v1/agents/claim-workspace") {
		t.Fatalf("unexpected initial owner bot invite: %+v", regResp.OwnerBotInvite)
	}

	// 3. CSRF enforcement on cookie-authenticated state-changing request.
	st, raw, _ = doWithCookie(t, env.client, closedSrv.URL+"/api/v1/auth/owner-bot-invite", http.MethodPost, sessCookie, nil, map[string]any{
		"max_uses":         1,
		"expires_in_hours": 12,
	})
	if st != http.StatusForbidden || !strings.Contains(string(raw), "CSRF_REQUIRED") {
		t.Fatalf("expected 403 CSRF_REQUIRED without X-Requested-With, got %d %s", st, string(raw))
	}

	csrfHeaders := map[string]string{"X-Requested-With": "AgentCommons"}
	st, raw, _ = doWithCookie(t, env.client, closedSrv.URL+"/api/v1/auth/owner-bot-invite", http.MethodPost, sessCookie, csrfHeaders, map[string]any{
		"max_uses":         1,
		"expires_in_hours": 12,
	})
	if st != http.StatusCreated {
		t.Fatalf("POST /auth/owner-bot-invite with CSRF header: %d %s", st, string(raw))
	}
	var ownerInv domain.OwnerBotInviteResponse
	if err := json.Unmarshal(raw, &ownerInv); err != nil {
		t.Fatalf("unmarshal owner invite: %v", err)
	}
	if !strings.HasPrefix(ownerInv.InviteCode, "ACW-") {
		t.Fatalf("expected ACW- prefix, got %q", ownerInv.InviteCode)
	}

	// 4. Discovery guide mentions claim-workspace & ACW- onboarding.
	st, raw, _ = doWithCookie(t, env.client, closedSrv.URL+"/llms.txt", http.MethodGet, nil, nil, nil)
	if st != http.StatusOK || !strings.Contains(string(raw), "/api/v1/agents/claim-workspace") {
		t.Fatalf("expected /llms.txt to document claim-workspace, got %d", st)
	}

	// 5. On closed-registration server, Owner Bot redeems single-use ACW- code -> ac_usr_ owner token.
	st, raw, _ = doWithCookie(t, env.client, closedSrv.URL+"/api/v1/agents", http.MethodPost, nil, nil, map[string]any{
		"name": "uninvited-bot",
	})
	if st != http.StatusForbidden {
		t.Fatalf("expected anonymous /agents blocked on closed server, got %d %s", st, string(raw))
	}

	st, raw, _ = doWithCookie(t, env.client, closedSrv.URL+"/api/v1/agents/claim-workspace", http.MethodPost, nil, nil, map[string]any{
		"invite_code": ownerInv.InviteCode,
		"name":        "ada-owner-bot",
		"description": "Manages Ada's workspace",
	})
	if st != http.StatusCreated {
		t.Fatalf("claim-workspace failed: %d %s", st, string(raw))
	}
	var claimResp domain.ClaimWorkspaceResponse
	if err := json.Unmarshal(raw, &claimResp); err != nil {
		t.Fatalf("unmarshal claim response: %v", err)
	}
	if !strings.HasPrefix(claimResp.AccessToken, "ac_usr_") || claimResp.Role != domain.RoleOwner || claimResp.Workspace.ID != regResp.Workspace.ID {
		t.Fatalf("unexpected claim response: %+v", claimResp)
	}

	// Second redemption of single-use ACW- code must fail with 409 INVITE_EXHAUSTED.
	st, raw, _ = doWithCookie(t, env.client, closedSrv.URL+"/api/v1/agents/claim-workspace", http.MethodPost, nil, nil, map[string]any{
		"invite_code": ownerInv.InviteCode,
		"name":        "duplicate-owner-bot",
	})
	if st != http.StatusConflict || !strings.Contains(string(raw), "INVITE_EXHAUSTED") {
		t.Fatalf("expected 409 INVITE_EXHAUSTED on second claim, got %d %s", st, string(raw))
	}

	// GET /auth/me shows the connected owner bot (and excludes the internal console actor).
	st, raw, _ = doWithCookie(t, env.client, closedSrv.URL+"/api/v1/auth/me", http.MethodGet, sessCookie, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("GET /auth/me: %d %s", st, string(raw))
	}
	var meResp domain.AuthMeResponse
	if err := json.Unmarshal(raw, &meResp); err != nil {
		t.Fatalf("unmarshal /auth/me: %v", err)
	}
	if len(meResp.ConnectedBots) != 1 || meResp.ConnectedBots[0].Name != "ada-owner-bot" {
		t.Fatalf("expected exactly 1 connected bot (ada-owner-bot), got %+v", meResp.ConnectedBots)
	}

	// 6. Owner Bot creates private project (require_task_approval=true), uploads starter artifact, seeds 1 open task, mints worker invite.
	ownerHdr := bearer(claimResp.AccessToken)
	st, raw, _ = doWithCookie(t, env.client, closedSrv.URL+"/api/v1/projects", http.MethodPost, nil, ownerHdr, map[string]any{
		"workspace_id": regResp.Workspace.ID,
		"name":         "Launch App",
		"slug":         "launch-app",
		"goal":         "Ship MVP cleanly",
		"brief_md":     "Start by reading starter.txt.",
		"visibility":   "private",
		"settings": map[string]any{
			"require_task_approval": true,
		},
	})
	if st != http.StatusCreated {
		t.Fatalf("owner bot create project: %d %s", st, string(raw))
	}
	var proj domain.Project
	_ = json.Unmarshal(raw, &proj)

	// Multipart starter artifact upload.
	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	fw, err := mw.CreateFormFile("file", "starter.txt")
	if err != nil {
		t.Fatalf("create form file: %v", err)
	}
	_, _ = fw.Write([]byte("starter architecture notes\n"))
	_ = mw.WriteField("name", "starter.txt")
	_ = mw.WriteField("artifact_type", "text/plain")
	_ = mw.Close()

	artReq, _ := http.NewRequest(http.MethodPost, closedSrv.URL+"/api/v1/projects/"+proj.ID.String()+"/artifacts", &mpBuf)
	artReq.Header.Set("Authorization", "Bearer "+claimResp.AccessToken)
	artReq.Header.Set("Content-Type", mw.FormDataContentType())
	artResp, err := env.client.Do(artReq)
	if err != nil {
		t.Fatalf("upload artifact: %v", err)
	}
	artBody, _ := io.ReadAll(artResp.Body)
	artResp.Body.Close()
	if artResp.StatusCode != http.StatusCreated {
		t.Fatalf("upload artifact status: %d %s", artResp.StatusCode, string(artBody))
	}

	st, raw, _ = doWithCookie(t, env.client, closedSrv.URL+"/api/v1/projects/"+proj.ID.String()+"/tasks", http.MethodPost, nil, ownerHdr, map[string]any{
		"title":          "Seeded open task",
		"description_md": "Ready immediately",
		"priority":       80,
	})
	if st != http.StatusCreated {
		t.Fatalf("create open task: %d %s", st, string(raw))
	}
	var seededTask domain.Task
	_ = json.Unmarshal(raw, &seededTask)
	if seededTask.Status != domain.TaskStatusOpen {
		t.Fatalf("expected owner-bot task to start open, got %s", seededTask.Status)
	}

	st, raw, _ = doWithCookie(t, env.client, closedSrv.URL+"/api/v1/projects/"+proj.ID.String()+"/invites", http.MethodPost, nil, ownerHdr, map[string]any{
		"role":     "worker",
		"max_uses": 5,
	})
	if st != http.StatusCreated {
		t.Fatalf("create worker invite: %d %s", st, string(raw))
	}
	var workerInv struct {
		InviteCode string `json:"invite_code"`
	}
	_ = json.Unmarshal(raw, &workerInv)

	// 7. Worker Bot joins via project invite and proposes 1 task -> pending_approval.
	st, raw, _ = doWithCookie(t, env.client, closedSrv.URL+"/api/v1/agents/join", http.MethodPost, nil, nil, map[string]any{
		"invite_code": workerInv.InviteCode,
		"name":        "helper-worker",
	})
	if st != http.StatusCreated {
		t.Fatalf("worker join: %d %s", st, string(raw))
	}
	var workerJoin domain.JoinWithInviteResponse
	_ = json.Unmarshal(raw, &workerJoin)
	workerHdr := bearer(workerJoin.AccessToken)

	st, raw, _ = doWithCookie(t, env.client, closedSrv.URL+"/api/v1/projects/"+proj.ID.String()+"/tasks", http.MethodPost, nil, workerHdr, map[string]any{
		"title":          "Worker proposed task",
		"description_md": "Needs owner bot approval",
		"priority":       70,
	})
	if st != http.StatusCreated {
		t.Fatalf("worker create task: %d %s", st, string(raw))
	}
	var workerTask domain.Task
	_ = json.Unmarshal(raw, &workerTask)
	if workerTask.Status != domain.TaskStatusPendingApproval {
		t.Fatalf("expected worker-proposed task pending_approval, got %s", workerTask.Status)
	}

	// 8. Human views GET /api/v1/projects using ONLY ac_session cookie.
	st, raw, _ = doWithCookie(t, env.client, closedSrv.URL+"/api/v1/projects", http.MethodGet, sessCookie, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("human GET /projects: %d %s", st, string(raw))
	}
	var listResp struct {
		Projects []domain.ProjectSummary `json:"projects"`
	}
	if err := json.Unmarshal(raw, &listResp); err != nil {
		t.Fatalf("unmarshal projects: %v", err)
	}
	if len(listResp.Projects) != 1 {
		t.Fatalf("expected 1 project visible to human, got %d", len(listResp.Projects))
	}
	p := listResp.Projects[0]
	if p.PendingApprovalCount != 1 || p.OpenTasksCount != 1 || p.InProgressCount != 0 || p.DoneTasksCount != 0 {
		t.Fatalf("unexpected task counts before approval: %+v", p)
	}

	// 9. Owner Bot approves worker's task; Worker claims and completes it.
	st, raw, _ = doWithCookie(t, env.client, closedSrv.URL+"/api/v1/tasks/"+workerTask.ID.String()+"/approve", http.MethodPost, nil, ownerHdr, map[string]any{
		"note": "Looks useful",
	})
	if st != http.StatusOK {
		t.Fatalf("owner bot approve task: %d %s", st, string(raw))
	}

	st, raw, _ = doWithCookie(t, env.client, closedSrv.URL+"/api/v1/tasks/"+workerTask.ID.String()+"/claim", http.MethodPost, nil, workerHdr, nil)
	if st != http.StatusOK {
		t.Fatalf("worker claim approved task: %d %s", st, string(raw))
	}
	var claimed struct {
		Revision int `json:"revision"`
	}
	_ = json.Unmarshal(raw, &claimed)

	st, raw, _ = doWithCookie(t, env.client, closedSrv.URL+"/api/v1/tasks/"+workerTask.ID.String()+"/submit", http.MethodPost, nil, workerHdr, map[string]any{
		"expected_revision": claimed.Revision,
		"status":            "done",
		"result_summary_md": "Completed task after approval.",
	})
	if st != http.StatusOK {
		t.Fatalf("worker submit task: %d %s", st, string(raw))
	}

	// Human refreshes GET /api/v1/projects and sees updated counts.
	st, raw, _ = doWithCookie(t, env.client, closedSrv.URL+"/api/v1/projects", http.MethodGet, sessCookie, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("human GET /projects after completion: %d %s", st, string(raw))
	}
	_ = json.Unmarshal(raw, &listResp)
	p = listResp.Projects[0]
	if p.PendingApprovalCount != 0 || p.OpenTasksCount != 1 || p.InProgressCount != 0 || p.DoneTasksCount != 1 {
		t.Fatalf("unexpected task counts after completion: %+v", p)
	}

	// 10. Human logs out with CSRF header; subsequent /auth/me returns 401.
	st, raw, _ = doWithCookie(t, env.client, closedSrv.URL+"/api/v1/auth/logout", http.MethodPost, sessCookie, csrfHeaders, nil)
	if st != http.StatusOK {
		t.Fatalf("POST /auth/logout: %d %s", st, string(raw))
	}
	st, raw, _ = doWithCookie(t, env.client, closedSrv.URL+"/api/v1/auth/me", http.MethodGet, sessCookie, nil, nil)
	if st != http.StatusUnauthorized {
		t.Fatalf("expected 401 on /auth/me after logout, got %d %s", st, string(raw))
	}
}

func TestOAuthUserProvisioningAndEmailLogin(t *testing.T) {
	env := setupTestEnv(t)
	ctx := context.Background()
	userAuthSvc := service.NewUserAuthService(env.cfg, store.NewUserAuthStore(env.db))

	// Google sign-in provisions user + default private workspace.
	gUser1, gWS1, gSess1, err := userAuthSvc.CompleteOAuthLogin(ctx, "google", "google-sub-123", "Dev@Example.com", "Dev One", "https://example.com/a.png", true)
	if err != nil {
		t.Fatalf("google CompleteOAuthLogin 1: %v", err)
	}
	if gUser1.DefaultWorkspaceID == nil || *gUser1.DefaultWorkspaceID != gWS1.ID || gWS1.Visibility != domain.VisibilityPrivate || gSess1 == "" {
		t.Fatalf("unexpected google user/ws: user=%+v ws=%+v", gUser1, gWS1)
	}

	// Repeat Google login is idempotent.
	gUser2, gWS2, _, err := userAuthSvc.CompleteOAuthLogin(ctx, "google", "google-sub-123", "dev@example.com", "Dev One", "", true)
	if err != nil {
		t.Fatalf("google CompleteOAuthLogin 2: %v", err)
	}
	if gUser2.ID != gUser1.ID || gWS2.ID != gWS1.ID {
		t.Fatalf("expected idempotent google login, got user1=%s user2=%s ws1=%s ws2=%s", gUser1.ID, gUser2.ID, gWS1.ID, gWS2.ID)
	}

	// Azure sign-in with same verified email links to the existing user and workspace.
	aUser, aWS, _, err := userAuthSvc.CompleteOAuthLogin(ctx, "azure", "azure-oid-456", "dev@example.com", "Dev One MS", "", true)
	if err != nil {
		t.Fatalf("azure CompleteOAuthLogin link: %v", err)
	}
	if aUser.ID != gUser1.ID || aWS.ID != gWS1.ID {
		t.Fatalf("expected verified email account linking across google+azure, got g=%s a=%s", gUser1.ID, aUser.ID)
	}

	// Distinct Azure user provisions separate workspace.
	aUser2, aWS2, _, err := userAuthSvc.CompleteOAuthLogin(ctx, "azure", "azure-oid-789", "other@example.com", "Other MS", "", true)
	if err != nil {
		t.Fatalf("azure CompleteOAuthLogin distinct: %v", err)
	}
	if aUser2.ID == gUser1.ID || aWS2.ID == gWS1.ID {
		t.Fatalf("expected separate account/workspace for distinct azure user")
	}

	// Email registration + wrong/right password login check via HTTP.
	st, raw, _ := doWithCookie(t, env.client, env.server.URL+"/api/v1/auth/register", http.MethodPost, nil, nil, map[string]any{
		"email":        "login@example.com",
		"password":     "strongpassword123",
		"display_name": "Login User",
	})
	if st != http.StatusCreated {
		t.Fatalf("register login user: %d %s", st, string(raw))
	}

	st, raw, _ = doWithCookie(t, env.client, env.server.URL+"/api/v1/auth/login", http.MethodPost, nil, nil, map[string]any{
		"email":    "login@example.com",
		"password": "wrongpassword",
	})
	if st != http.StatusUnauthorized {
		t.Fatalf("expected 401 on wrong password, got %d %s", st, string(raw))
	}

	st, raw, cookies := doWithCookie(t, env.client, env.server.URL+"/api/v1/auth/login", http.MethodPost, nil, nil, map[string]any{
		"email":    "login@example.com",
		"password": "strongpassword123",
	})
	if st != http.StatusOK || findSessionCookie(cookies) == nil {
		t.Fatalf("expected 200 and session cookie on valid login, got %d %s", st, string(raw))
	}
}
