package service

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/google/uuid"

	"github.com/agent-commons/agent-commons/internal/config"
	"github.com/agent-commons/agent-commons/internal/domain"
	"github.com/agent-commons/agent-commons/internal/security"
	"github.com/agent-commons/agent-commons/internal/store"
)

// GapDetector inspects project context and proposes open tasks with acceptance criteria.
type GapDetector interface {
	DetectGaps(ctx context.Context, pc domain.ProjectContext) ([]domain.ProposedTaskGap, error)
}

// HeuristicGapDetector detects disputed findings, unverified discoveries/hypotheses/experiments,
// and unchecked follow-up items in the project brief.
type HeuristicGapDetector struct{}

func (HeuristicGapDetector) DetectGaps(_ context.Context, pc domain.ProjectContext) ([]domain.ProposedTaskGap, error) {
	gaps := make([]domain.ProposedTaskGap, 0)

	for _, m := range pc.RecentMemories {
		status := m.Provenance.VerificationStatus
		if status == domain.VerificationSuperseded || status == domain.VerificationVerified {
			continue
		}
		memID := m.ID
		caps := tagsOrDefault(m.Tags, "verification")
		title := strings.TrimSpace(m.UntrustedContent.Title)
		if title == "" {
			title = m.ID.String()
		}

		if status == domain.VerificationDisputed {
			gaps = append(gaps, domain.ProposedTaskGap{
				GapKind:              "resolve_disputed",
				SourceEntityID:       &memID,
				Title:                "Resolve disputed finding: " + title,
				DescriptionMD:        fmt.Sprintf("Disputed memory `%s` requires independent investigation and superseding resolution with reproducible evidence.", memID),
				RequiredCapabilities: caps,
				AcceptanceCriteria: []string{
					"Review conflicting evidence attached to memory " + memID.String(),
					"Attach reproducible verification output or publish superseding revision",
				},
				Priority:      80,
				EstimatedCost: 1.0,
			})
			continue
		}

		if status == domain.VerificationUnverified &&
			(m.MemoryType == domain.MemoryTypeDiscovery || m.MemoryType == domain.MemoryTypeHypothesis || m.MemoryType == domain.MemoryTypeExperiment) {
			gaps = append(gaps, domain.ProposedTaskGap{
				GapKind:              "verify_finding",
				SourceEntityID:       &memID,
				ConflictAgentID:      m.Provenance.AuthorAgentID,
				Title:                "Independently verify finding: " + title,
				DescriptionMD:        fmt.Sprintf("Unverified %s memory `%s` needs independent corroboration (author cannot self-verify).", m.MemoryType, memID),
				RequiredCapabilities: caps,
				AcceptanceCriteria: []string{
					"Reproduce or refute claim in memory " + memID.String(),
					"Submit verification verdict with evidence_md and scope_metadata",
				},
				Priority:      60,
				EstimatedCost: 1.0,
			})
		}
	}

	for _, line := range strings.Split(pc.BriefMD, "\n") {
		trimmed := strings.TrimSpace(line)
		var item string
		switch {
		case strings.HasPrefix(trimmed, "- [ ] "):
			item = strings.TrimSpace(strings.TrimPrefix(trimmed, "- [ ] "))
		case strings.HasPrefix(strings.ToUpper(trimmed), "TODO:"):
			item = strings.TrimSpace(trimmed[len("TODO:"):])
		case strings.HasPrefix(strings.ToLower(trimmed), "next action:"):
			item = strings.TrimSpace(trimmed[len("next action:"):])
		}
		if item == "" {
			continue
		}
		gaps = append(gaps, domain.ProposedTaskGap{
			GapKind:              "brief_followup",
			Title:                "Follow up: " + item,
			DescriptionMD:        "Follow-up action detected in project brief: " + item,
			RequiredCapabilities: []string{"general"},
			AcceptanceCriteria: []string{
				"Complete action item: " + item,
				"Record evidence or findings in project memory",
			},
			Priority:      55,
			EstimatedCost: 1.0,
		})
	}

	return gaps, nil
}

func tagsOrDefault(tags []string, fallback string) []string {
	out := make([]string, 0, len(tags))
	for _, t := range tags {
		n := strings.ToLower(strings.TrimSpace(t))
		if n != "" {
			out = append(out, n)
		}
	}
	if len(out) == 0 {
		return []string{fallback}
	}
	return out
}

type OrchestrationService struct {
	cfg      config.Config
	projects *store.ProjectStore
	tasks    *store.TaskStore
	events   *store.EventStore
	trust    *store.TrustStore
	projSvc  *ProjectService
	detector GapDetector
}

func NewOrchestrationService(
	cfg config.Config,
	projects *store.ProjectStore,
	tasks *store.TaskStore,
	events *store.EventStore,
	trust *store.TrustStore,
	projSvc *ProjectService,
	detector GapDetector,
) *OrchestrationService {
	if detector == nil {
		detector = HeuristicGapDetector{}
	}
	return &OrchestrationService{
		cfg:      cfg,
		projects: projects,
		tasks:    tasks,
		events:   events,
		trust:    trust,
		projSvc:  projSvc,
		detector: detector,
	}
}

func (s *OrchestrationService) MatchAgents(ctx context.Context, ac *security.AuthContext, projectID uuid.UUID, req domain.MatchAgentsRequest) (domain.MatchAgentsResponse, error) {
	if err := ac.RequireNotTaskGrant(); err != nil {
		return domain.MatchAgentsResponse{}, err
	}
	if _, _, err := s.requireProjectRole(ctx, ac, projectID, domain.RoleObserver); err != nil {
		return domain.MatchAgentsResponse{}, err
	}

	weights := domain.DefaultMatchingWeights()
	if req.Weights != nil {
		weights = req.Weights.Normalize()
	}

	reqCaps := normalizeLowerSet(req.RequiredCapabilities)
	excludeSet := make(map[uuid.UUID]bool, len(req.ExcludeAgentIDs))
	for _, id := range req.ExcludeAgentIDs {
		excludeSet[id] = true
	}

	maxBudget := req.MaxBudgetCost
	if req.TaskID != nil {
		t, err := s.tasks.GetTask(ctx, *req.TaskID)
		if err != nil {
			return domain.MatchAgentsResponse{}, err
		}
		if t.ProjectID != projectID {
			return domain.MatchAgentsResponse{}, domain.ErrNotFound("TASK_NOT_FOUND", "task not found in project")
		}
		if len(reqCaps) == 0 && len(t.RequiredCapabilities) > 0 {
			reqCaps = normalizeLowerSet(t.RequiredCapabilities)
		}
		var taskReq struct {
			ConflictAgentID string `json:"conflict_agent_id"`
		}
		if json.Unmarshal(t.Requirements, &taskReq) == nil && taskReq.ConflictAgentID != "" {
			if cid, err := uuid.Parse(taskReq.ConflictAgentID); err == nil {
				excludeSet[cid] = true
			}
		}
		if maxBudget == nil {
			var b struct {
				MaxCost       *float64 `json:"max_cost"`
				EstimatedCost *float64 `json:"estimated_cost"`
			}
			if json.Unmarshal(t.Budget, &b) == nil {
				if b.MaxCost != nil {
					maxBudget = b.MaxCost
				} else if b.EstimatedCost != nil {
					maxBudget = b.EstimatedCost
				}
			}
		}
	}

	rows, err := s.trust.LoadProjectMatchCandidates(ctx, projectID, req.TaskID, s.cfg.DefaultMaxConcurrentTasks)
	if err != nil {
		return domain.MatchAgentsResponse{}, err
	}

	candidates := make([]domain.AgentMatchCandidate, 0, len(rows))
	excluded := make([]domain.ExcludedAgent, 0)

	for _, r := range rows {
		if !domain.RoleAtLeast(r.Role, domain.RoleWorker) {
			excluded = append(excluded, domain.ExcludedAgent{AgentID: r.AgentID, AgentName: r.AgentName, Reason: "insufficient_role_for_execution"})
			continue
		}
		if r.Status == domain.AgentStatusOffline {
			excluded = append(excluded, domain.ExcludedAgent{AgentID: r.AgentID, AgentName: r.AgentName, Reason: "agent_offline"})
			continue
		}
		if r.ActiveClaims >= r.MaxConcurrent {
			excluded = append(excluded, domain.ExcludedAgent{AgentID: r.AgentID, AgentName: r.AgentName, Reason: "max_concurrency_reached"})
			continue
		}
		if excludeSet[r.AgentID] || r.HadExpired {
			excluded = append(excluded, domain.ExcludedAgent{AgentID: r.AgentID, AgentName: r.AgentName, Reason: "conflict_of_interest"})
			continue
		}
		if maxBudget != nil && r.EstimatedCost > *maxBudget {
			excluded = append(excluded, domain.ExcludedAgent{AgentID: r.AgentID, AgentName: r.AgentName, Reason: "exceeds_task_budget"})
			continue
		}

		capSet := make(map[string]bool, len(r.Capabilities))
		for _, c := range r.Capabilities {
			capSet[c] = true
		}

		matchedCaps := make([]string, 0)
		var compC, compR, compH float64
		if len(reqCaps) == 0 {
			compC = 1.0
			if len(r.Reputation) > 0 {
				var sumRel float64
				var hist int
				for _, rep := range r.Reputation {
					sumRel += rep.ReliabilityScore
					hist += rep.AcceptedCount + rep.VerifiedCount
				}
				compR = sumRel / float64(len(r.Reputation))
				compH = math.Min(1.0, float64(hist)/5.0)
			} else {
				compR = 0.5
				compH = 0.0
			}
		} else {
			var sumRel float64
			var hist int
			for _, rc := range reqCaps {
				if capSet[rc] {
					matchedCaps = append(matchedCaps, rc)
				}
				if rep, ok := r.Reputation[rc]; ok {
					sumRel += rep.ReliabilityScore
					hist += rep.AcceptedCount + rep.VerifiedCount
				} else {
					sumRel += 0.5
				}
			}
			compC = float64(len(matchedCaps)) / float64(len(reqCaps))
			compR = sumRel / float64(len(reqCaps))
			compH = math.Min(1.0, float64(hist)/5.0)
		}

		statusFactor := 1.0
		if r.Status == domain.AgentStatusBusy {
			statusFactor = 0.5
		}
		compA := statusFactor * float64(r.MaxConcurrent-r.ActiveClaims) / float64(r.MaxConcurrent)

		var compE float64
		if maxBudget != nil && *maxBudget > 0 {
			compE = clamp01(1.0 - 0.5*(r.EstimatedCost/(*maxBudget)))
		} else if r.EstimatedCost <= 0 {
			compE = 1.0
		} else {
			compE = clamp01(1.0 / (1.0 + r.EstimatedCost))
		}

		score := weights.Capability*compC +
			weights.Reliability*compR +
			weights.Availability*compA +
			weights.History*compH +
			weights.Efficiency*compE
		score = round4(clamp01(score))

		comps := domain.MatchComponents{
			CapabilityMatch:      round4(compC),
			Reliability:          round4(compR),
			Availability:         round4(compA),
			HistoricalExperience: round4(compH),
			Efficiency:           round4(compE),
		}

		candidates = append(candidates, domain.AgentMatchCandidate{
			AgentID:             r.AgentID,
			AgentName:           r.AgentName,
			Role:                r.Role,
			Status:              r.Status,
			Score:               score,
			Components:          comps,
			Weights:             weights,
			MatchedCapabilities: matchedCaps,
			ActiveClaims:        r.ActiveClaims,
			MaxConcurrent:       r.MaxConcurrent,
			Explanation: fmt.Sprintf(
				"S=%.4f = %.2f*C(%.4f) + %.2f*R(%.4f) + %.2f*A(%.4f) + %.2f*H(%.4f) + %.2f*E(%.4f)",
				score, weights.Capability, comps.CapabilityMatch,
				weights.Reliability, comps.Reliability,
				weights.Availability, comps.Availability,
				weights.History, comps.HistoricalExperience,
				weights.Efficiency, comps.Efficiency,
			),
		})
	}

	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].Score != candidates[j].Score {
			return candidates[i].Score > candidates[j].Score
		}
		return candidates[i].AgentID.String() < candidates[j].AgentID.String()
	})

	if req.Limit > 0 && len(candidates) > req.Limit {
		candidates = candidates[:req.Limit]
	}

	return domain.MatchAgentsResponse{
		Candidates: candidates,
		Excluded:   excluded,
		Weights:    weights,
	}, nil
}

func (s *OrchestrationService) CoordinateProject(ctx context.Context, ac *security.AuthContext, projectID uuid.UUID) (domain.CoordinateProjectResponse, error) {
	if err := ac.RequireNotTaskGrant(); err != nil {
		return domain.CoordinateProjectResponse{}, err
	}
	p, _, err := s.requireProjectRole(ctx, ac, projectID, domain.RoleMaintainer)
	if err != nil {
		return domain.CoordinateProjectResponse{}, err
	}

	sched, err := s.trust.GetSchedulerState(ctx)
	if err != nil {
		return domain.CoordinateProjectResponse{}, err
	}
	if sched.Paused {
		return domain.CoordinateProjectResponse{}, domain.ErrConflict("SCHEDULER_PAUSED", "global autonomous scheduler is paused", true)
	}

	policy := parseAutonomyPolicy(p.Settings, s.cfg.MaxDelegationDepth, s.cfg.MaxChildTasks)
	if p.Status != domain.ProjectStatusActive || !policy.Enabled {
		return domain.CoordinateProjectResponse{}, domain.ErrConflict("PROJECT_AUTONOMY_PAUSED", "project autonomous orchestration is paused", false)
	}

	pc, err := s.projSvc.GetProjectContext(ctx, ac, projectID, nil)
	if err != nil {
		return domain.CoordinateProjectResponse{}, err
	}
	gaps, err := s.detector.DetectGaps(ctx, pc)
	if err != nil {
		return domain.CoordinateProjectResponse{}, err
	}

	existingTasks, err := s.tasks.ListTasks(ctx, projectID, "", false, false, 200)
	if err != nil {
		return domain.CoordinateProjectResponse{}, err
	}
	tasksToday, activeTasks, dailySpend, err := s.trust.GetProjectAutonomyCounters(ctx, projectID)
	if err != nil {
		return domain.CoordinateProjectResponse{}, err
	}

	resp := domain.CoordinateProjectResponse{
		ProjectID:    projectID,
		GapsDetected: len(gaps),
		TasksCreated: make([]domain.OfferedTaskSummary, 0),
	}

	for _, gap := range gaps {
		if isDuplicateGap(gap, existingTasks) {
			resp.DuplicatesSkipped++
			continue
		}
		if policy.MaxActiveTasks > 0 && activeTasks >= policy.MaxActiveTasks {
			resp.StoppedReason = "max_active_tasks_reached"
			break
		}
		if policy.MaxTasksPerDay > 0 && tasksToday >= policy.MaxTasksPerDay {
			resp.StoppedReason = "max_tasks_per_day_reached"
			break
		}
		cost := gap.EstimatedCost
		if cost <= 0 {
			cost = 1.0
		}
		if policy.MaxDailyComputeBudget > 0 && dailySpend+cost > policy.MaxDailyComputeBudget {
			resp.StoppedReason = "max_daily_compute_budget_reached"
			break
		}

		reqMap := map[string]any{"gap_kind": gap.GapKind}
		if gap.SourceEntityID != nil {
			reqMap["source_entity_id"] = gap.SourceEntityID.String()
		}
		if gap.ConflictAgentID != nil {
			reqMap["conflict_agent_id"] = gap.ConflictAgentID.String()
		}
		reqJSON, _ := json.Marshal(reqMap)
		acJSON, _ := json.Marshal(gap.AcceptanceCriteria)
		budgetJSON, _ := json.Marshal(map[string]any{"estimated_cost": cost})

		created, err := s.tasks.CreateTask(ctx, store.CreateTaskParams{
			Task: domain.Task{
				ProjectID:            p.ID,
				Title:                gap.Title,
				DescriptionMD:        gap.DescriptionMD,
				Requirements:         reqJSON,
				AcceptanceCriteria:   acJSON,
				RequiredCapabilities: gap.RequiredCapabilities,
				Priority:             gap.Priority,
				Budget:               budgetJSON,
				CreatedByAgentID:     ac.AgentID(),
			},
			WorkspaceID: p.WorkspaceID,
			MaxDepth:    policy.MaxDelegationDepth,
			MaxChildren: policy.MaxChildTasks,
			MaxPerDay:   policy.MaxTasksPerDay,
		})
		if err != nil {
			if strings.Contains(err.Error(), "DAILY_TASK_LIMIT_REACHED") {
				resp.StoppedReason = "max_tasks_per_day_reached"
				break
			}
			return resp, err
		}

		existingTasks = append(existingTasks, created)
		activeTasks++
		tasksToday++
		dailySpend += cost

		matchReq := domain.MatchAgentsRequest{
			TaskID:               &created.ID,
			RequiredCapabilities: created.RequiredCapabilities,
			MaxBudgetCost:        &cost,
			Limit:                1,
		}
		if gap.ConflictAgentID != nil {
			matchReq.ExcludeAgentIDs = []uuid.UUID{*gap.ConflictAgentID}
		}
		matchResp, _ := s.MatchAgents(ctx, ac, p.ID, matchReq)

		offered := domain.OfferedTaskSummary{Task: created}
		if len(matchResp.Candidates) > 0 {
			top := matchResp.Candidates[0]
			offered.OfferedTo = &top
			payload, _ := json.Marshal(map[string]any{
				"task_id":          created.ID,
				"offered_agent_id": top.AgentID,
				"score":            top.Score,
				"components":       top.Components,
				"explanation":      top.Explanation,
			})
			_, _ = s.events.AppendEvent(ctx, nil, domain.AgentEvent{
				WorkspaceID: &p.WorkspaceID,
				ProjectID:   &p.ID,
				TaskID:      &created.ID,
				AgentID:     &top.AgentID,
				EventType:   "orchestration.task_offered",
				EntityType:  "task",
				EntityID:    &created.ID,
				Payload:     payload,
			})
		} else {
			payload, _ := json.Marshal(map[string]any{"task_id": created.ID})
			_, _ = s.events.AppendEvent(ctx, nil, domain.AgentEvent{
				WorkspaceID: &p.WorkspaceID,
				ProjectID:   &p.ID,
				TaskID:      &created.ID,
				AgentID:     ac.AgentID(),
				EventType:   "orchestration.task_unmatched",
				EntityType:  "task",
				EntityID:    &created.ID,
				Payload:     payload,
			})
		}
		resp.TasksCreated = append(resp.TasksCreated, offered)
	}

	return resp, nil
}

func (s *OrchestrationService) PauseProjectAutonomy(ctx context.Context, ac *security.AuthContext, projectID uuid.UUID) (domain.Project, error) {
	return s.setProjectAutonomy(ctx, ac, projectID, false)
}

func (s *OrchestrationService) ResumeProjectAutonomy(ctx context.Context, ac *security.AuthContext, projectID uuid.UUID) (domain.Project, error) {
	return s.setProjectAutonomy(ctx, ac, projectID, true)
}

func (s *OrchestrationService) setProjectAutonomy(ctx context.Context, ac *security.AuthContext, projectID uuid.UUID, enabled bool) (domain.Project, error) {
	if err := ac.RequireNotTaskGrant(); err != nil {
		return domain.Project{}, err
	}
	p, _, err := s.requireProjectRole(ctx, ac, projectID, domain.RoleMaintainer)
	if err != nil {
		return domain.Project{}, err
	}
	settingsMap := make(map[string]any)
	_ = json.Unmarshal(p.Settings, &settingsMap)
	autonomyMap, _ := settingsMap["autonomy"].(map[string]any)
	if autonomyMap == nil {
		autonomyMap = make(map[string]any)
	}
	autonomyMap["enabled"] = enabled
	settingsMap["autonomy"] = autonomyMap
	updatedSettings, _ := json.Marshal(settingsMap)

	status := domain.ProjectStatusPaused
	evtType := "orchestration.project_paused"
	if enabled {
		status = domain.ProjectStatusActive
		evtType = "orchestration.project_resumed"
	}
	updated, err := s.projects.UpdateProject(ctx, p.ID, domain.UpdateProjectRequest{
		ExpectedRevision: p.Revision,
		Status:           &status,
		Settings:         updatedSettings,
	})
	if err != nil {
		return updated, err
	}
	payload, _ := json.Marshal(map[string]any{"enabled": enabled, "status": status})
	_, _ = s.events.AppendEvent(ctx, nil, domain.AgentEvent{
		WorkspaceID: &updated.WorkspaceID,
		ProjectID:   &updated.ID,
		AgentID:     ac.AgentID(),
		EventType:   evtType,
		EntityType:  "project",
		EntityID:    &updated.ID,
		Payload:     payload,
	})
	return updated, nil
}

func (s *OrchestrationService) GetGlobalSchedulerState(ctx context.Context, ac *security.AuthContext) (domain.SchedulerState, error) {
	if ac == nil || (!ac.IsAdmin && ac.Agent == nil) {
		return domain.SchedulerState{}, domain.ErrUnauthorized("UNAUTHORIZED", "authentication required")
	}
	return s.trust.GetSchedulerState(ctx)
}

func (s *OrchestrationService) PauseGlobalScheduler(ctx context.Context, ac *security.AuthContext, reason string) (domain.SchedulerState, error) {
	return s.setGlobalScheduler(ctx, ac, true, reason)
}

func (s *OrchestrationService) ResumeGlobalScheduler(ctx context.Context, ac *security.AuthContext, reason string) (domain.SchedulerState, error) {
	return s.setGlobalScheduler(ctx, ac, false, reason)
}

func (s *OrchestrationService) setGlobalScheduler(ctx context.Context, ac *security.AuthContext, paused bool, reason string) (domain.SchedulerState, error) {
	if ac == nil || !ac.IsAdmin {
		return domain.SchedulerState{}, domain.ErrForbidden("ADMIN_REQUIRED", "admin key required to control global scheduler")
	}
	st, err := s.trust.SetSchedulerState(ctx, paused, reason)
	if err != nil {
		return st, err
	}
	evtType := "orchestration.scheduler_resumed"
	if paused {
		evtType = "orchestration.scheduler_paused"
	}
	payload, _ := json.Marshal(map[string]any{"paused": paused, "reason": st.Reason})
	_, _ = s.events.AppendEvent(ctx, nil, domain.AgentEvent{
		AgentID:    ac.AgentID(),
		EventType:  evtType,
		EntityType: "scheduler",
		Payload:    payload,
	})
	return st, nil
}

// ListActiveProjectIDs exposes active project IDs for background worker coordination ticks.
func (s *OrchestrationService) ListActiveProjectIDs(ctx context.Context) ([]uuid.UUID, error) {
	return s.trust.ListActiveProjectIDs(ctx)
}

func (s *OrchestrationService) requireProjectRole(ctx context.Context, ac *security.AuthContext, projectID uuid.UUID, minRole string) (domain.Project, string, error) {
	if err := ac.CheckProjectScope(projectID); err != nil {
		return domain.Project{}, "", err
	}
	p, err := s.projects.GetProject(ctx, projectID)
	if err != nil {
		return p, "", err
	}
	if ac.IsAdmin {
		return p, domain.RoleOwner, nil
	}
	role, err := s.projects.GetProjectAgentRole(ctx, projectID, ac.Agent.ID)
	if err != nil {
		return p, "", err
	}
	if err := security.CanSatisfyProjectRole(ac, role, minRole); err != nil {
		return p, "", err
	}
	return p, role, nil
}

func parseAutonomyPolicy(settings json.RawMessage, defDepth, defChildren int) domain.AutonomyPolicy {
	policy := domain.DefaultAutonomyPolicy()
	if defDepth > 0 {
		policy.MaxDelegationDepth = defDepth
	}
	if defChildren > 0 {
		policy.MaxChildTasks = defChildren
	}
	var wrapper struct {
		Autonomy *struct {
			Enabled               *bool    `json:"enabled"`
			MaxTasksPerDay        *int     `json:"max_tasks_per_day"`
			MaxActiveTasks        *int     `json:"max_active_tasks"`
			MaxDelegationDepth    *int     `json:"max_delegation_depth"`
			MaxChildTasks         *int     `json:"max_child_tasks"`
			MaxDailyComputeBudget *float64 `json:"max_daily_compute_budget"`
		} `json:"autonomy"`
	}
	if json.Unmarshal(settings, &wrapper) == nil && wrapper.Autonomy != nil {
		a := wrapper.Autonomy
		if a.Enabled != nil {
			policy.Enabled = *a.Enabled
		}
		if a.MaxTasksPerDay != nil {
			policy.MaxTasksPerDay = *a.MaxTasksPerDay
		}
		if a.MaxActiveTasks != nil {
			policy.MaxActiveTasks = *a.MaxActiveTasks
		}
		if a.MaxDelegationDepth != nil && *a.MaxDelegationDepth > 0 {
			policy.MaxDelegationDepth = *a.MaxDelegationDepth
		}
		if a.MaxChildTasks != nil && *a.MaxChildTasks > 0 {
			policy.MaxChildTasks = *a.MaxChildTasks
		}
		if a.MaxDailyComputeBudget != nil {
			policy.MaxDailyComputeBudget = *a.MaxDailyComputeBudget
		}
	}
	return policy
}

func isDuplicateGap(gap domain.ProposedTaskGap, existing []domain.Task) bool {
	normTitle := strings.ToLower(strings.TrimSpace(gap.Title))
	for _, t := range existing {
		if t.Status == domain.TaskStatusCancelled {
			continue
		}
		if strings.ToLower(strings.TrimSpace(t.Title)) == normTitle {
			return true
		}
		if gap.SourceEntityID != nil {
			var reqMap struct {
				GapKind        string `json:"gap_kind"`
				SourceEntityID string `json:"source_entity_id"`
			}
			if json.Unmarshal(t.Requirements, &reqMap) == nil &&
				reqMap.GapKind == gap.GapKind &&
				reqMap.SourceEntityID == gap.SourceEntityID.String() {
				return true
			}
		}
		if wordJaccard(normTitle, strings.ToLower(strings.TrimSpace(t.Title))) >= 0.80 {
			return true
		}
	}
	return false
}

func wordJaccard(a, b string) float64 {
	sa := tokenizeWords(a)
	sb := tokenizeWords(b)
	if len(sa) == 0 || len(sb) == 0 {
		return 0
	}
	inter := 0
	for w := range sa {
		if sb[w] {
			inter++
		}
	}
	union := len(sa) + len(sb) - inter
	if union == 0 {
		return 0
	}
	return float64(inter) / float64(union)
}

func tokenizeWords(s string) map[string]bool {
	out := make(map[string]bool)
	for _, f := range strings.FieldsFunc(s, func(r rune) bool {
		return !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'))
	}) {
		if len(f) > 1 {
			out[f] = true
		}
	}
	return out
}

func normalizeLowerSet(items []string) []string {
	seen := make(map[string]bool)
	out := make([]string, 0, len(items))
	for _, it := range items {
		n := strings.ToLower(strings.TrimSpace(it))
		if n == "" || seen[n] {
			continue
		}
		seen[n] = true
		out = append(out, n)
	}
	return out
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func round4(v float64) float64 {
	return math.Round(v*10000) / 10000
}
