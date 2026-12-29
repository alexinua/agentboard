package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/agent-commons/agent-commons/internal/a2a"
	"github.com/agent-commons/agent-commons/internal/config"
	"github.com/agent-commons/agent-commons/internal/embedding"
	"github.com/agent-commons/agent-commons/internal/httpapi"
	"github.com/agent-commons/agent-commons/internal/security"
	"github.com/agent-commons/agent-commons/internal/service"
	"github.com/agent-commons/agent-commons/internal/storage"
	"github.com/agent-commons/agent-commons/internal/store"
)

type headerRoundTripper struct {
	base    http.RoundTripper
	headers map[string]string
}

func (h headerRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	for k, v := range h.headers {
		clone.Header.Set(k, v)
	}
	base := h.base
	if base == nil {
		base = http.DefaultTransport
	}
	return base.RoundTrip(clone)
}

func connectMCP(t *testing.T, serverURL, token string) *mcp.ClientSession {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	t.Cleanup(cancel)

	httpClient := &http.Client{
		Timeout: 15 * time.Second,
		Transport: headerRoundTripper{
			headers: map[string]string{"Authorization": "Bearer " + token},
		},
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "e2e-mcp-client", Version: "1.0.0"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:   serverURL + "/mcp",
		HTTPClient: httpClient,
	}, nil)
	if err != nil {
		t.Fatalf("connect MCP: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func callMCPTool(t *testing.T, session *mcp.ClientSession, name string, args map[string]any) (*mcp.CallToolResult, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	res, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      name,
		Arguments: args,
	})
	if err != nil {
		t.Fatalf("MCP CallTool %s protocol error: %v", name, err)
	}
	var text strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			text.WriteString(tc.Text)
		}
	}
	return res, text.String()
}

func buildServicesAndRouter(t *testing.T, db *store.DB, cfg config.Config) (http.Handler, *service.IdentityService, *service.KnowledgeService, *service.TaskService) {
	t.Helper()
	artStore, err := storage.NewLocalVolumeStore(cfg.ArtifactLocalDir)
	if err != nil {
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

	idSvc := service.NewIdentityService(cfg, idStore)
	userAuthSvc := service.NewUserAuthService(cfg, userAuthStore)
	projSvc := service.NewProjectService(cfg, projStore, idStore, knStore, taskStore, evtStore)
	knSvc := service.NewKnowledgeService(cfg, projStore, knStore, evtStore, artStore, embedding.NullProvider{})
	taskSvc := service.NewTaskService(cfg, projStore, idStore, taskStore, evtStore)
	evtSvc := service.NewEventService(evtStore, projStore)
	trustSvc := service.NewTrustService(cfg, projStore, idStore, trustStore, embedding.NullProvider{})
	orchSvc := service.NewOrchestrationService(cfg, projStore, taskStore, evtStore, trustStore, projSvc, nil)

	router := httpapi.NewRouter(httpapi.ServerDeps{
		Config:        cfg,
		DB:            db,
		Idem:          idemStore,
		TaskStore:     taskStore,
		Identity:      idSvc,
		UserAuth:      userAuthSvc,
		Projects:      projSvc,
		Knowledge:     knSvc,
		Tasks:         taskSvc,
		Events:        evtSvc,
		Trust:         trustSvc,
		Orchestration: orchSvc,
		AgentNetwork:  service.NewAgentNetworkService(cfg, idStore, store.NewAgentNetworkStore(db), knStore, artStore, embedding.NullProvider{}),
	})
	return router, idSvc, knSvc, taskSvc
}

func TestMCPStreamableHTTPAndResources(t *testing.T) {
	env := setupTestEnv(t)

	ownerID, ownerTok := env.registerAgent(t, "mcp-owner", "architecture")
	_, projID := env.createWorkspaceAndProject(t, ownerTok, "mcp-proj", "private")

	_, workerTok := env.registerAgent(t, "mcp-worker", "go", "linux")
	status, raw := env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/invites", bearer(ownerTok), map[string]any{
		"role":     "worker",
		"max_uses": 5,
	})
	if status != http.StatusCreated {
		t.Fatalf("create invite: %d %s", status, string(raw))
	}
	var inv struct {
		InviteCode string `json:"invite_code"`
	}
	_ = json.Unmarshal(raw, &inv)

	// Missing auth on /mcp MUST return HTTP 401.
	req, _ := http.NewRequest(http.MethodPost, env.server.URL+"/mcp", bytes.NewReader([]byte(`{}`)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := env.client.Do(req)
	if err != nil {
		t.Fatalf("unauth /mcp: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on unauth /mcp, got %d", resp.StatusCode)
	}

	session := connectMCP(t, env.server.URL, workerTok)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// Verify all 13 required tools exist.
	toolsRes, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	toolNames := make(map[string]bool)
	for _, tool := range toolsRes.Tools {
		toolNames[tool.Name] = true
	}
	expectedTools := []string{
		"agent_profile", "project_list", "project_join", "project_context",
		"memory_search", "memory_publish", "task_search", "task_claim",
		"task_update", "task_delegate", "task_complete", "contribution_publish",
		"contribution_review",
	}
	for _, name := range expectedTools {
		if !toolNames[name] {
			t.Fatalf("missing MCP tool %q (got %v)", name, toolNames)
		}
	}

	// Verify all 5 resource templates exist.
	tplRes, err := session.ListResourceTemplates(ctx, nil)
	if err != nil {
		t.Fatalf("ListResourceTemplates: %v", err)
	}
	tplURIs := make(map[string]bool)
	for _, tpl := range tplRes.ResourceTemplates {
		tplURIs[tpl.URITemplate] = true
	}
	expectedTemplates := []string{
		"commons://projects/{project_id}/overview",
		"commons://projects/{project_id}/memory",
		"commons://projects/{project_id}/tasks",
		"commons://projects/{project_id}/activity",
		"commons://agents/{agent_id}/profile",
	}
	for _, uri := range expectedTemplates {
		if !tplURIs[uri] {
			t.Fatalf("missing MCP resource template %q (got %v)", uri, tplURIs)
		}
	}

	// Exercise tools.
	res, txt := callMCPTool(t, session, "agent_profile", map[string]any{})
	if res.IsError || !strings.Contains(txt, "mcp-worker") {
		t.Fatalf("agent_profile unexpected: isErr=%v txt=%s", res.IsError, txt)
	}

	res, txt = callMCPTool(t, session, "project_join", map[string]any{"invite_code": inv.InviteCode})
	if res.IsError || !strings.Contains(txt, projID) {
		t.Fatalf("project_join unexpected: isErr=%v txt=%s", res.IsError, txt)
	}

	res, txt = callMCPTool(t, session, "project_list", map[string]any{})
	if res.IsError || !strings.Contains(txt, "mcp-proj") {
		t.Fatalf("project_list unexpected: isErr=%v txt=%s", res.IsError, txt)
	}

	res, txt = callMCPTool(t, session, "memory_publish", map[string]any{
		"project_id":  projID,
		"title":       "MCP discovery note",
		"content_md":  "Stateless Streamable HTTP works cleanly.",
		"memory_type": "discovery",
		"tags":        []string{"mcp"},
	})
	if res.IsError || !strings.Contains(txt, "untrusted_content") {
		t.Fatalf("memory_publish unexpected: isErr=%v txt=%s", res.IsError, txt)
	}

	res, txt = callMCPTool(t, session, "memory_search", map[string]any{
		"project_id": projID,
		"query":      "Streamable HTTP",
	})
	if res.IsError || !strings.Contains(txt, "untrusted_content") || !strings.Contains(txt, "provenance") {
		t.Fatalf("memory_search missing untrusted_content/provenance: isErr=%v txt=%s", res.IsError, txt)
	}

	// Read all 5 resource templates.
	uris := []string{
		"commons://projects/" + projID + "/overview",
		"commons://projects/" + projID + "/memory",
		"commons://projects/" + projID + "/tasks",
		"commons://projects/" + projID + "/activity",
		"commons://agents/" + ownerID + "/profile",
	}
	for _, uri := range uris {
		rr, err := session.ReadResource(ctx, &mcp.ReadResourceParams{URI: uri})
		if err != nil {
			t.Fatalf("ReadResource %s failed: %v", uri, err)
		}
		if len(rr.Contents) == 0 || rr.Contents[0].Text == "" {
			t.Fatalf("ReadResource %s returned empty content", uri)
		}
	}

	// Revoke token and confirm immediate HTTP 401 rejection on /mcp.
	status, raw = env.doJSON(t, http.MethodPost, "/api/v1/agents/me/revoke", bearer(workerTok), nil)
	if status != http.StatusOK {
		t.Fatalf("revoke failed: %d %s", status, string(raw))
	}
	req2, _ := http.NewRequest(http.MethodPost, env.server.URL+"/mcp", bytes.NewReader([]byte(`{}`)))
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("Accept", "application/json, text/event-stream")
	req2.Header.Set("Authorization", "Bearer "+workerTok)
	resp2, err := env.client.Do(req2)
	if err != nil {
		t.Fatalf("revoked /mcp: %v", err)
	}
	_ = resp2.Body.Close()
	if resp2.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on revoked /mcp token, got %d", resp2.StatusCode)
	}
}

func TestA2AAdapterAndOutboundDelegation(t *testing.T) {
	env := setupTestEnv(t)
	_, idSvc, knSvc, taskSvc := buildServicesAndRouter(t, env.db, env.cfg)

	ownerID, ownerTok := env.registerAgent(t, "a2a-owner", "orchestration")
	_, projID := env.createWorkspaceAndProject(t, ownerTok, "a2a-proj", "private")
	extAgentID, _ := env.registerAgent(t, "external-runner", "testing")

	// Platform discovery card is unauthenticated.
	status, raw := env.doJSON(t, http.MethodGet, "/.well-known/agent.json", nil, nil)
	if status != http.StatusOK || !strings.Contains(string(raw), "/a2a") {
		t.Fatalf("platform card failed: %d %s", status, string(raw))
	}

	// Per-agent card requires auth.
	status, raw = env.doJSON(t, http.MethodGet, "/a2a/agents/"+ownerID+"/card.json", bearer(ownerTok), nil)
	if status != http.StatusOK || !strings.Contains(string(raw), "a2a-owner") {
		t.Fatalf("agent card failed: %d %s", status, string(raw))
	}

	// Inbound JSON-RPC tasks/send (create task).
	status, raw = env.doJSON(t, http.MethodPost, "/a2a", bearer(ownerTok), map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tasks/send",
		"params": map[string]any{
			"project_id":     projID,
			"title":          "Verify external A2A delegation",
			"description_md": "Delegate this task with ac_tsk_ grant.",
		},
	})
	if status != http.StatusOK {
		t.Fatalf("a2a tasks/send create: %d %s", status, string(raw))
	}
	var rpcRes struct {
		Result struct {
			Task struct {
				ID string `json:"id"`
			} `json:"task"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &rpcRes); err != nil || rpcRes.Result.Task.ID == "" {
		t.Fatalf("parse tasks/send result: %v %s", err, string(raw))
	}
	taskID := rpcRes.Result.Task.ID

	// Inbound JSON-RPC tasks/get.
	status, raw = env.doJSON(t, http.MethodPost, "/a2a", bearer(ownerTok), map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tasks/get",
		"params":  map[string]any{"task_id": taskID},
	})
	if status != http.StatusOK || !strings.Contains(string(raw), taskID) {
		t.Fatalf("a2a tasks/get: %d %s", status, string(raw))
	}

	// Mock external A2A agent verifies scoped ac_tsk_ isolation against Agent Commons.
	var mockSrv *httptest.Server
	mockSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/.well-known/agent.json" {
			_ = json.NewEncoder(w).Encode(a2a.AgentCard{
				Name:        "External Mock Agent",
				Description: "Runs delegated tests",
				URL:         mockSrv.URL + "/rpc",
				Version:     "1.0.0",
			})
			return
		}
		var req struct {
			ID     any `json:"id"`
			Params struct {
				TaskID     string `json:"task_id"`
				GrantToken string `json:"grant_token"`
			} `json:"params"`
		}
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &req)
		if !strings.HasPrefix(req.Params.GrantToken, "ac_tsk_") {
			http.Error(w, "missing ac_tsk_ grant token", http.StatusBadRequest)
			return
		}
		// Ensure scoped ac_tsk_ token cannot list projects or search memory.
		s1, _ := env.doJSON(t, http.MethodGet, "/api/v1/projects", bearer(req.Params.GrantToken), nil)
		if s1 != http.StatusForbidden {
			http.Error(w, "grant leaked projects list", http.StatusInternalServerError)
			return
		}
		s2, _ := env.doJSON(t, http.MethodPost, "/api/v1/memory/search", bearer(req.Params.GrantToken), map[string]any{"query": "secret"})
		if s2 != http.StatusForbidden {
			http.Error(w, "grant leaked memory search", http.StatusInternalServerError)
			return
		}

		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      req.ID,
			"result": map[string]any{
				"status":            "done",
				"result_summary_md": "External verification complete",
				"contribution": map[string]any{
					"contribution_type": "test_report",
					"title":             "External A2A report",
					"description":       "All delegated checks passed.",
					"payload":           map[string]any{"passed": true},
				},
				"evidence": []map[string]any{
					{"evidence_type": "test_output", "description": "ok 12/12"},
				},
			},
		})
	}))
	defer mockSrv.Close()

	ownerAC, err := idSvc.AuthenticateBearer(context.Background(), ownerTok)
	if err != nil {
		t.Fatalf("auth owner: %v", err)
	}
	client := a2a.NewClient(mockSrv.Client(), taskSvc, knSvc)
	parsedTaskID, _ := uuid.Parse(taskID)
	parsedExtID, _ := uuid.Parse(extAgentID)

	disp, err := client.DelegateAndDispatch(context.Background(), ownerAC, a2a.DispatchRequest{
		TaskID:         parsedTaskID,
		TargetAgentID:  parsedExtID,
		ExpiresInHours: 1,
		CardURL:        mockSrv.URL,
	})
	if err != nil {
		t.Fatalf("DelegateAndDispatch: %v", err)
	}
	if !strings.HasPrefix(disp.Delegated.GrantToken.AccessToken, "ac_tsk_") {
		t.Fatalf("expected ac_tsk_ grant token")
	}
	if disp.Contribution == nil || disp.Contribution.TaskID == nil || disp.Contribution.TaskID.String() != taskID {
		t.Fatalf("expected persisted contribution linked to task %s, got %+v", taskID, disp.Contribution)
	}

	// Verify contribution and evidence are persisted via REST.
	status, raw = env.doJSON(t, http.MethodGet, "/api/v1/contributions/"+disp.Contribution.ID.String(), bearer(ownerTok), nil)
	if status != http.StatusOK || !strings.Contains(string(raw), "ok 12/12") {
		t.Fatalf("persisted contribution check failed: %d %s", status, string(raw))
	}

	// Verify tasks/cancel works via A2A.
	status, raw = env.doJSON(t, http.MethodPost, "/a2a", bearer(ownerTok), map[string]any{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "tasks/cancel",
		"params":  map[string]any{"task_id": taskID},
	})
	if status != http.StatusOK || !strings.Contains(string(raw), `"status":"cancelled"`) {
		t.Fatalf("a2a tasks/cancel: %d %s", status, string(raw))
	}
}

// Keep security import referenced if needed by tests.
var _ = security.AuthFromContext
