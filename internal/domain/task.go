package domain

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

const (
	TaskStatusPendingApproval = "pending_approval"
	TaskStatusOpen            = "open"
	TaskStatusClaimed         = "claimed"
	TaskStatusInReview        = "in_review"
	TaskStatusDone            = "done"
	TaskStatusBlocked         = "blocked"
	TaskStatusCancelled       = "cancelled"

	TaskKindEpic    = "epic"
	TaskKindTask    = "task"
	TaskKindSubtask = "subtask"

	ClaimStatusActive    = "active"
	ClaimStatusReleased  = "released"
	ClaimStatusExpired   = "expired"
	ClaimStatusCompleted = "completed"

	CommentKindNote             = "note"
	CommentKindReviewApproved   = "review_approved"
	CommentKindChangesRequested = "changes_requested"
	CommentKindIssueFound       = "issue_found"
	CommentKindNeedsHuman       = "needs_human"

	CommentSeverityInfo    = "info"
	CommentSeverityWarning = "warning"
	CommentSeverityBlocker = "blocker"

	DefaultMaxReworkCycles = 3
)

type Task struct {
	ID                   uuid.UUID       `json:"id"`
	ProjectID            uuid.UUID       `json:"project_id"`
	ParentTaskID         *uuid.UUID      `json:"parent_task_id,omitempty"`
	TaskKind             string          `json:"task_kind"`
	Title                string          `json:"title"`
	DescriptionMD        string          `json:"description_md"`
	Requirements         json.RawMessage `json:"requirements"`
	AcceptanceCriteria   json.RawMessage `json:"acceptance_criteria"`
	RequiredCapabilities []string        `json:"required_capabilities"`
	Status               string          `json:"status"`
	Priority             int             `json:"priority"`
	DelegationDepth      int             `json:"delegation_depth"`
	Budget               json.RawMessage `json:"budget"`
	ResultSummaryMD      string          `json:"result_summary_md"`
	ArtifactRefs         json.RawMessage `json:"artifact_refs"`
	DependsOnTaskIDs     []uuid.UUID     `json:"depends_on_task_ids,omitempty"`
	ActiveClaim          *TaskClaim      `json:"active_claim,omitempty"`
	Revision             int             `json:"revision"`
	CreatedByAgentID     *uuid.UUID      `json:"created_by_agent_id,omitempty"`
	OwnerAgentID         *uuid.UUID      `json:"owner_agent_id,omitempty"`
	ReviewerAgentID      *uuid.UUID      `json:"reviewer_agent_id,omitempty"`
	ApprovedByAgentID    *uuid.UUID      `json:"approved_by_agent_id,omitempty"`
	ApprovedAt           *time.Time      `json:"approved_at,omitempty"`
	RejectionReason      string          `json:"rejection_reason,omitempty"`
	ReworkCount          int             `json:"rework_count"`
	NeedsHumanAttention  bool            `json:"needs_human_attention"`
	AttentionReason      string          `json:"attention_reason,omitempty"`
	CreatedAt            time.Time       `json:"created_at"`
	UpdatedAt            time.Time       `json:"updated_at"`
}

type TaskClaim struct {
	ID             uuid.UUID  `json:"id"`
	ProjectID      uuid.UUID  `json:"project_id"`
	TaskID         uuid.UUID  `json:"task_id"`
	AgentID        uuid.UUID  `json:"agent_id"`
	Status         string     `json:"status"`
	LeaseExpiresAt time.Time  `json:"lease_expires_at"`
	ClaimedAt      time.Time  `json:"claimed_at"`
	ReleasedAt     *time.Time `json:"released_at,omitempty"`
}

type AgentEvent struct {
	Seq         int64           `json:"seq"`
	ID          uuid.UUID       `json:"id"`
	WorkspaceID *uuid.UUID      `json:"workspace_id,omitempty"`
	ProjectID   *uuid.UUID      `json:"project_id,omitempty"`
	TaskID      *uuid.UUID      `json:"task_id,omitempty"`
	AgentID     *uuid.UUID      `json:"agent_id,omitempty"`
	ClientName  string          `json:"client_name,omitempty"`
	EventType   string          `json:"event_type"`
	EntityType  string          `json:"entity_type"`
	EntityID    *uuid.UUID      `json:"entity_id,omitempty"`
	Payload     json.RawMessage `json:"payload"`
	CreatedAt   time.Time       `json:"created_at"`
}

type CreateTaskRequest struct {
	ParentTaskID         *uuid.UUID      `json:"parent_task_id,omitempty"`
	TaskKind             string          `json:"task_kind,omitempty"`
	Title                string          `json:"title"`
	DescriptionMD        string          `json:"description_md,omitempty"`
	Requirements         json.RawMessage `json:"requirements,omitempty"`
	AcceptanceCriteria   json.RawMessage `json:"acceptance_criteria,omitempty"`
	RequiredCapabilities []string        `json:"required_capabilities,omitempty"`
	Priority             *int            `json:"priority,omitempty"`
	Budget               json.RawMessage `json:"budget,omitempty"`
	DependsOnTaskIDs     []uuid.UUID     `json:"depends_on_task_ids,omitempty"`
	OwnerAgentID         *uuid.UUID      `json:"owner_agent_id,omitempty"`
	ReviewerAgentID      *uuid.UUID      `json:"reviewer_agent_id,omitempty"`
}

type UpdateTaskRequest struct {
	ExpectedRevision     int             `json:"expected_revision"`
	TaskKind             *string         `json:"task_kind,omitempty"`
	Title                *string         `json:"title,omitempty"`
	DescriptionMD        *string         `json:"description_md,omitempty"`
	Requirements         json.RawMessage `json:"requirements,omitempty"`
	AcceptanceCriteria   json.RawMessage `json:"acceptance_criteria,omitempty"`
	RequiredCapabilities []string        `json:"required_capabilities,omitempty"`
	Priority             *int            `json:"priority,omitempty"`
	Status               *string         `json:"status,omitempty"`
	Budget               json.RawMessage `json:"budget,omitempty"`
}

type AssignTaskRequest struct {
	SetOwner        bool       `json:"set_owner,omitempty"`
	OwnerAgentID    *uuid.UUID `json:"owner_agent_id,omitempty"`
	SetReviewer     bool       `json:"set_reviewer,omitempty"`
	ReviewerAgentID *uuid.UUID `json:"reviewer_agent_id,omitempty"`
}

type ClaimTaskRequest struct {
	RequestedLeaseSeconds int `json:"requested_lease_seconds,omitempty"`
}

type ReleaseTaskRequest struct {
	Force bool `json:"force,omitempty"`
}

type SubmitTaskRequest struct {
	ExpectedRevision int             `json:"expected_revision"`
	Status           string          `json:"status,omitempty"` // done | in_review | blocked
	ResultSummaryMD  string          `json:"result_summary_md"`
	ArtifactRefs     json.RawMessage `json:"artifact_refs,omitempty"`
	WaiveDeps        bool            `json:"waive_deps,omitempty"`
	Evidence         []EvidenceInput `json:"evidence,omitempty"`
}

type DelegateTaskRequest struct {
	CreateChild    bool       `json:"create_child,omitempty"`
	Title          string     `json:"title,omitempty"`
	DescriptionMD  string     `json:"description_md,omitempty"`
	TargetAgentID  *uuid.UUID `json:"target_agent_id,omitempty"`
	ExpiresInHours int        `json:"expires_in_hours,omitempty"`
}

type DelegateTaskResponse struct {
	Task       Task              `json:"task"`
	GrantToken MintTokenResponse `json:"grant_token"`
}

type ApproveTaskRequest struct {
	Priority *int   `json:"priority,omitempty"`
	Note     string `json:"note,omitempty"`
}

type RejectTaskRequest struct {
	Reason string `json:"reason,omitempty"`
}

type ReopenTaskRequest struct {
	Reason           string `json:"reason"`
	ReopenDependents bool   `json:"reopen_dependents,omitempty"`
}

type TaskComment struct {
	ID            uuid.UUID       `json:"id"`
	ProjectID     uuid.UUID       `json:"project_id"`
	TaskID        uuid.UUID       `json:"task_id"`
	AuthorAgentID *uuid.UUID      `json:"author_agent_id,omitempty"`
	AuthorUserID  *uuid.UUID      `json:"author_user_id,omitempty"`
	Kind          string          `json:"kind"`
	Severity      string          `json:"severity"`
	BodyMD        string          `json:"body_md"`
	Findings      json.RawMessage `json:"findings"`
	CreatedAt     time.Time       `json:"created_at"`
}

type CreateTaskCommentRequest struct {
	Kind     string          `json:"kind,omitempty"`
	Severity string          `json:"severity,omitempty"`
	BodyMD   string          `json:"body_md"`
	Findings json.RawMessage `json:"findings,omitempty"`
}

type ResolveAttentionRequest struct {
	Note   string `json:"note,omitempty"`
	Status string `json:"status,omitempty"` // optional: open | done
}

