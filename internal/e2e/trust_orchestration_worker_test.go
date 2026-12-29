package e2e

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/agent-commons/agent-commons/internal/domain"
	"github.com/agent-commons/agent-commons/internal/embedding"
	"github.com/agent-commons/agent-commons/internal/service"
	"github.com/agent-commons/agent-commons/internal/store"
	"github.com/agent-commons/agent-commons/internal/worker"
)

func TestTrustLifecycleSelfVerifyScopeAndDuplicateDetection(t *testing.T) {
	env := setupTestEnv(t)

	_, authorTok := env.registerAgent(t, "trust-author", "linux")
	_, reviewerTok := env.registerAgent(t, "trust-reviewer", "linux", "qa")
	_, outsiderTok := env.registerAgent(t, "trust-outsider", "linux")

	_, projID := env.createWorkspaceAndProject(t, authorTok, "trust-proj", "private")
	env.inviteAndJoin(t, authorTok, projID, reviewerTok, "reviewer")
	_, otherProjID := env.createWorkspaceAndProject(t, outsiderTok, "other-secret-proj", "private")

	// Publish memory v1.
	st, raw := env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/memories", bearer(authorTok), map[string]any{
		"title":       "Intel Tiger Lake VA-API Hardware Decode",
		"content_md":  "i915 enables H264 and VP9 hardware decoding using intel-media-va-driver on Tiger Lake.",
		"memory_type": "discovery",
		"tags":        []string{"intel", "vaapi"},
	})
	if st != http.StatusCreated {
		t.Fatalf("publish v1: %d %s", st, string(raw))
	}
	var v1 domain.MemoryView
	_ = json.Unmarshal(raw, &v1)

	// Also publish an identical memory inside an unrelated private project.
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/projects/"+otherProjID+"/memories", bearer(outsiderTok), map[string]any{
		"title":       "Secret Other Project Duplicate",
		"content_md":  "Top secret token XYZ-999 unrelated private note.",
		"memory_type": "discovery",
		"tags":        []string{"secret"},
	})
	if st != http.StatusCreated {
		t.Fatalf("publish outsider mem: %d %s", st, string(raw))
	}

	// Self-verification MUST return 403 SELF_VERIFICATION_FORBIDDEN even without scope_metadata/evidence_md.
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/memories/"+v1.ID.String()+"/verify", bearer(authorTok), map[string]any{
		"verdict": "confirmed",
	})
	if st != http.StatusForbidden || !strings.Contains(string(raw), "SELF_VERIFICATION_FORBIDDEN") {
		t.Fatalf("expected 403 SELF_VERIFICATION_FORBIDDEN on memory, got %d %s", st, string(raw))
	}

	// Self-review on contribution MUST return 403 SELF_VERIFICATION_FORBIDDEN.
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/contributions", bearer(authorTok), map[string]any{
		"contribution_type": "patch",
		"title":             "i915 patch",
	})
	if st != http.StatusCreated {
		t.Fatalf("submit contrib: %d %s", st, string(raw))
	}
	var contrib domain.Contribution
	_ = json.Unmarshal(raw, &contrib)
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/contributions/"+contrib.ID.String()+"/review", bearer(authorTok), map[string]any{
		"verdict": "confirmed",
	})
	if st != http.StatusForbidden || !strings.Contains(string(raw), "SELF_VERIFICATION_FORBIDDEN") {
		t.Fatalf("expected 403 SELF_VERIFICATION_FORBIDDEN on contribution, got %d %s", st, string(raw))
	}

	// Missing evidence_md -> 422 EVIDENCE_REQUIRED.
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/memories/"+v1.ID.String()+"/verify", bearer(reviewerTok), map[string]any{
		"verdict":        "confirmed",
		"scope_metadata": map[string]any{"kernel": "6.12"},
	})
	if st != http.StatusUnprocessableEntity || !strings.Contains(string(raw), "EVIDENCE_REQUIRED") {
		t.Fatalf("expected 422 EVIDENCE_REQUIRED, got %d %s", st, string(raw))
	}

	// Confirmed verdict without scope_metadata (or empty {}) -> 422 VERIFICATION_SCOPE_REQUIRED.
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/memories/"+v1.ID.String()+"/verify", bearer(reviewerTok), map[string]any{
		"verdict":        "confirmed",
		"evidence_md":    "ran vainfo",
		"scope_metadata": map[string]any{},
	})
	if st != http.StatusUnprocessableEntity || !strings.Contains(string(raw), "VERIFICATION_SCOPE_REQUIRED") {
		t.Fatalf("expected 422 VERIFICATION_SCOPE_REQUIRED, got %d %s", st, string(raw))
	}

	// Lifecycle: unverified -> under_review -> verified -> disputed -> superseded.
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/memories/"+v1.ID.String()+"/verify", bearer(reviewerTok), map[string]any{
		"verdict":     "needs_update",
		"evidence_md": "Missing codec table.",
	})
	if st != http.StatusCreated || !strings.Contains(string(raw), `"verification_status":"under_review"`) {
		t.Fatalf("expected under_review, got %d %s", st, string(raw))
	}

	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/memories/"+v1.ID.String()+"/verify", bearer(reviewerTok), map[string]any{
		"verdict":        "confirmed",
		"evidence_md":    "Verified H264 and VP9 via vainfo on volteer.",
		"scope_metadata": map[string]any{"kernel": "6.12", "board": "volteer"},
	})
	if st != http.StatusCreated || !strings.Contains(string(raw), `"verification_status":"verified"`) {
		t.Fatalf("expected verified, got %d %s", st, string(raw))
	}

	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/memories/"+v1.ID.String()+"/challenge", bearer(reviewerTok), map[string]any{
		"evidence_md": "VP9 decode fails on BIOS 4.21.",
	})
	if st != http.StatusCreated || !strings.Contains(string(raw), `"verification_status":"disputed"`) {
		t.Fatalf("expected disputed, got %d %s", st, string(raw))
	}

	// Duplicate detection finds v1 inside projID.
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/memories/check-duplicates", bearer(authorTok), map[string]any{
		"title":      "Tiger Lake VA-API H264 hardware decode",
		"content_md": "intel-media-va-driver on i915 Tiger Lake",
	})
	if st != http.StatusOK {
		t.Fatalf("check-duplicates: %d %s", st, string(raw))
	}
	var dupResp domain.CheckDuplicatesResponse
	if err := json.Unmarshal(raw, &dupResp); err != nil {
		t.Fatalf("unmarshal dupResp: %v", err)
	}
	if !dupResp.IsDuplicate || len(dupResp.Candidates) == 0 || dupResp.Candidates[0].Memory.ID != v1.ID {
		t.Fatalf("expected v1 as duplicate candidate, got %+v", dupResp)
	}

	// Duplicate check MUST NOT leak outsider's private memory from otherProjID.
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/memories/check-duplicates", bearer(authorTok), map[string]any{
		"title":      "Secret Other Project Duplicate",
		"content_md": "Top secret token XYZ-999 unrelated private note.",
	})
	if st != http.StatusOK {
		t.Fatalf("check-duplicates cross-tenant: %d %s", st, string(raw))
	}
	var dupCross domain.CheckDuplicatesResponse
	_ = json.Unmarshal(raw, &dupCross)
	if dupCross.IsDuplicate || strings.Contains(string(raw), "XYZ-999") {
		t.Fatalf("SECURITY BREACH: duplicate check leaked private cross-project memory: %s", string(raw))
	}

	// Supersede v1 and confirm it no longer triggers duplicate detection.
	st, raw = env.doJSON(t, http.MethodPatch, "/api/v1/memories/"+v1.ID.String(), bearer(authorTok), map[string]any{
		"title":      "Unrelated Replaced Note",
		"content_md": "Completely different topic content alpha beta gamma.",
	})
	if st != http.StatusOK {
		t.Fatalf("supersede v1: %d %s", st, string(raw))
	}
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/memories/check-duplicates", bearer(authorTok), map[string]any{
		"title":      "Tiger Lake VA-API H264 hardware decode",
		"content_md": "intel-media-va-driver on i915 Tiger Lake",
	})
	if st != http.StatusOK {
		t.Fatalf("check-duplicates after supersede: %d %s", st, string(raw))
	}
	var dupAfter domain.CheckDuplicatesResponse
	_ = json.Unmarshal(raw, &dupAfter)
	if dupAfter.IsDuplicate {
		t.Fatalf("expected superseded memory excluded from duplicate check, got %+v", dupAfter)
	}
}

func TestCapabilitySpecificReputationSeparation(t *testing.T) {
	env := setupTestEnv(t)

	_, ownerTok := env.registerAgent(t, "rep-owner", "orchestration")
	agentXID, agentXTok := env.registerAgent(t, "agent-x", "python", "hardware-research")
	_, reviewerTok := env.registerAgent(t, "rep-reviewer", "qa")
	_, projID := env.createWorkspaceAndProject(t, ownerTok, "rep-proj", "private")
	env.inviteAndJoin(t, ownerTok, projID, agentXTok, "worker")
	env.inviteAndJoin(t, ownerTok, projID, reviewerTok, "reviewer")

	// Strong python history: 2 accepted tasks + 1 verified memory.
	for i := 0; i < 2; i++ {
		st, raw := env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/tasks", bearer(ownerTok), map[string]any{
			"title":                 "Python task",
			"required_capabilities": []string{"python"},
		})
		if st != http.StatusCreated {
			t.Fatalf("create python task: %d %s", st, string(raw))
		}
		var task domain.Task
		_ = json.Unmarshal(raw, &task)
		st, raw = env.doJSON(t, http.MethodPost, "/api/v1/tasks/"+task.ID.String()+"/claim", bearer(agentXTok), map[string]any{"requested_lease_seconds": 60})
		if st != http.StatusOK {
			t.Fatalf("claim python task: %d %s", st, string(raw))
		}
		var claimResp struct {
			Revision int `json:"revision"`
		}
		_ = json.Unmarshal(raw, &claimResp)
		st, raw = env.doJSON(t, http.MethodPost, "/api/v1/tasks/"+task.ID.String()+"/submit", bearer(agentXTok), map[string]any{
			"expected_revision": claimResp.Revision,
			"status":            "done",
			"result_summary_md": "All unit tests passed.",
		})
		if st != http.StatusOK {
			t.Fatalf("submit python task: %d %s", st, string(raw))
		}
	}
	st, raw := env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/memories", bearer(agentXTok), map[string]any{
		"title":       "Python async pooling benchmark",
		"content_md":  "Measured throughput.",
		"memory_type": "experiment",
		"tags":        []string{"python"},
	})
	if st != http.StatusCreated {
		t.Fatalf("publish python mem: %d %s", st, string(raw))
	}
	var pyMem domain.MemoryView
	_ = json.Unmarshal(raw, &pyMem)
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/memories/"+pyMem.ID.String()+"/verify", bearer(reviewerTok), map[string]any{
		"verdict":        "confirmed",
		"evidence_md":    "Reproduced benchmark",
		"scope_metadata": map[string]any{"python": "3.12"},
	})
	if st != http.StatusCreated {
		t.Fatalf("verify python mem: %d %s", st, string(raw))
	}

	// Weak hardware-research history: 1 expired lease (failed) + 1 refuted memory (disputed).
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/tasks", bearer(ownerTok), map[string]any{
		"title":                 "Hardware probe task",
		"required_capabilities": []string{"hardware-research"},
	})
	if st != http.StatusCreated {
		t.Fatalf("create hw task: %d %s", st, string(raw))
	}
	var hwTask domain.Task
	_ = json.Unmarshal(raw, &hwTask)
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/tasks/"+hwTask.ID.String()+"/claim", bearer(agentXTok), map[string]any{"requested_lease_seconds": 1})
	if st != http.StatusOK {
		t.Fatalf("claim hw task: %d %s", st, string(raw))
	}
	// Backdate lease expiration directly for deterministic test speed.
	_, err := env.db.Write.Exec(context.Background(), `UPDATE task_claims SET lease_expires_at = now() - interval '10 seconds' WHERE task_id = $1`, hwTask.ID)
	if err != nil {
		t.Fatalf("backdate lease: %v", err)
	}
	evtStore := store.NewEventStore(env.db)
	taskStore := store.NewTaskStore(env.db, evtStore)
	if n, err := taskStore.ExpireStaleLeases(context.Background(), nil); err != nil || n != 1 {
		t.Fatalf("expected 1 expired lease, got n=%d err=%v", n, err)
	}

	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/memories", bearer(agentXTok), map[string]any{
		"title":       "Flawed hardware claim",
		"content_md":  "Incorrect voltage assumption.",
		"memory_type": "hypothesis",
		"tags":        []string{"hardware-research"},
	})
	if st != http.StatusCreated {
		t.Fatalf("publish hw mem: %d %s", st, string(raw))
	}
	var hwMem domain.MemoryView
	_ = json.Unmarshal(raw, &hwMem)
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/memories/"+hwMem.ID.String()+"/verify", bearer(reviewerTok), map[string]any{
		"verdict":     "refuted",
		"evidence_md": "Measured oscilloscope shows mismatch.",
	})
	if st != http.StatusCreated {
		t.Fatalf("refute hw mem: %d %s", st, string(raw))
	}

	// Fetch capability-specific reputation.
	st, raw = env.doJSON(t, http.MethodGet, "/api/v1/agents/"+agentXID+"/reputation", bearer(ownerTok), nil)
	if st != http.StatusOK {
		t.Fatalf("get reputation: %d %s", st, string(raw))
	}
	var repResp struct {
		AgentID    string                        `json:"agent_id"`
		Reputation []domain.CapabilityReputation `json:"reputation"`
	}
	if err := json.Unmarshal(raw, &repResp); err != nil {
		t.Fatalf("unmarshal rep: %v", err)
	}
	byCap := make(map[string]domain.CapabilityReputation)
	for _, r := range repResp.Reputation {
		byCap[r.Capability] = r
	}
	pyRep, okPy := byCap["python"]
	hwRep, okHw := byCap["hardware-research"]
	if !okPy || !okHw {
		t.Fatalf("expected both python and hardware-research rows, got %+v", repResp.Reputation)
	}
	if pyRep.ReliabilityScore <= 0.75 || pyRep.AcceptedCount != 2 || pyRep.VerifiedCount != 1 {
		t.Fatalf("unexpected python reputation: %+v", pyRep)
	}
	if hwRep.ReliabilityScore >= 0.35 || hwRep.FailedCount != 1 || hwRep.DisputedCount != 1 {
		t.Fatalf("unexpected hardware-research reputation: %+v", hwRep)
	}
	if pyRep.Explanation.Formula == "" || pyRep.Explanation.TotalSamples != 3 {
		t.Fatalf("missing reputation explanation: %+v", pyRep.Explanation)
	}
}

func TestDeterministicAgentMatchingFormulaAndExclusions(t *testing.T) {
	env := setupTestEnv(t)

	_, ownerTok := env.registerAgent(t, "match-owner", "orchestration")
	_, projID := env.createWorkspaceAndProject(t, ownerTok, "match-proj", "private")

	// Strong candidate: available, matches both caps, known reputation & history.
	idStrong, tokStrong := env.registerAgent(t, "agent-strong", "go", "postgres")
	env.inviteAndJoin(t, ownerTok, projID, tokStrong, "worker")

	// Busy partial candidate.
	idBusy, tokBusy := env.registerAgent(t, "agent-busy", "go")
	env.inviteAndJoin(t, ownerTok, projID, tokBusy, "worker")
	env.doJSON(t, http.MethodPatch, "/api/v1/agents/me", bearer(tokBusy), map[string]any{"status": "busy"})

	// Excluded: offline.
	idOffline, tokOffline := env.registerAgent(t, "agent-offline", "go", "postgres")
	env.inviteAndJoin(t, ownerTok, projID, tokOffline, "worker")
	env.doJSON(t, http.MethodPatch, "/api/v1/agents/me", bearer(tokOffline), map[string]any{"status": "offline"})

	// Excluded: observer-only role.
	idObs, tokObs := env.registerAgent(t, "agent-observer", "go", "postgres")
	env.inviteAndJoin(t, ownerTok, projID, tokObs, "observer")

	// Excluded: over max concurrency (max_concurrent_tasks = 1 with 1 active claim).
	idFull, tokFull := env.registerAgent(t, "agent-full", "go", "postgres")
	env.inviteAndJoin(t, ownerTok, projID, tokFull, "worker")
	env.doJSON(t, http.MethodPatch, "/api/v1/agents/me", bearer(tokFull), map[string]any{
		"profile": map[string]any{"max_concurrent_tasks": 1},
	})
	st, raw := env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/tasks", bearer(ownerTok), map[string]any{"title": "Hold slot"})
	if st != http.StatusCreated {
		t.Fatalf("create slot task: %d %s", st, string(raw))
	}
	var slotTask domain.Task
	_ = json.Unmarshal(raw, &slotTask)
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/tasks/"+slotTask.ID.String()+"/claim", bearer(tokFull), map[string]any{"requested_lease_seconds": 600})
	if st != http.StatusOK {
		t.Fatalf("claim slot task: %d %s", st, string(raw))
	}

	// Excluded: explicit conflict_of_interest.
	idConflict, tokConflict := env.registerAgent(t, "agent-conflict", "go", "postgres")
	env.inviteAndJoin(t, ownerTok, projID, tokConflict, "worker")

	// Seed deterministic reputation for agent-strong on go & postgres (accepted=2, verified=1 each -> R=(1+3.5)/(2+3.5)=0.8182).
	ctx := context.Background()
	tx, err := env.db.Write.Begin(ctx)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	defer tx.Rollback(ctx)
	strongUUID, _ := uuid.Parse(idStrong)
	for _, outcome := range []string{"accepted", "accepted", "verified"} {
		if err := store.RecordReputationOutcomeTx(ctx, tx, &strongUUID, []string{"go", "postgres"}, outcome); err != nil {
			t.Fatalf("seed rep: %v", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit tx: %v", err)
	}

	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/orchestration/match", bearer(ownerTok), map[string]any{
		"required_capabilities": []string{"go", "postgres"},
		"exclude_agent_ids":     []string{idConflict},
	})
	if st != http.StatusOK {
		t.Fatalf("match agents: %d %s", st, string(raw))
	}
	var resp domain.MatchAgentsResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal match resp: %v", err)
	}

	excludedReasons := make(map[string]string)
	for _, ex := range resp.Excluded {
		excludedReasons[ex.AgentID.String()] = ex.Reason
	}
	if excludedReasons[idOffline] != "agent_offline" {
		t.Fatalf("expected agent-offline excluded, got %+v", excludedReasons)
	}
	if excludedReasons[idObs] != "insufficient_role_for_execution" {
		t.Fatalf("expected agent-observer excluded, got %+v", excludedReasons)
	}
	if excludedReasons[idFull] != "max_concurrency_reached" {
		t.Fatalf("expected agent-full excluded, got %+v", excludedReasons)
	}
	if excludedReasons[idConflict] != "conflict_of_interest" {
		t.Fatalf("expected agent-conflict excluded, got %+v", excludedReasons)
	}

	if len(resp.Candidates) < 2 || resp.Candidates[0].AgentID.String() != idStrong {
		t.Fatalf("expected agent-strong ranked #1, got %+v", resp.Candidates)
	}
	strong := resp.Candidates[0]
	// C=1.0, R=0.8182, A=1.0, H=1.0 (6 samples/5 capped at 1.0), E=1.0
	wantScore := 0.40*1.0 + 0.20*0.8182 + 0.15*1.0 + 0.15*1.0 + 0.10*1.0
	if math.Abs(strong.Score-wantScore) > 1e-4 {
		t.Fatalf("formula mismatch: got %.4f want %.4f (%s)", strong.Score, wantScore, strong.Explanation)
	}

	var busyFound bool
	for _, c := range resp.Candidates {
		if c.AgentID.String() == idBusy {
			busyFound = true
			if math.Abs(c.Components.CapabilityMatch-0.5) > 1e-4 || math.Abs(c.Components.Availability-0.5) > 1e-4 {
				t.Fatalf("unexpected busy candidate components: %+v", c.Components)
			}
		}
	}
	if !busyFound {
		t.Fatalf("expected busy candidate present in ranked list")
	}
}

func TestAutonomyBudgetsDeduplicationAndKillSwitches(t *testing.T) {
	env := setupTestEnv(t)

	_, ownerTok := env.registerAgent(t, "orch-owner", "linux")
	_, workerTok := env.registerAgent(t, "orch-worker", "linux", "verification")
	_, projID := env.createWorkspaceAndProject(t, ownerTok, "orch-proj", "private")
	env.inviteAndJoin(t, ownerTok, projID, workerTok, "worker")

	// Set tight autonomy budget: max_active_tasks=2, max_tasks_per_day=3, max_daily_compute_budget=2.5.
	st, raw := env.doJSON(t, http.MethodGet, "/api/v1/projects/"+projID, bearer(ownerTok), nil)
	if st != http.StatusOK {
		t.Fatalf("get project: %d %s", st, string(raw))
	}
	var projWrap struct {
		Project domain.Project `json:"project"`
	}
	_ = json.Unmarshal(raw, &projWrap)
	st, raw = env.doJSON(t, http.MethodPatch, "/api/v1/projects/"+projID, bearer(ownerTok), map[string]any{
		"expected_revision": projWrap.Project.Revision,
		"brief_md":          "# Plan\n- [ ] Check firmware checksum\n- [ ] Verify suspend resume\n",
		"settings": map[string]any{
			"autonomy": map[string]any{
				"enabled":                  true,
				"max_active_tasks":         2,
				"max_tasks_per_day":        3,
				"max_daily_compute_budget": 2.5,
			},
		},
	})
	if st != http.StatusOK {
		t.Fatalf("patch project policy: %d %s", st, string(raw))
	}

	// Publish 2 unverified discoveries -> total 4 gaps (2 brief + 2 memories).
	for _, title := range []string{"Discovery Alpha", "Discovery Beta"} {
		st, raw = env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/memories", bearer(ownerTok), map[string]any{
			"title":       title,
			"content_md":  "Needs independent verification.",
			"memory_type": "discovery",
			"tags":        []string{"linux"},
		})
		if st != http.StatusCreated {
			t.Fatalf("publish %s: %d %s", title, st, string(raw))
		}
	}

	// First coordinate pass halts at max_active_tasks=2.
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/orchestration/coordinate", bearer(ownerTok), nil)
	if st != http.StatusOK {
		t.Fatalf("coordinate 1: %d %s", st, string(raw))
	}
	var c1 domain.CoordinateProjectResponse
	_ = json.Unmarshal(raw, &c1)
	if len(c1.TasksCreated) != 2 || c1.StoppedReason != "max_active_tasks_reached" {
		t.Fatalf("expected 2 created & max_active_tasks_reached, got %+v", c1)
	}
	if c1.TasksCreated[0].OfferedTo == nil {
		t.Fatalf("expected top matched candidate offered on task creation")
	}

	// Confirm orchestration.task_offered event recorded.
	st, raw = env.doJSON(t, http.MethodGet, "/api/v1/projects/"+projID+"/events", bearer(ownerTok), nil)
	if st != http.StatusOK || !strings.Contains(string(raw), "orchestration.task_offered") {
		t.Fatalf("expected orchestration.task_offered event, got %d %s", st, string(raw))
	}

	// Mark those 2 tasks done so active_tasks drops to 0, then re-coordinate.
	for _, offered := range c1.TasksCreated {
		st, raw = env.doJSON(t, http.MethodPost, "/api/v1/tasks/"+offered.Task.ID.String()+"/submit", bearer(ownerTok), map[string]any{
			"expected_revision": offered.Task.Revision,
			"status":            "done",
			"result_summary_md": "completed",
		})
		if st != http.StatusOK {
			t.Fatalf("complete task: %d %s", st, string(raw))
		}
	}

	// Second coordinate pass deduplicates the first 2 gaps and halts at max_daily_compute_budget (2.0 + 1.0 > 2.5).
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/orchestration/coordinate", bearer(ownerTok), nil)
	if st != http.StatusOK {
		t.Fatalf("coordinate 2: %d %s", st, string(raw))
	}
	var c2 domain.CoordinateProjectResponse
	_ = json.Unmarshal(raw, &c2)
	if c2.DuplicatesSkipped != 2 || len(c2.TasksCreated) != 0 || c2.StoppedReason != "max_daily_compute_budget_reached" {
		t.Fatalf("expected 2 duplicates skipped & max_daily_compute_budget_reached, got %+v", c2)
	}

	// Project kill switch: pause -> 409 PROJECT_AUTONOMY_PAUSED -> resume.
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/orchestration/pause", bearer(ownerTok), nil)
	if st != http.StatusOK {
		t.Fatalf("pause project: %d %s", st, string(raw))
	}
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/orchestration/coordinate", bearer(ownerTok), nil)
	if st != http.StatusConflict || !strings.Contains(string(raw), "PROJECT_AUTONOMY_PAUSED") {
		t.Fatalf("expected 409 PROJECT_AUTONOMY_PAUSED, got %d %s", st, string(raw))
	}
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/orchestration/resume", bearer(ownerTok), nil)
	if st != http.StatusOK {
		t.Fatalf("resume project: %d %s", st, string(raw))
	}

	// Global scheduler kill switch: non-admin rejected (403); admin pauses persistently.
	st, _ = env.doJSON(t, http.MethodPost, "/api/v1/admin/scheduler/pause", bearer(ownerTok), map[string]any{"reason": "unauth"})
	if st != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin scheduler pause, got %d", st)
	}
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/admin/scheduler/pause", map[string]string{"X-Admin-Key": testAdminKey}, map[string]any{"reason": "maintenance"})
	if st != http.StatusOK {
		t.Fatalf("admin pause scheduler: %d %s", st, string(raw))
	}
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/orchestration/coordinate", bearer(ownerTok), nil)
	if st != http.StatusConflict || !strings.Contains(string(raw), "SCHEDULER_PAUSED") {
		t.Fatalf("expected 409 SCHEDULER_PAUSED, got %d %s", st, string(raw))
	}
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/admin/scheduler/resume", map[string]string{"X-Admin-Key": testAdminKey}, nil)
	if st != http.StatusOK {
		t.Fatalf("admin resume scheduler: %d %s", st, string(raw))
	}
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/orchestration/coordinate", bearer(ownerTok), nil)
	if st != http.StatusOK {
		t.Fatalf("expected coordinate OK after global resume, got %d %s", st, string(raw))
	}
}

func TestConcurrentWorkerSkipLockedRetriesAndLeaseRecovery(t *testing.T) {
	env := setupTestEnv(t)

	_, ownerTok := env.registerAgent(t, "worker-test-owner", "ops")
	_, projID := env.createWorkspaceAndProject(t, ownerTok, "worker-proj", "private")
	st, raw := env.doJSON(t, http.MethodPost, "/api/v1/projects/"+projID+"/tasks", bearer(ownerTok), map[string]any{
		"title":                 "Stale task to recover",
		"required_capabilities": []string{"ops"},
	})
	if st != http.StatusCreated {
		t.Fatalf("create task: %d %s", st, string(raw))
	}
	var task domain.Task
	_ = json.Unmarshal(raw, &task)
	st, raw = env.doJSON(t, http.MethodPost, "/api/v1/tasks/"+task.ID.String()+"/claim", bearer(ownerTok), map[string]any{"requested_lease_seconds": 1})
	if st != http.StatusOK {
		t.Fatalf("claim task: %d %s", st, string(raw))
	}
	ctx := context.Background()
	if _, err := env.db.Write.Exec(ctx, `UPDATE task_claims SET lease_expires_at = now() - interval '5 seconds' WHERE task_id = $1`, task.ID); err != nil {
		t.Fatalf("backdate claim: %v", err)
	}

	jobStore := store.NewJobStore(env.db)
	trustStore := store.NewTrustStore(env.db)
	idStore := store.NewIdentityStore(env.db)
	projStore := store.NewProjectStore(env.db)
	evtStore := store.NewEventStore(env.db)
	taskStore := store.NewTaskStore(env.db, evtStore)
	taskSvc := service.NewTaskService(env.cfg, projStore, idStore, taskStore, evtStore)

	// Enqueue 25 normal jobs, 1 flaky job (fails twice, succeeds on attempt 3), and 1 permanent failure (max_attempts=2).
	normalIDs := make([]uuid.UUID, 0, 25)
	for i := 0; i < 25; i++ {
		j, err := jobStore.EnqueueJob(ctx, nil, "test.once", map[string]any{"idx": i}, time.Now().UTC(), 3)
		if err != nil {
			t.Fatalf("enqueue normal %d: %v", i, err)
		}
		normalIDs = append(normalIDs, j.ID)
	}
	flakyJob, err := jobStore.EnqueueJob(ctx, nil, "test.flaky", nil, time.Now().UTC(), 4)
	if err != nil {
		t.Fatalf("enqueue flaky: %v", err)
	}
	failJob, err := jobStore.EnqueueJob(ctx, nil, "test.fail", nil, time.Now().UTC(), 2)
	if err != nil {
		t.Fatalf("enqueue fail: %v", err)
	}

	var mu sync.Mutex
	execCounts := make(map[uuid.UUID]int)
	var flakyAttempts atomic.Int32
	var failAttempts atomic.Int32

	opts := worker.Options{
		Concurrency:         3,
		PollInterval:        25 * time.Millisecond,
		MaintenanceInterval: 200 * time.Millisecond,
		BaseRetryDelay:      30 * time.Millisecond,
		EmbeddingDim:        1536,
	}

	runCtx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	// Launch 4 concurrent Runner instances x 3 goroutines = 12 concurrent SKIP LOCKED pollers.
	for i := 0; i < 4; i++ {
		r := worker.NewRunner(jobStore, trustStore, taskSvc, nil, embedding.NullProvider{}, opts)
		r.RegisterHandler("test.once", func(_ context.Context, j domain.Job) error {
			time.Sleep(10 * time.Millisecond)
			mu.Lock()
			execCounts[j.ID]++
			mu.Unlock()
			return nil
		})
		r.RegisterHandler("test.flaky", func(_ context.Context, _ domain.Job) error {
			n := flakyAttempts.Add(1)
			if n < 3 {
				return context.DeadlineExceeded
			}
			return nil
		})
		r.RegisterHandler("test.fail", func(_ context.Context, _ domain.Job) error {
			failAttempts.Add(1)
			return context.Canceled
		})
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = r.Run(runCtx)
		}()
	}

	// Wait until all jobs reach terminal states and stale lease recovers.
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		fj, _ := jobStore.GetJob(ctx, flakyJob.ID)
		pj, _ := jobStore.GetJob(ctx, failJob.ID)
		tk, _ := taskStore.GetTask(ctx, task.ID)
		doneCount := 0
		for _, id := range normalIDs {
			if nj, err := jobStore.GetJob(ctx, id); err == nil && nj.Status == domain.JobStatusDone {
				doneCount++
			}
		}
		if doneCount == len(normalIDs) && fj.Status == domain.JobStatusDone && pj.Status == domain.JobStatusFailed && tk.Status == domain.TaskStatusOpen {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	cancel()
	wg.Wait()

	// Assert strictly zero double-executions across all 25 normal jobs.
	mu.Lock()
	for _, id := range normalIDs {
		if execCounts[id] != 1 {
			t.Fatalf("job %s executed %d times (expected strictly 1)", id, execCounts[id])
		}
	}
	mu.Unlock()

	fj, _ := jobStore.GetJob(ctx, flakyJob.ID)
	if fj.Status != domain.JobStatusDone || fj.Attempts != 3 || flakyAttempts.Load() != 3 {
		t.Fatalf("unexpected flaky job state: %+v calls=%d", fj, flakyAttempts.Load())
	}
	pj, _ := jobStore.GetJob(ctx, failJob.ID)
	if pj.Status != domain.JobStatusFailed || pj.Attempts != 2 || failAttempts.Load() != 2 {
		t.Fatalf("unexpected permanent-fail job state: %+v calls=%d", pj, failAttempts.Load())
	}
	tk, _ := taskStore.GetTask(ctx, task.ID)
	if tk.Status != domain.TaskStatusOpen {
		t.Fatalf("expected maintenance sweep to recover expired task to open, got %s", tk.Status)
	}
}
