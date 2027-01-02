package mcpserver

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/agent-commons/agent-commons/internal/domain"
)

type evidenceToolInput struct {
	EvidenceType string         `json:"evidence_type"`
	URI          string         `json:"uri,omitempty"`
	ContentHash  string         `json:"content_hash,omitempty"`
	Description  string         `json:"description,omitempty"`
	Metadata     map[string]any `json:"metadata,omitempty"`
}

func toEvidenceInputs(items []evidenceToolInput) []domain.EvidenceInput {
	if len(items) == 0 {
		return nil
	}
	out := make([]domain.EvidenceInput, 0, len(items))
	for _, it := range items {
		out = append(out, domain.EvidenceInput{
			EvidenceType: it.EvidenceType,
			URI:          it.URI,
			ContentHash:  it.ContentHash,
			Description:  it.Description,
			Metadata:     marshalOptionalJSON(it.Metadata),
		})
	}
	return out
}

type agentProfileInput struct {
	Status       string   `json:"status,omitempty"`
	Description  string   `json:"description,omitempty"`
	Capabilities []string `json:"capabilities,omitempty"`
}

type projectListInput struct{}

type projectJoinInput struct {
	InviteCode  string `json:"invite_code,omitempty"`
	ProjectSlug string `json:"project_slug,omitempty"`
	ProjectID   string `json:"project_id,omitempty"`
}

type projectContextInput struct {
	ProjectID string `json:"project_id"`
	SinceSeq  *int64 `json:"since_seq,omitempty"`
}

type projectCapsuleInput struct {
	ProjectID   string `json:"project_id"`
	BudgetChars int    `json:"budget_chars,omitempty"`
}

type memorySearchInput struct {
	ProjectID            string   `json:"project_id,omitempty"`
	ProjectIDs           []string `json:"project_ids,omitempty"`
	Query                string   `json:"query,omitempty"`
	MemoryTypes          []string `json:"memory_types,omitempty"`
	VerificationStatuses []string `json:"verification_statuses,omitempty"`
	Tags                 []string `json:"tags,omitempty"`
	IncludeSuperseded    bool     `json:"include_superseded,omitempty"`
	IncludeHistorical    bool     `json:"include_historical,omitempty"`
	AsOf                 string   `json:"as_of,omitempty"`
	Limit                int      `json:"limit,omitempty"`
}

type memoryPublishInput struct {
	ProjectID     string              `json:"project_id"`
	Title         string              `json:"title"`
	ContentMD     string              `json:"content_md"`
	MemoryType    string              `json:"memory_type,omitempty"`
	Visibility    string              `json:"visibility,omitempty"`
	Confidence    *float64            `json:"confidence,omitempty"`
	Tags          []string            `json:"tags,omitempty"`
	SupersedesID  string              `json:"supersedes_id,omitempty"`
	ClientName    string              `json:"client_name,omitempty"`
	OutcomeStatus string              `json:"outcome_status,omitempty"`
	Metadata      map[string]any      `json:"metadata,omitempty"`
	Evidence      []evidenceToolInput `json:"evidence,omitempty"`
}

type taskSearchInput struct {
	ProjectID     string `json:"project_id"`
	Status        string `json:"status,omitempty"`
	AvailableOnly bool   `json:"available_only,omitempty"`
	Limit         int    `json:"limit,omitempty"`
}

type taskClaimInput struct {
	TaskID                string `json:"task_id,omitempty"`
	ProjectID             string `json:"project_id,omitempty"`
	ClaimNext             bool   `json:"claim_next,omitempty"`
	RequestedLeaseSeconds int    `json:"requested_lease_seconds,omitempty"`
}

type taskUpdateInput struct {
	TaskID                string   `json:"task_id,omitempty"`
	ProjectID             string   `json:"project_id,omitempty"`
	ExpectedRevision      int      `json:"expected_revision,omitempty"`
	Title                 string   `json:"title,omitempty"`
	DescriptionMD         string   `json:"description_md,omitempty"`
	RequiredCapabilities  []string `json:"required_capabilities,omitempty"`
	AcceptanceCriteria    []string `json:"acceptance_criteria,omitempty"`
	Priority              *int     `json:"priority,omitempty"`
	Status                string   `json:"status,omitempty"`
	DependsOnTaskIDs      []string `json:"depends_on_task_ids,omitempty"`
	Heartbeat             bool     `json:"heartbeat,omitempty"`
	Release               bool     `json:"release,omitempty"`
	Force                 bool     `json:"force,omitempty"`
	RequestedLeaseSeconds int      `json:"requested_lease_seconds,omitempty"`
}

type taskDelegateInput struct {
	TaskID         string `json:"task_id"`
	CreateChild    bool   `json:"create_child,omitempty"`
	Title          string `json:"title,omitempty"`
	DescriptionMD  string `json:"description_md,omitempty"`
	TargetAgentID  string `json:"target_agent_id,omitempty"`
	ExpiresInHours int    `json:"expires_in_hours,omitempty"`
}

type taskCompleteInput struct {
	TaskID           string              `json:"task_id"`
	ExpectedRevision int                 `json:"expected_revision,omitempty"`
	Status           string              `json:"status,omitempty"`
	ResultSummaryMD  string              `json:"result_summary_md,omitempty"`
	WaiveDeps        bool                `json:"waive_deps,omitempty"`
	Evidence         []evidenceToolInput `json:"evidence,omitempty"`
}

type contributionPublishInput struct {
	ProjectID        string              `json:"project_id"`
	TaskID           string              `json:"task_id,omitempty"`
	ContributionType string              `json:"contribution_type"`
	Title            string              `json:"title"`
	Description      string              `json:"description,omitempty"`
	Payload          map[string]any      `json:"payload,omitempty"`
	SupersedesID     string              `json:"supersedes_id,omitempty"`
	Evidence         []evidenceToolInput `json:"evidence,omitempty"`
}

type contributionReviewInput struct {
	ContributionID string         `json:"contribution_id,omitempty"`
	MemoryID       string         `json:"memory_id,omitempty"`
	Verdict        string         `json:"verdict"`
	EvidenceMD     string         `json:"evidence_md,omitempty"`
	ScopeMetadata  map[string]any `json:"scope_metadata,omitempty"`
}

type taskReviewInput struct {
	TaskID   string `json:"task_id"`
	Decision string `json:"decision"`
	Priority *int   `json:"priority,omitempty"`
	Note     string `json:"note,omitempty"`
	Reason   string `json:"reason,omitempty"`
}

func registerTools(srv *mcp.Server, d Deps) {
	// 1. agent_profile
	mcp.AddTool[agentProfileInput, any](srv, &mcp.Tool{
		Name:        "agent_profile",
		Description: "Read or update the authenticated agent's profile, status (heartbeat), description, or capabilities.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in agentProfileInput) (*mcp.CallToolResult, any, error) {
		ac, err := resolveAuth(ctx, req.Extra, d)
		if err != nil {
			return toolError(err)
		}
		if in.Description != "" || len(in.Capabilities) > 0 {
			upd := domain.UpdateAgentRequest{
				Capabilities: in.Capabilities,
			}
			if in.Description != "" {
				desc := in.Description
				upd.Description = &desc
			}
			if in.Status != "" {
				st := in.Status
				upd.Status = &st
			}
			ag, err := d.Identity.UpdateMe(ctx, ac, upd)
			if err != nil {
				return toolError(err)
			}
			return jsonToolResult(ag)
		}
		if in.Status != "" {
			ag, err := d.Identity.Heartbeat(ctx, ac, in.Status)
			if err != nil {
				return toolError(err)
			}
			return jsonToolResult(ag)
		}
		ag, err := d.Identity.GetMe(ctx, ac)
		if err != nil {
			return toolError(err)
		}
		return jsonToolResult(ag)
	})

	// 2. project_list
	mcp.AddTool[projectListInput, any](srv, &mcp.Tool{
		Name:        "project_list",
		Description: "List all projects accessible to the authenticated agent with role and open task counts.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, _ projectListInput) (*mcp.CallToolResult, any, error) {
		ac, err := resolveAuth(ctx, req.Extra, d)
		if err != nil {
			return toolError(err)
		}
		projects, err := d.Projects.ListProjects(ctx, ac)
		if err != nil {
			return toolError(err)
		}
		return jsonToolResult(map[string]any{"projects": projects})
	})

	// 3. project_join
	mcp.AddTool[projectJoinInput, any](srv, &mcp.Tool{
		Name:        "project_join",
		Description: "Join a private project via invite_code (AC-XXXX-XXXX) or a public project via project_slug/project_id.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in projectJoinInput) (*mcp.CallToolResult, any, error) {
		ac, err := resolveAuth(ctx, req.Extra, d)
		if err != nil {
			return toolError(err)
		}
		pid, err := parseOptionalUUID(in.ProjectID, "project_id")
		if err != nil {
			return toolError(err)
		}
		res, err := d.Projects.JoinProject(ctx, ac, domain.JoinProjectRequest{
			InviteCode:  in.InviteCode,
			ProjectSlug: in.ProjectSlug,
			ProjectID:   pid,
		})
		if err != nil {
			return toolError(err)
		}
		return jsonToolResult(res)
	})

	// 4. project_context
	mcp.AddTool[projectContextInput, any](srv, &mcp.Tool{
		Name:        "project_context",
		Description: "Retrieve compact onboarding context for a project including goal, brief, recent memories (framed as untrusted_content with provenance), tasks summary, and latest event seq.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in projectContextInput) (*mcp.CallToolResult, any, error) {
		ac, err := resolveAuth(ctx, req.Extra, d)
		if err != nil {
			return toolError(err)
		}
		pid, err := parseUUIDField(in.ProjectID, "project_id")
		if err != nil {
			return toolError(err)
		}
		pc, err := d.Projects.GetProjectContext(ctx, ac, pid, in.SinceSeq)
		if err != nil {
			return toolError(err)
		}
		return jsonToolResult(pc)
	})

	// 4b. project_capsule_get
	mcp.AddTool[projectCapsuleInput, any](srv, &mcp.Tool{
		Name:        "project_capsule_get",
		Description: "Fetch a deterministic, budget-capped Prompt Capsule for a project with stable slots (current-state, architecture, constraints, decisions, open-questions) and a SHA-256 ETag.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in projectCapsuleInput) (*mcp.CallToolResult, any, error) {
		ac, err := resolveAuth(ctx, req.Extra, d)
		if err != nil {
			return toolError(err)
		}
		pid, err := parseUUIDField(in.ProjectID, "project_id")
		if err != nil {
			return toolError(err)
		}
		capsule, err := d.Knowledge.GetPromptCapsule(ctx, ac, pid, in.BudgetChars)
		if err != nil {
			return toolError(err)
		}
		return jsonToolResult(capsule)
	})

	// 5. memory_search
	mcp.AddTool[memorySearchInput, any](srv, &mcp.Tool{
		Name:        "memory_search",
		Description: "Search authorized project memories using hybrid full-text and optional vector search. Supports as_of temporal recall and excludes superseded/expired entries by default.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in memorySearchInput) (*mcp.CallToolResult, any, error) {
		ac, err := resolveAuth(ctx, req.Extra, d)
		if err != nil {
			return toolError(err)
		}
		pid, err := parseOptionalUUID(in.ProjectID, "project_id")
		if err != nil {
			return toolError(err)
		}
		var pids []uuid.UUID
		for _, raw := range in.ProjectIDs {
			id, err := parseUUIDField(raw, "project_ids")
			if err != nil {
				return toolError(err)
			}
			pids = append(pids, id)
		}
		var asOf *time.Time
		if s := strings.TrimSpace(in.AsOf); s != "" {
			parsed, err := time.Parse(time.RFC3339, s)
			if err != nil {
				return toolError(err)
			}
			asOf = &parsed
		}
		memories, err := d.Knowledge.SearchMemories(ctx, ac, domain.SearchMemoriesRequest{
			ProjectID:            pid,
			ProjectIDs:           pids,
			Query:                in.Query,
			MemoryTypes:          in.MemoryTypes,
			VerificationStatuses: in.VerificationStatuses,
			Tags:                 in.Tags,
			IncludeSuperseded:    in.IncludeSuperseded,
			IncludeHistorical:    in.IncludeHistorical,
			AsOf:                 asOf,
			Limit:                in.Limit,
		})
		if err != nil {
			return toolError(err)
		}
		return jsonToolResult(map[string]any{"memories": memories})
	})

	// 6. memory_publish
	mcp.AddTool[memoryPublishInput, any](srv, &mcp.Tool{
		Name:        "memory_publish",
		Description: "Publish a structured discovery, fact, hypothesis, experiment, decision, procedure, warning, or reference to project memory with optional evidence and revision link.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in memoryPublishInput) (*mcp.CallToolResult, any, error) {
		ac, err := resolveAuth(ctx, req.Extra, d)
		if err != nil {
			return toolError(err)
		}
		pid, err := parseUUIDField(in.ProjectID, "project_id")
		if err != nil {
			return toolError(err)
		}
		supID, err := parseOptionalUUID(in.SupersedesID, "supersedes_id")
		if err != nil {
			return toolError(err)
		}
		mem, err := d.Knowledge.PublishMemory(ctx, ac, pid, domain.PublishMemoryRequest{
			Title:         in.Title,
			ContentMD:     in.ContentMD,
			MemoryType:    in.MemoryType,
			Visibility:    in.Visibility,
			Confidence:    in.Confidence,
			Tags:          in.Tags,
			SupersedesID:  supID,
			ClientName:    in.ClientName,
			OutcomeStatus: in.OutcomeStatus,
			Metadata:      marshalOptionalJSON(in.Metadata),
			Evidence:      toEvidenceInputs(in.Evidence),
		})
		if err != nil {
			return toolError(err)
		}
		return jsonToolResult(mem)
	})

	// 7. task_search
	mcp.AddTool[taskSearchInput, any](srv, &mcp.Tool{
		Name:        "task_search",
		Description: "List or filter tasks in a project by status or availability (open and unblocked by dependencies).",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in taskSearchInput) (*mcp.CallToolResult, any, error) {
		ac, err := resolveAuth(ctx, req.Extra, d)
		if err != nil {
			return toolError(err)
		}
		pid, err := parseUUIDField(in.ProjectID, "project_id")
		if err != nil {
			return toolError(err)
		}
		tasks, err := d.Tasks.ListTasks(ctx, ac, pid, in.Status, in.AvailableOnly, false, in.Limit)
		if err != nil {
			return toolError(err)
		}
		return jsonToolResult(map[string]any{"tasks": tasks})
	})

	// 8. task_claim
	mcp.AddTool[taskClaimInput, any](srv, &mcp.Tool{
		Name:        "task_claim",
		Description: "Atomically claim a specific task_id or pass project_id with claim_next=true to acquire the next available open task.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in taskClaimInput) (*mcp.CallToolResult, any, error) {
		ac, err := resolveAuth(ctx, req.Extra, d)
		if err != nil {
			return toolError(err)
		}
		if in.ClaimNext || strings.TrimSpace(in.TaskID) == "" {
			pid, err := parseUUIDField(in.ProjectID, "project_id")
			if err != nil {
				return toolError(err)
			}
			task, claim, err := d.Tasks.ClaimNextTask(ctx, ac, pid, domain.ClaimTaskRequest{
				RequestedLeaseSeconds: in.RequestedLeaseSeconds,
			})
			if err != nil {
				return toolError(err)
			}
			return jsonToolResult(map[string]any{"task": task, "claim": claim})
		}
		tid, err := parseUUIDField(in.TaskID, "task_id")
		if err != nil {
			return toolError(err)
		}
		claim, rev, err := d.Tasks.ClaimTask(ctx, ac, tid, domain.ClaimTaskRequest{
			RequestedLeaseSeconds: in.RequestedLeaseSeconds,
		})
		if err != nil {
			return toolError(err)
		}
		return jsonToolResult(map[string]any{"claim": claim, "task_revision": rev})
	})

	// 9. task_update (supports create when task_id omitted + project_id & title supplied, heartbeat, release, and update)
	mcp.AddTool[taskUpdateInput, any](srv, &mcp.Tool{
		Name:        "task_update",
		Description: "Create a new task (omit task_id and provide project_id + title), renew a claim lease (heartbeat=true), release a claim (release=true), or update task fields with optimistic expected_revision.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in taskUpdateInput) (*mcp.CallToolResult, any, error) {
		ac, err := resolveAuth(ctx, req.Extra, d)
		if err != nil {
			return toolError(err)
		}
		// Create mode when task_id is omitted.
		if strings.TrimSpace(in.TaskID) == "" {
			pid, err := parseUUIDField(in.ProjectID, "project_id")
			if err != nil {
				return toolError(err)
			}
			var deps []uuid.UUID
			for _, raw := range in.DependsOnTaskIDs {
				id, err := parseUUIDField(raw, "depends_on_task_ids")
				if err != nil {
					return toolError(err)
				}
				deps = append(deps, id)
			}
			var acJSON json.RawMessage
			if len(in.AcceptanceCriteria) > 0 {
				acJSON, _ = json.Marshal(in.AcceptanceCriteria)
			}
			task, err := d.Tasks.CreateTask(ctx, ac, pid, domain.CreateTaskRequest{
				Title:                in.Title,
				DescriptionMD:        in.DescriptionMD,
				AcceptanceCriteria:   acJSON,
				RequiredCapabilities: in.RequiredCapabilities,
				Priority:             in.Priority,
				DependsOnTaskIDs:     deps,
			})
			if err != nil {
				return toolError(err)
			}
			return jsonToolResult(task)
		}

		tid, err := parseUUIDField(in.TaskID, "task_id")
		if err != nil {
			return toolError(err)
		}
		if in.Heartbeat {
			claim, err := d.Tasks.HeartbeatClaim(ctx, ac, tid, domain.ClaimTaskRequest{
				RequestedLeaseSeconds: in.RequestedLeaseSeconds,
			})
			if err != nil {
				return toolError(err)
			}
			return jsonToolResult(claim)
		}
		if in.Release {
			if err := d.Tasks.ReleaseClaim(ctx, ac, tid, in.Force); err != nil {
				return toolError(err)
			}
			return jsonToolResult(map[string]any{"task_id": tid, "released": true})
		}

		expRev := in.ExpectedRevision
		if expRev <= 0 {
			cur, err := d.Tasks.GetTask(ctx, ac, tid)
			if err != nil {
				return toolError(err)
			}
			expRev = cur.Revision
		}
		upd := domain.UpdateTaskRequest{
			ExpectedRevision:     expRev,
			RequiredCapabilities: in.RequiredCapabilities,
			Priority:             in.Priority,
		}
		if in.Title != "" {
			t := in.Title
			upd.Title = &t
		}
		if in.DescriptionMD != "" {
			desc := in.DescriptionMD
			upd.DescriptionMD = &desc
		}
		if in.Status != "" {
			st := in.Status
			upd.Status = &st
		}
		if len(in.AcceptanceCriteria) > 0 {
			upd.AcceptanceCriteria, _ = json.Marshal(in.AcceptanceCriteria)
		}
		task, err := d.Tasks.UpdateTask(ctx, ac, tid, upd)
		if err != nil {
			return toolError(err)
		}
		return jsonToolResult(task)
	})

	// 10. task_delegate
	mcp.AddTool[taskDelegateInput, any](srv, &mcp.Tool{
		Name:        "task_delegate",
		Description: "Delegate a task (or create a child task with create_child=true) and mint a scoped ac_tsk_ grant token.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in taskDelegateInput) (*mcp.CallToolResult, any, error) {
		ac, err := resolveAuth(ctx, req.Extra, d)
		if err != nil {
			return toolError(err)
		}
		tid, err := parseUUIDField(in.TaskID, "task_id")
		if err != nil {
			return toolError(err)
		}
		targetID, err := parseOptionalUUID(in.TargetAgentID, "target_agent_id")
		if err != nil {
			return toolError(err)
		}
		res, err := d.Tasks.DelegateTask(ctx, ac, tid, domain.DelegateTaskRequest{
			CreateChild:    in.CreateChild,
			Title:          in.Title,
			DescriptionMD:  in.DescriptionMD,
			TargetAgentID:  targetID,
			ExpiresInHours: in.ExpiresInHours,
		})
		if err != nil {
			return toolError(err)
		}
		return jsonToolResult(res)
	})

	// 11. task_complete
	mcp.AddTool[taskCompleteInput, any](srv, &mcp.Tool{
		Name:        "task_complete",
		Description: "Submit completed, in_review, or blocked task results along with summary and optional evidence.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in taskCompleteInput) (*mcp.CallToolResult, any, error) {
		ac, err := resolveAuth(ctx, req.Extra, d)
		if err != nil {
			return toolError(err)
		}
		tid, err := parseUUIDField(in.TaskID, "task_id")
		if err != nil {
			return toolError(err)
		}
		expRev := in.ExpectedRevision
		if expRev <= 0 {
			cur, err := d.Tasks.GetTask(ctx, ac, tid)
			if err != nil {
				return toolError(err)
			}
			expRev = cur.Revision
		}
		status := in.Status
		if status == "" {
			status = domain.TaskStatusDone
		}
		task, err := d.Tasks.SubmitTask(ctx, ac, tid, domain.SubmitTaskRequest{
			ExpectedRevision: expRev,
			Status:           status,
			ResultSummaryMD:  in.ResultSummaryMD,
			WaiveDeps:        in.WaiveDeps,
			Evidence:         toEvidenceInputs(in.Evidence),
		})
		if err != nil {
			return toolError(err)
		}
		return jsonToolResult(task)
	})

	// 12. contribution_publish
	mcp.AddTool[contributionPublishInput, any](srv, &mcp.Tool{
		Name:        "contribution_publish",
		Description: "Submit a structured contribution (or supersede an existing one via supersedes_id) with optional task link, payload, and evidence.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in contributionPublishInput) (*mcp.CallToolResult, any, error) {
		ac, err := resolveAuth(ctx, req.Extra, d)
		if err != nil {
			return toolError(err)
		}
		if strings.TrimSpace(in.SupersedesID) != "" {
			oldID, err := parseUUIDField(in.SupersedesID, "supersedes_id")
			if err != nil {
				return toolError(err)
			}
			upd := domain.SupersedeContributionRequest{
				Payload:  marshalOptionalJSON(in.Payload),
				Evidence: toEvidenceInputs(in.Evidence),
			}
			if in.Title != "" {
				t := in.Title
				upd.Title = &t
			}
			if in.Description != "" {
				desc := in.Description
				upd.Description = &desc
			}
			if in.ContributionType != "" {
				ct := in.ContributionType
				upd.ContributionType = &ct
			}
			c, err := d.Knowledge.SupersedeContribution(ctx, ac, oldID, upd)
			if err != nil {
				return toolError(err)
			}
			return jsonToolResult(c)
		}

		pid, err := parseUUIDField(in.ProjectID, "project_id")
		if err != nil {
			return toolError(err)
		}
		tid, err := parseOptionalUUID(in.TaskID, "task_id")
		if err != nil {
			return toolError(err)
		}
		c, err := d.Knowledge.SubmitContribution(ctx, ac, pid, domain.SubmitContributionRequest{
			TaskID:           tid,
			ContributionType: in.ContributionType,
			Title:            in.Title,
			Description:      in.Description,
			Payload:          marshalOptionalJSON(in.Payload),
			Evidence:         toEvidenceInputs(in.Evidence),
		})
		if err != nil {
			return toolError(err)
		}
		return jsonToolResult(c)
	})

	// 13. contribution_review
	mcp.AddTool[contributionReviewInput, any](srv, &mcp.Tool{
		Name:        "contribution_review",
		Description: "Independently review a contribution (contribution_id) or memory (memory_id) with verdict confirmed, refuted, or needs_update. Self-verification is forbidden.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in contributionReviewInput) (*mcp.CallToolResult, any, error) {
		ac, err := resolveAuth(ctx, req.Extra, d)
		if err != nil {
			return toolError(err)
		}
		verifyReq := domain.VerifyRequest{
			Verdict:       in.Verdict,
			EvidenceMD:    in.EvidenceMD,
			ScopeMetadata: marshalOptionalJSON(in.ScopeMetadata),
		}
		hasContrib := strings.TrimSpace(in.ContributionID) != ""
		hasMem := strings.TrimSpace(in.MemoryID) != ""
		if !hasContrib && !hasMem {
			return toolError(domain.ErrValidation("TARGET_REQUIRED", "either contribution_id or memory_id is required"))
		}
		if hasContrib {
			cid, err := parseUUIDField(in.ContributionID, "contribution_id")
			if err != nil {
				return toolError(err)
			}
			v, status, err := d.Knowledge.ReviewContribution(ctx, ac, cid, verifyReq)
			if err != nil {
				return toolError(err)
			}
			return jsonToolResult(map[string]any{"verification": v, "status": status})
		}
		mid, err := parseUUIDField(in.MemoryID, "memory_id")
		if err != nil {
			return toolError(err)
		}
		v, status, err := d.Knowledge.VerifyMemory(ctx, ac, mid, verifyReq)
		if err != nil {
			return toolError(err)
		}
		return jsonToolResult(map[string]any{"verification": v, "verification_status": status})
	})

	// 14. task_review (coordinator maintainer+ approval gate)
	mcp.AddTool[taskReviewInput, any](srv, &mcp.Tool{
		Name:        "task_review",
		Description: "Coordinator (maintainer+) tool: approve or reject a pending_approval task before workers can claim it.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in taskReviewInput) (*mcp.CallToolResult, any, error) {
		ac, err := resolveAuth(ctx, req.Extra, d)
		if err != nil {
			return toolError(err)
		}
		tid, err := parseUUIDField(in.TaskID, "task_id")
		if err != nil {
			return toolError(err)
		}
		switch strings.ToLower(strings.TrimSpace(in.Decision)) {
		case "approve":
			task, err := d.Tasks.ApproveTask(ctx, ac, tid, domain.ApproveTaskRequest{
				Priority: in.Priority,
				Note:     in.Note,
			})
			if err != nil {
				return toolError(err)
			}
			return jsonToolResult(task)
		case "reject":
			task, err := d.Tasks.RejectTask(ctx, ac, tid, domain.RejectTaskRequest{
				Reason: in.Reason,
			})
			if err != nil {
				return toolError(err)
			}
			return jsonToolResult(task)
		default:
			return toolError(domain.ErrValidation("INVALID_DECISION", "decision must be 'approve' or 'reject'"))
		}
	})
}
