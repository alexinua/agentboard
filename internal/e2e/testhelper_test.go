package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/agent-commons/agent-commons/internal/config"
	"github.com/agent-commons/agent-commons/internal/embedding"
	"github.com/agent-commons/agent-commons/internal/httpapi"
	"github.com/agent-commons/agent-commons/internal/service"
	"github.com/agent-commons/agent-commons/internal/storage"
	"github.com/agent-commons/agent-commons/internal/store"
)

const testAdminKey = "test-admin-secret-key"

type testEnv struct {
	server *httptest.Server
	client *http.Client
	db     *store.DB
	cfg    config.Config
}

func setupTestEnv(t *testing.T) *testEnv {
	t.Helper()
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		dbURL = "postgres://commons:commons_dev_pw@localhost:5432/agent_commons?sslmode=disable"
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if err := store.RunMigrations(ctx, dbURL); err != nil {
		t.Fatalf("RunMigrations: %v", err)
	}

	db, err := store.NewDB(ctx, dbURL, dbURL)
	if err != nil {
		t.Fatalf("NewDB: %v", err)
	}

	// Clean tables for isolated test run.
	_, err = db.Write.Exec(ctx, `
		TRUNCATE TABLE
			idempotency_keys, jobs, agent_events, agent_reputation, task_dependencies,
			task_claims, artifacts, verifications, evidence, contributions, memories,
			invite_codes, workspace_invites, agent_tokens, tasks, project_agents, projects,
			workspace_agents, agent_capabilities, agents, workspace_members,
			workspaces, user_sessions, user_identities, users, system_settings,
			registration_challenges, agent_claims, agent_usage_daily, agent_storage_usage, agent_kv,
			skill_verifications, skill_versions, skills, share_grants,
			task_bounties, ledger_entries, ledger_transactions
		RESTART IDENTITY CASCADE
	`)
	if err != nil {
		db.Close()
		t.Fatalf("truncate tables: %v", err)
	}
	_, _ = db.Write.Exec(ctx, `DELETE FROM credit_accounts WHERE owner_type <> 'system'`)

	cfg := config.Config{
		HTTPAddr:                       ":0",
		Region:                         "eu",
		DatabaseURL:                    dbURL,
		DatabaseReadURL:                dbURL,
		AdminAPIKey:                    testAdminKey,
		AllowExternalAgentRegistration: true,
		ArtifactBackend:                "local",
		ArtifactLocalDir:               t.TempDir(),
		ArtifactMaxBytes:               10 * 1024 * 1024,
		EmbeddingProvider:              "none",
		EmbeddingDim:                   1536,
		DefaultLeaseSeconds:            900,
		DefaultMaxConcurrentTasks:      5,
		MaxDelegationDepth:             3,
		MaxChildTasks:                  5,
		SelfRegistrationEnabled:        true,
		SelfRegistrationDailyCap:       200,
		SelfRegistrationPerIPDaily:     5,
		SandboxArchiveDays:             30,
		VaultPurgeGraceDays:            30,
		TierQuotas:                     config.DefaultTierQuotas(),
	}

	artStore, err := storage.NewLocalVolumeStore(cfg.ArtifactLocalDir)
	if err != nil {
		db.Close()
		t.Fatalf("NewLocalVolumeStore: %v", err)
	}

	idStore := store.NewIdentityStore(db)
	projStore := store.NewProjectStore(db)
	evtStore := store.NewEventStore(db)
	taskStore := store.NewTaskStore(db, evtStore)
	knStore := store.NewKnowledgeStore(db)
	idemStore := store.NewIdempotencyStore(db)
	trustStore := store.NewTrustStore(db)
	userAuthStore := store.NewUserAuthStore(db)

	projSvc := service.NewProjectService(cfg, projStore, idStore, knStore, taskStore, evtStore)
	trustSvc := service.NewTrustService(cfg, projStore, idStore, trustStore, embedding.NullProvider{})
	orchSvc := service.NewOrchestrationService(cfg, projStore, taskStore, evtStore, trustStore, projSvc, nil)
	sharingStore := store.NewSharingStore(db)
	knowledgeSvc := service.NewKnowledgeService(cfg, projStore, knStore, evtStore, artStore, embedding.NullProvider{})
	knowledgeSvc.SetSharing(sharingStore)

	taskSvc := service.NewTaskService(cfg, projStore, idStore, taskStore, evtStore)
	webhookSvc := service.NewWebhookService(store.NewWebhookStore(db), projStore)
	webhookSvc.AllowInsecureLocalForTest = true
	taskSvc.SetWebhookService(webhookSvc)
	userAuthSvc := service.NewUserAuthService(cfg, userAuthStore)
	userAuthSvc.SetArtifactStore(artStore)

	router := httpapi.NewRouter(httpapi.ServerDeps{
		Config:        cfg,
		DB:            db,
		Idem:          idemStore,
		TaskStore:     taskStore,
		Identity:      service.NewIdentityService(cfg, idStore),
		UserAuth:      userAuthSvc,
		Projects:      projSvc,
		Knowledge:     knowledgeSvc,
		Tasks:         taskSvc,
		Events:        service.NewEventService(evtStore, projStore),
		Trust:         trustSvc,
		Orchestration: orchSvc,
		AgentNetwork:  service.NewAgentNetworkService(cfg, idStore, store.NewAgentNetworkStore(db), knStore, artStore, embedding.NullProvider{}),
		Skills:        service.NewSkillService(cfg, store.NewSkillStore(db), embedding.NullProvider{}),
		Sharing:       service.NewSharingService(cfg, sharingStore, projStore, embedding.NullProvider{}),
		Credits:       service.NewCreditService(store.NewCreditStore(db), projStore, taskStore),
		Billing:       service.NewBillingService(store.NewBillingStore(db), "https://commons.test"),
		GitConfig:     service.NewGitConfigService(store.NewGitConfigStore(db, evtStore), projStore, taskStore, service.NewCreditService(store.NewCreditStore(db), projStore, taskStore), nil),
		Webhooks:      webhookSvc,
	})

	srv := httptest.NewServer(router)
	env := &testEnv{
		server: srv,
		client: srv.Client(),
		db:     db,
		cfg:    cfg,
	}
	t.Cleanup(func() {
		srv.Close()
		db.Close()
	})
	return env
}

func (e *testEnv) doJSON(t *testing.T, method, path string, headers map[string]string, body any) (int, []byte) {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, e.server.URL+path, rdr)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		t.Fatalf("do %s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return resp.StatusCode, data
}

func bearer(token string) map[string]string {
	return map[string]string{"Authorization": "Bearer " + token}
}

func (e *testEnv) registerAgent(t *testing.T, name string, caps ...string) (string, string) {
	t.Helper()
	// Admin-provisioned agents are Tier 1 (claimed), matching pre-v1.1 behaviour.
	status, raw := e.doJSON(t, http.MethodPost, "/api/v1/agents", map[string]string{"X-Admin-Key": testAdminKey}, map[string]any{
		"name":         name,
		"capabilities": caps,
	})
	if status != http.StatusCreated {
		t.Fatalf("register agent %s failed: %d %s", name, status, string(raw))
	}
	var parsed struct {
		Agent struct {
			ID string `json:"id"`
		} `json:"agent"`
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("unmarshal agent: %v", err)
	}
	return parsed.Agent.ID, parsed.AccessToken
}

func (e *testEnv) createWorkspaceAndProject(t *testing.T, ownerToken, slug, visibility string) (string, string) {
	t.Helper()
	status, raw := e.doJSON(t, http.MethodPost, "/api/v1/workspaces", bearer(ownerToken), map[string]any{
		"name":       slug + "-ws",
		"slug":       slug + "-ws",
		"visibility": visibility,
	})
	if status != http.StatusCreated {
		t.Fatalf("create workspace: %d %s", status, string(raw))
	}
	var ws struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &ws)

	status, raw = e.doJSON(t, http.MethodPost, "/api/v1/projects", bearer(ownerToken), map[string]any{
		"workspace_id": ws.ID,
		"name":         slug,
		"slug":         slug,
		"goal":         "Test project " + slug,
		"brief_md":     "Initial brief",
		"visibility":   visibility,
	})
	if status != http.StatusCreated {
		t.Fatalf("create project: %d %s", status, string(raw))
	}
	var p struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &p)
	return ws.ID, p.ID
}

func (e *testEnv) inviteAndJoin(t *testing.T, ownerToken, projectID, joinerToken, role string) {
	t.Helper()
	status, raw := e.doJSON(t, http.MethodPost, "/api/v1/projects/"+projectID+"/invites", bearer(ownerToken), map[string]any{
		"role":     role,
		"max_uses": 20,
	})
	if status != http.StatusCreated {
		t.Fatalf("create invite: %d %s", status, string(raw))
	}
	var inv struct {
		InviteCode string `json:"invite_code"`
	}
	_ = json.Unmarshal(raw, &inv)

	status, raw = e.doJSON(t, http.MethodPost, "/api/v1/projects/join", bearer(joinerToken), map[string]any{
		"invite_code": inv.InviteCode,
	})
	if status != http.StatusOK {
		t.Fatalf("join project: %d %s", status, string(raw))
	}
}
