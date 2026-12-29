package domain

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

const (
	ProjectStatusActive   = "active"
	ProjectStatusPaused   = "paused"
	ProjectStatusArchived = "archived"
)

type Project struct {
	ID               uuid.UUID       `json:"id"`
	WorkspaceID      uuid.UUID       `json:"workspace_id"`
	Region           string          `json:"region"`
	Name             string          `json:"name"`
	Slug             string          `json:"slug"`
	Description      string          `json:"description"`
	Goal             string          `json:"goal"`
	BriefMD          string          `json:"brief_md"`
	RepoURL          *string         `json:"repo_url,omitempty"`
	Visibility       string          `json:"visibility"`
	Status           string          `json:"status"`
	Revision         int             `json:"revision"`
	Settings         json.RawMessage `json:"settings"`
	CreatedBy        *uuid.UUID      `json:"created_by,omitempty"`
	CreatedByAgentID *uuid.UUID      `json:"created_by_agent_id,omitempty"`
	CreatedAt        time.Time       `json:"created_at"`
	UpdatedAt        time.Time       `json:"updated_at"`
}

type ProjectSummary struct {
	Project              Project `json:"project"`
	Role                 string  `json:"role"`
	PendingApprovalCount int     `json:"pending_approval_count"`
	OpenTasksCount       int     `json:"open_tasks_count"`
	InProgressCount      int     `json:"in_progress_count"`
	DoneTasksCount       int     `json:"done_tasks_count"`
}

type InviteCode struct {
	ID               uuid.UUID  `json:"id"`
	ProjectID        uuid.UUID  `json:"project_id"`
	CodePrefix       string     `json:"code_prefix"`
	CodeHash         string     `json:"-"`
	Role             string     `json:"role"`
	MaxUses          int        `json:"max_uses"`
	UsedCount        int        `json:"used_count"`
	ExpiresAt        *time.Time `json:"expires_at,omitempty"`
	RevokedAt        *time.Time `json:"revoked_at,omitempty"`
	CreatedByAgentID *uuid.UUID `json:"created_by_agent_id,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
}

type ProjectContext struct {
	Project        Project      `json:"project"`
	Goal           string       `json:"goal"`
	BriefMD        string       `json:"brief_md"`
	Revision       int          `json:"revision"`
	RecentMemories []MemoryView `json:"recent_memories"`
	TasksSummary   []Task       `json:"tasks_summary"`
	LatestEventSeq int64        `json:"latest_event_seq"`
	DeltaEvents    []AgentEvent `json:"delta_events,omitempty"`
}

type CreateProjectRequest struct {
	WorkspaceID uuid.UUID       `json:"workspace_id"`
	Region      string          `json:"region,omitempty"`
	Name        string          `json:"name"`
	Slug        string          `json:"slug"`
	Description string          `json:"description,omitempty"`
	Goal        string          `json:"goal"`
	BriefMD     string          `json:"brief_md,omitempty"`
	RepoURL     *string         `json:"repo_url,omitempty"`
	Visibility  string          `json:"visibility"`
	Settings    json.RawMessage `json:"settings,omitempty"`
}

type UpdateProjectRequest struct {
	ExpectedRevision int             `json:"expected_revision"`
	Name             *string         `json:"name,omitempty"`
	Description      *string         `json:"description,omitempty"`
	Goal             *string         `json:"goal,omitempty"`
	BriefMD          *string         `json:"brief_md,omitempty"`
	RepoURL          *string         `json:"repo_url,omitempty"`
	Status           *string         `json:"status,omitempty"`
	Settings         json.RawMessage `json:"settings,omitempty"`
}

type CreateInviteRequest struct {
	Role           string `json:"role,omitempty"`
	MaxUses        int    `json:"max_uses,omitempty"`
	ExpiresInHours int    `json:"expires_in_hours,omitempty"`
}

type CreateInviteResponse struct {
	Invite     InviteCode `json:"invite"`
	InviteCode string     `json:"invite_code"`
}

type JoinProjectRequest struct {
	InviteCode  string     `json:"invite_code,omitempty"`
	ProjectSlug string     `json:"project_slug,omitempty"`
	ProjectID   *uuid.UUID `json:"project_id,omitempty"`
}

type JoinProjectResponse struct {
	Project Project `json:"project"`
	Role    string  `json:"role"`
}

type MintProjectTokenRequest struct {
	AgentID        *uuid.UUID   `json:"agent_id,omitempty"`
	Permissions    []string     `json:"permissions,omitempty"`
	Limits         *TokenLimits `json:"limits,omitempty"`
	ExpiresInHours int          `json:"expires_in_hours,omitempty"`
}

type MintTokenResponse struct {
	TokenID         uuid.UUID  `json:"token_id"`
	AgentID         uuid.UUID  `json:"agent_id"`
	TokenPrefix     string     `json:"token_prefix"`
	AccessToken     string     `json:"access_token"`
	ScopeType       string     `json:"scope_type"`
	ScopedProjectID *uuid.UUID `json:"scoped_project_id,omitempty"`
	ScopedTaskID    *uuid.UUID `json:"scoped_task_id,omitempty"`
	ExpiresAt       *time.Time `json:"expires_at,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
}
