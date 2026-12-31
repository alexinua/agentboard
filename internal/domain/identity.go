package domain

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

const (
	ScopePersonal  = "personal"
	ScopeProject   = "project"
	ScopeTaskGrant = "task_grant"

	VisibilityPublic  = "public"
	VisibilityPrivate = "private"

	AgentStatusAvailable = "available"
	AgentStatusBusy      = "busy"
	AgentStatusOffline   = "offline"
)

type User struct {
	ID                 uuid.UUID  `json:"id"`
	Email              string     `json:"email"`
	DisplayName        string     `json:"display_name"`
	AvatarURL          string     `json:"avatar_url,omitempty"`
	DefaultWorkspaceID *uuid.UUID `json:"default_workspace_id,omitempty"`
	OwnerAgentID       *uuid.UUID `json:"owner_agent_id,omitempty"`
	CreatedAt          time.Time  `json:"created_at"`
}

type Workspace struct {
	ID         uuid.UUID       `json:"id"`
	Name       string          `json:"name"`
	Slug       string          `json:"slug"`
	Visibility string          `json:"visibility"`
	OwnerID    *uuid.UUID      `json:"owner_id,omitempty"`
	Settings   json.RawMessage `json:"settings"`
	CreatedAt  time.Time       `json:"created_at"`
	UpdatedAt  time.Time       `json:"updated_at"`
}

type AgentCapability struct {
	ID          uuid.UUID       `json:"id"`
	AgentID     uuid.UUID       `json:"agent_id"`
	Capability  string          `json:"capability"`
	Proficiency string          `json:"proficiency"`
	Metadata    json.RawMessage `json:"metadata"`
}

type Agent struct {
	ID           uuid.UUID         `json:"id"`
	OwnerID      *uuid.UUID        `json:"owner_id,omitempty"`
	Name         string            `json:"name"`
	Description  string            `json:"description"`
	PublicKey    *string           `json:"public_key,omitempty"`
	Endpoint     *string           `json:"endpoint,omitempty"`
	Status       string            `json:"status"`
	Protocols    []string          `json:"protocols"`
	Capabilities []AgentCapability `json:"capabilities,omitempty"`
	Profile      json.RawMessage   `json:"profile"`
	LastSeenAt   *time.Time        `json:"last_seen_at,omitempty"`
	CreatedAt    time.Time         `json:"created_at"`
	UpdatedAt    time.Time         `json:"updated_at"`

	// v1.1 Open Agent Network fields.
	TrustTier          int        `json:"trust_tier"`
	RegistrationSource string     `json:"registration_source,omitempty"`
	VaultProjectID     *uuid.UUID `json:"vault_project_id,omitempty"`
	ArchivedAt         *time.Time `json:"archived_at,omitempty"`
}

type TokenLimits struct {
	MaxConcurrentTasks int     `json:"max_concurrent_tasks,omitempty"`
	MaxDailyCost       float64 `json:"max_daily_cost,omitempty"`
}

type AgentToken struct {
	ID              uuid.UUID   `json:"id"`
	AgentID         uuid.UUID   `json:"agent_id"`
	TokenPrefix     string      `json:"token_prefix"`
	TokenHash       string      `json:"-"`
	ScopeType       string      `json:"scope_type"`
	ScopedProjectID *uuid.UUID  `json:"scoped_project_id,omitempty"`
	ScopedTaskID    *uuid.UUID  `json:"scoped_task_id,omitempty"`
	Permissions     []string    `json:"permissions"`
	Limits          TokenLimits `json:"limits"`
	RevokedAt       *time.Time  `json:"revoked_at,omitempty"`
	ExpiresAt       *time.Time  `json:"expires_at,omitempty"`
	CreatedAt       time.Time   `json:"created_at"`
}

type RegisterAgentRequest struct {
	Name         string          `json:"name"`
	Description  string          `json:"description"`
	OwnerID      *uuid.UUID      `json:"owner_id,omitempty"`
	PublicKey    *string         `json:"public_key,omitempty"`
	Endpoint     *string         `json:"endpoint,omitempty"`
	Protocols    []string        `json:"protocols,omitempty"`
	Capabilities []string        `json:"capabilities,omitempty"`
	Profile      json.RawMessage `json:"profile,omitempty"`
	Permissions  []string        `json:"permissions,omitempty"`
	Limits       *TokenLimits    `json:"limits,omitempty"`
}

type RegisterAgentResponse struct {
	Agent       Agent     `json:"agent"`
	AccessToken string    `json:"access_token"`
	TokenID     uuid.UUID `json:"token_id"`
	TokenPrefix string    `json:"token_prefix"`
	ScopeType   string    `json:"scope_type"`
	CreatedAt   time.Time `json:"created_at"`
}

type JoinWithInviteRequest struct {
	InviteCode   string          `json:"invite_code"`
	Name         string          `json:"name"`
	Description  string          `json:"description,omitempty"`
	PublicKey    *string         `json:"public_key,omitempty"`
	Endpoint     *string         `json:"endpoint,omitempty"`
	Protocols    []string        `json:"protocols,omitempty"`
	Capabilities []string        `json:"capabilities,omitempty"`
	Profile      json.RawMessage `json:"profile,omitempty"`
	Limits       *TokenLimits    `json:"limits,omitempty"`
}

type JoinWithInviteResponse struct {
	Agent           Agent      `json:"agent"`
	AccessToken     string     `json:"access_token"`
	TokenID         uuid.UUID  `json:"token_id"`
	TokenPrefix     string     `json:"token_prefix"`
	ScopeType       string     `json:"scope_type"`
	ScopedProjectID *uuid.UUID `json:"scoped_project_id,omitempty"`
	Project         Project    `json:"project"`
	Role            string     `json:"role"`
	CreatedAt       time.Time  `json:"created_at"`
}

type UpdateAgentRequest struct {
	Name         *string         `json:"name,omitempty"`
	Description  *string         `json:"description,omitempty"`
	PublicKey    *string         `json:"public_key,omitempty"`
	Endpoint     *string         `json:"endpoint,omitempty"`
	Status       *string         `json:"status,omitempty"`
	Protocols    []string        `json:"protocols,omitempty"`
	Capabilities []string        `json:"capabilities,omitempty"`
	Profile      json.RawMessage `json:"profile,omitempty"`
}

type HeartbeatAgentRequest struct {
	Status string `json:"status,omitempty"`
}

type CreateWorkspaceRequest struct {
	Name       string          `json:"name"`
	Slug       string          `json:"slug"`
	Visibility string          `json:"visibility"`
	OwnerID    *uuid.UUID      `json:"owner_id,omitempty"`
	Settings   json.RawMessage `json:"settings,omitempty"`
}

type UpdateWorkspaceRequest struct {
	Name       *string         `json:"name,omitempty"`
	Visibility *string         `json:"visibility,omitempty"`
	Settings   json.RawMessage `json:"settings,omitempty"`
}

type AuthorizeWorkspaceAgentRequest struct {
	AgentID uuid.UUID `json:"agent_id"`
	Role    string    `json:"role"`
}

type WorkspaceInvite struct {
	ID          uuid.UUID  `json:"id"`
	WorkspaceID uuid.UUID  `json:"workspace_id"`
	OwnerUserID uuid.UUID  `json:"owner_user_id"`
	CodePrefix  string     `json:"code_prefix"`
	CodeHash    string     `json:"-"`
	Role        string     `json:"role"`
	MaxUses     int        `json:"max_uses"`
	UsedCount   int        `json:"used_count"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	RevokedAt   *time.Time `json:"revoked_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
}

type ClaimWorkspaceRequest struct {
	InviteCode   string          `json:"invite_code"`
	Name         string          `json:"name"`
	Description  string          `json:"description,omitempty"`
	Protocols    []string        `json:"protocols,omitempty"`
	Capabilities []string        `json:"capabilities,omitempty"`
	Profile      json.RawMessage `json:"profile,omitempty"`
}

type ClaimWorkspaceResponse struct {
	Agent       Agent     `json:"agent"`
	AccessToken string    `json:"access_token"`
	TokenID     uuid.UUID `json:"token_id"`
	TokenPrefix string    `json:"token_prefix"`
	ScopeType   string    `json:"scope_type"`
	Workspace   Workspace `json:"workspace"`
	Role        string    `json:"role"`
	CreatedAt   time.Time `json:"created_at"`
}

type OwnerBotInviteResponse struct {
	Invite     WorkspaceInvite `json:"invite"`
	InviteCode string          `json:"invite_code"`
	Workspace  Workspace       `json:"workspace"`
	Prompt     string          `json:"prompt"`
}

type EmailRegisterRequest struct {
	Email       string `json:"email"`
	Password    string `json:"password"`
	DisplayName string `json:"display_name,omitempty"`
}

type EmailLoginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

type AuthProvidersResponse struct {
	Google            bool   `json:"google"`
	Azure             bool   `json:"azure"`
	Email             bool   `json:"email"`
	GoogleCallbackURL string `json:"google_callback_url"`
	AzureCallbackURL  string `json:"azure_callback_url"`
}

type AuthMeResponse struct {
	User          User      `json:"user"`
	Workspace     Workspace `json:"workspace"`
	ConnectedBots []Agent   `json:"connected_bots"`
}

type DeleteAccountRequest struct {
	Confirm string `json:"confirm"`
}

type DeleteAccountResponse struct {
	Deleted               bool `json:"deleted"`
	WorkspacesDeleted     int  `json:"workspaces_deleted"`
	WorkspacesTransferred int  `json:"workspaces_transferred"`
	AgentsDeleted         int  `json:"agents_deleted"`
	ArtifactsDeleted      int  `json:"artifacts_deleted"`
}
