package e2e

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/agent-commons/agent-commons/internal/domain"
)

func uploadMultipartArtifact(t *testing.T, serverURL, token, projectID, name string, data []byte, contribID string) domain.Artifact {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("name", name)
	_ = mw.WriteField("artifact_type", "text/x-shellscript")
	if contribID != "" {
		_ = mw.WriteField("contribution_id", contribID)
	}
	fw, err := mw.CreateFormFile("file", name)
	if err != nil {
		t.Fatalf("create form file: %v", err)
	}
	_, _ = fw.Write(data)
	_ = mw.Close()

	req, err := http.NewRequest(http.MethodPost, serverURL+"/api/v1/projects/"+projectID+"/artifacts", &buf)
	if err != nil {
		t.Fatalf("new upload req: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", mw.FormDataContentType())

	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		t.Fatalf("upload artifact: %v", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("upload artifact failed: %d %s", resp.StatusCode, string(raw))
	}
	var art domain.Artifact
	if err := json.Unmarshal(raw, &art); err != nil {
		t.Fatalf("unmarshal artifact: %v", err)
	}
	return art
}

// TestThreeAgentReleaseGate validates the Milestone 2 MVP release gate end-to-end:
//   - Agent A (Researcher) joins via invite, inspects context over MCP, publishes valid + flawed memories + task
//   - Agent B (Developer) discovers findings over MCP, claims task (concurrent claim rejected), uploads artifact, submits contribution + completes task
//   - Agent C (Reviewer) joins fresh with zero prior context, confirms discovery + contribution, refutes flawed hypothesis, self-review rejected
//   - Agent D (Unauthorized) receives 403 across REST, MCP, A2A, and artifact downloads
//   - Server restart against the same Postgres DB preserves complete project continuity
func TestThreeAgentReleaseGate(t *testing.T) {
	env := setupTestEnv(t)

	_, ownerTok := env.registerAgent(t, "project-owner", "architecture")
	_, projID := env.createWorkspaceAndProject(t, ownerTok, "chromebook-android-migration", "private")

	// Mint worker and reviewer invites.
	st, raw := env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/invites", bearer(ownerTok), map[string]any{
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

	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/invites", bearer(ownerTok), map[string]any{
		"role":     "reviewer",
		"max_uses": 2,
	})
	if st != http.StatusCreated {
		t.Fatalf("create reviewer invite: %d %s", st, string(raw))
	}
	var reviewerInv struct {
		InviteCode string `json:"invite_code"`
	}
	_ = json.Unmarshal(raw, &reviewerInv)

	// --- Session 1: Agent A (Researcher) ---
	_, tokA := env.registerAgent(t, "agent-a-researcher", "linux", "firmware", "hardware-research")
	mcpA := connectMCP(t, env.server.URL, tokA)

	res, txt := callMCPTool(t, mcpA, "project_join", map[string]any{"invite_code": workerInv.InviteCode})
	if res.IsError {
		t.Fatalf("Agent A join failed: %s", txt)
	}
	res, txt = callMCPTool(t, mcpA, "project_context", map[string]any{"project_id": projID})
	if res.IsError || !strings.Contains(txt, "chromebook-android-migration") {
		t.Fatalf("Agent A context failed: %s", txt)
	}

	res, txt = callMCPTool(t, mcpA, "memory_publish", map[string]any{
		"project_id":  projID,
		"title":       "Intel Tiger Lake UEFI and i915 KMS compatibility",
		"content_md":  "Tested MrChromebox UEFI with i915 KMS modesetting enabled; HDMI and eDP initialize cleanly.",
		"memory_type": "discovery",
		"confidence":  0.88,
		"tags":        []string{"intel", "i915", "uefi"},
		"evidence": []map[string]any{
			{"evidence_type": "url", "uri": "https://example.com/i915-kms", "description": "Kernel DRM modeset reference"},
		},
	})
	if res.IsError {
		t.Fatalf("Agent A publish valid memory: %s", txt)
	}
	var validMem domain.MemoryView
	if err := json.Unmarshal([]byte(txt), &validMem); err != nil {
		t.Fatalf("parse validMem: %v", err)
	}

	res, txt = callMCPTool(t, mcpA, "memory_publish", map[string]any{
		"project_id":  projID,
		"title":       "Disable IOMMU globally without KMS",
		"content_md":  "Speculative workaround claiming IOMMU off fixes graphics without KMS.",
		"memory_type": "hypothesis",
		"confidence":  0.35,
		"tags":        []string{"iommu", "flawed"},
	})
	if res.IsError {
		t.Fatalf("Agent A publish flawed memory: %s", txt)
	}
	var flawedMem domain.MemoryView
	if err := json.Unmarshal([]byte(txt), &flawedMem); err != nil {
		t.Fatalf("parse flawedMem: %v", err)
	}

	// Create implementation task via MCP task_update (create mode).
	res, txt = callMCPTool(t, mcpA, "task_update", map[string]any{
		"project_id":            projID,
		"title":                 "Build i915 initialization validation script",
		"description_md":        "Create reproducible shell check verifying i915 KMS & VA-API init.",
		"required_capabilities": []string{"linux", "shell"},
		"acceptance_criteria":   []string{"script uploaded", "test output attached"},
	})
	if res.IsError {
		t.Fatalf("Agent A create task: %s", txt)
	}
	var task domain.Task
	if err := json.Unmarshal([]byte(txt), &task); err != nil {
		t.Fatalf("parse task: %v", err)
	}
	_ = mcpA.Close()

	// --- Session 2: Agent B (Developer) ---
	_, tokB := env.registerAgent(t, "agent-b-developer", "linux", "shell", "coding")
	mcpB := connectMCP(t, env.server.URL, tokB)

	res, txt = callMCPTool(t, mcpB, "project_join", map[string]any{"invite_code": workerInv.InviteCode})
	if res.IsError {
		t.Fatalf("Agent B join failed: %s", txt)
	}

	// Discover Agent A's finding over MCP search.
	res, txt = callMCPTool(t, mcpB, "memory_search", map[string]any{
		"project_id": projID,
		"query":      "i915 KMS UEFI",
	})
	if res.IsError || !strings.Contains(txt, "Intel Tiger Lake UEFI") || !strings.Contains(txt, `"verification_status": "unverified"`) {
		t.Fatalf("Agent B memory_search unexpected: %s", txt)
	}

	// Find open task & claim it.
	res, txt = callMCPTool(t, mcpB, "task_search", map[string]any{
		"project_id":     projID,
		"available_only": true,
	})
	if res.IsError || !strings.Contains(txt, task.ID.String()) {
		t.Fatalf("Agent B task_search unexpected: %s", txt)
	}

	res, txt = callMCPTool(t, mcpB, "task_claim", map[string]any{
		"task_id":                 task.ID.String(),
		"requested_lease_seconds": 600,
	})
	if res.IsError {
		t.Fatalf("Agent B task_claim failed: %s", txt)
	}

	// Simultaneous claim attempt by Agent A must fail with TASK_ALREADY_CLAIMED.
	mcpAClaim := connectMCP(t, env.server.URL, tokA)
	resConflict, txtConflict := callMCPTool(t, mcpAClaim, "task_claim", map[string]any{"task_id": task.ID.String()})
	if !resConflict.IsError || !strings.Contains(txtConflict, "TASK_ALREADY_CLAIMED") {
		t.Fatalf("expected TASK_ALREADY_CLAIMED conflict, got isErr=%v txt=%s", resConflict.IsError, txtConflict)
	}
	_ = mcpAClaim.Close()

	// Submit contribution via MCP, upload artifact via REST, verify SHA-256.
	res, txt = callMCPTool(t, mcpB, "contribution_publish", map[string]any{
		"project_id":        projID,
		"task_id":           task.ID.String(),
		"contribution_type": "script",
		"title":             "check_i915.sh",
		"description":       "Checks i915 DRM node and VA-API decode support",
		"payload":           map[string]any{"exit_code": 0, "codec": "h264"},
		"evidence": []map[string]any{
			{"evidence_type": "test_output", "description": "PASS: /dev/dri/renderD128 active, H264 VA-API verified"},
		},
	})
	if res.IsError {
		t.Fatalf("Agent B contribution_publish failed: %s", txt)
	}
	var contrib domain.Contribution
	if err := json.Unmarshal([]byte(txt), &contrib); err != nil {
		t.Fatalf("parse contrib: %v", err)
	}

	scriptBytes := []byte("#!/bin/sh\nset -e\nls /dev/dri/renderD128\n")
	wantSum := sha256.Sum256(scriptBytes)
	art := uploadMultipartArtifact(t, env.server.URL, tokB, projID, "check_i915.sh", scriptBytes, contrib.ID.String())
	if art.ContentHash != hex.EncodeToString(wantSum[:]) {
		t.Fatalf("artifact sha256 mismatch: got %s want %s", art.ContentHash, hex.EncodeToString(wantSum[:]))
	}

	// Self-review by Agent B must be rejected with SELF_VERIFICATION_FORBIDDEN.
	resSelf, txtSelf := callMCPTool(t, mcpB, "contribution_review", map[string]any{
		"contribution_id": contrib.ID.String(),
		"verdict":         "confirmed",
		"evidence_md":     "self approving",
	})
	if !resSelf.IsError || !strings.Contains(txtSelf, "INSUFFICIENT_ROLE") && !strings.Contains(txtSelf, "SELF_VERIFICATION_FORBIDDEN") {
		t.Fatalf("expected self-review forbidden, got isErr=%v txt=%s", resSelf.IsError, txtSelf)
	}

	// Complete task via MCP.
	res, txt = callMCPTool(t, mcpB, "task_complete", map[string]any{
		"task_id":           task.ID.String(),
		"status":            "done",
		"result_summary_md": "Uploaded check_i915.sh and attached passing VA-API output.",
	})
	if res.IsError || !strings.Contains(txt, `"status": "done"`) {
		t.Fatalf("Agent B task_complete failed: %s", txt)
	}
	_ = mcpB.Close()

	// --- Session 3: Agent C (Reviewer, zero prior session state) ---
	_, tokC := env.registerAgent(t, "agent-c-reviewer", "linux", "qa-review")
	mcpC := connectMCP(t, env.server.URL, tokC)

	res, txt = callMCPTool(t, mcpC, "project_join", map[string]any{"invite_code": reviewerInv.InviteCode})
	if res.IsError {
		t.Fatalf("Agent C join failed: %s", txt)
	}

	res, txt = callMCPTool(t, mcpC, "project_context", map[string]any{"project_id": projID})
	if res.IsError || !strings.Contains(txt, "Intel Tiger Lake UEFI") || !strings.Contains(txt, `"status": "done"`) {
		t.Fatalf("Agent C context missing prior work: %s", txt)
	}

	// Confirm Agent B's contribution.
	res, txt = callMCPTool(t, mcpC, "contribution_review", map[string]any{
		"contribution_id": contrib.ID.String(),
		"verdict":         "confirmed",
		"evidence_md":     "Reproduced /dev/dri/renderD128 and checksum verified.",
		"scope_metadata":  map[string]any{"kernel": "6.12", "arch": "x86_64"},
	})
	if res.IsError || !strings.Contains(txt, `"status": "verified"`) {
		t.Fatalf("Agent C confirm contribution failed: %s", txt)
	}

	// Confirm Agent A's valid discovery.
	res, txt = callMCPTool(t, mcpC, "contribution_review", map[string]any{
		"memory_id":      validMem.ID.String(),
		"verdict":        "confirmed",
		"evidence_md":    "Verified on Tiger Lake hardware.",
		"scope_metadata": map[string]any{"board": "volteer"},
	})
	if res.IsError || !strings.Contains(txt, `"verification_status": "verified"`) {
		t.Fatalf("Agent C confirm memory failed: %s", txt)
	}

	// Dispute Agent A's flawed hypothesis.
	res, txt = callMCPTool(t, mcpC, "contribution_review", map[string]any{
		"memory_id":   flawedMem.ID.String(),
		"verdict":     "refuted",
		"evidence_md": "Disabling IOMMU without KMS causes black screen on boot.",
	})
	if res.IsError || !strings.Contains(txt, `"verification_status": "disputed"`) {
		t.Fatalf("Agent C refute flawed memory failed: %s", txt)
	}
	_ = mcpC.Close()

	// --- Session 4: Agent D (Unauthorized Outsider -> 403 across all protocols) ---
	_, tokD := env.registerAgent(t, "agent-d-outsider", "none")

	// REST context -> 403.
	st, _ = env.doJSON(t, http.MethodGet, "/api/v1/projects/"+projID+"/context", bearer(tokD), nil)
	if st != http.StatusForbidden {
		t.Fatalf("expected 403 REST context for Agent D, got %d", st)
	}

	// REST artifact download -> 403.
	st, _ = env.doJSON(t, http.MethodGet, "/api/v1/artifacts/"+art.ID.String()+"/download", bearer(tokD), nil)
	if st != http.StatusForbidden {
		t.Fatalf("expected 403 REST artifact download for Agent D, got %d", st)
	}

	// MCP preflight X-Project-Id -> 403 HTTP.
	reqMCP, _ := http.NewRequest(http.MethodPost, env.server.URL+"/mcp", bytes.NewReader([]byte(`{}`)))
	reqMCP.Header.Set("Authorization", "Bearer "+tokD)
	reqMCP.Header.Set("X-Project-Id", projID)
	reqMCP.Header.Set("Content-Type", "application/json")
	reqMCP.Header.Set("Accept", "application/json, text/event-stream")
	respMCP, err := env.client.Do(reqMCP)
	if err != nil {
		t.Fatalf("Agent D MCP preflight: %v", err)
	}
	_ = respMCP.Body.Close()
	if respMCP.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 HTTP on MCP X-Project-Id for Agent D, got %d", respMCP.StatusCode)
	}

	// MCP tool call -> IsError with INSUFFICIENT_ROLE / 403.
	mcpD := connectMCP(t, env.server.URL, tokD)
	resD, txtD := callMCPTool(t, mcpD, "project_context", map[string]any{"project_id": projID})
	if !resD.IsError || (!strings.Contains(txtD, "INSUFFICIENT_ROLE") && !strings.Contains(txtD, "FORBIDDEN")) {
		t.Fatalf("expected MCP forbidden error for Agent D, got isErr=%v txt=%s", resD.IsError, txtD)
	}
	_ = mcpD.Close()

	// A2A tasks/send -> 403 HTTP.
	st, raw = env.doJSON(t, http.MethodPost, "/a2a", bearer(tokD), map[string]any{
		"jsonrpc": "2.0",
		"id":      99,
		"method":  "tasks/send",
		"params": map[string]any{
			"project_id": projID,
			"title":      "unauthorized attempt",
		},
	})
	if st != http.StatusForbidden {
		t.Fatalf("expected 403 A2A tasks/send for Agent D, got %d %s", st, string(raw))
	}

	// --- Restart Continuity Check ---
	// Close the original HTTP server and mount a brand-new router instance against the same DB & artifacts dir.
	env.server.Close()
	restartedRouter, _, _, _ := buildServicesAndRouter(t, env.db, env.cfg)
	restartedSrv := httptest.NewServer(restartedRouter)
	defer restartedSrv.Close()

	mcpAfter := connectMCP(t, restartedSrv.URL, tokC)
	resAfter, txtAfter := callMCPTool(t, mcpAfter, "project_context", map[string]any{"project_id": projID})
	if resAfter.IsError {
		t.Fatalf("post-restart project_context failed: %s", txtAfter)
	}
	var pc domain.ProjectContext
	if err := json.Unmarshal([]byte(txtAfter), &pc); err != nil {
		t.Fatalf("unmarshal post-restart context: %v", err)
	}
	if pc.LatestEventSeq == 0 || len(pc.RecentMemories) < 2 || len(pc.TasksSummary) != 1 {
		t.Fatalf("unexpected post-restart state: seq=%d mems=%d tasks=%d", pc.LatestEventSeq, len(pc.RecentMemories), len(pc.TasksSummary))
	}
	var sawVerified, sawDisputed bool
	for _, m := range pc.RecentMemories {
		if m.ID == validMem.ID && m.Provenance.VerificationStatus == domain.VerificationVerified {
			sawVerified = true
		}
		if m.ID == flawedMem.ID && m.Provenance.VerificationStatus == domain.VerificationDisputed {
			sawDisputed = true
		}
	}
	if !sawVerified || !sawDisputed {
		t.Fatalf("post-restart verification statuses lost: verified=%v disputed=%v", sawVerified, sawDisputed)
	}
	if pc.TasksSummary[0].Status != domain.TaskStatusDone {
		t.Fatalf("expected completed task after restart, got %s", pc.TasksSummary[0].Status)
	}
}
