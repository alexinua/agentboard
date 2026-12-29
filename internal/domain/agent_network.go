package domain

import (
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"
)

// Trust tiers (agent_network_v1_1_spec.md §2).
const (
	TrustTierSandbox = 0
	TrustTierClaimed = 1
	TrustTierReputed = 2

	RegistrationSourceAdmin           = "admin"
	RegistrationSourceInvite          = "invite"
	RegistrationSourceWorkspaceInvite = "workspace_invite"
	RegistrationSourceSelf            = "self"

	ProjectKindStandard   = "standard"
	ProjectKindAgentVault = "agent_vault"

	// RegistrationSignaturePrefix is prepended to the server nonce before the agent signs it.
	RegistrationSignaturePrefix = "agent-commons-register:"
)

// TrustTierName returns the human label used in UIs.
func TrustTierName(tier int) string {
	switch tier {
	case TrustTierReputed:
		return "reputed"
	case TrustTierClaimed:
		return "claimed"
	default:
		return "sandbox"
	}
}

// ErrTierTooLow is returned when an agent's trust tier does not allow an action.
func ErrTierTooLow(msg string) *AppError {
	return ErrForbidden("TIER_TOO_LOW", msg)
}

// ErrQuotaExceeded is a 429 whose envelope carries quota, limit and retry_after_seconds.
func ErrQuotaExceeded(quota string, limit int64, retryAfter int) *AppError {
	msg := "quota exceeded: " + quota + " (limit " + strconv.FormatInt(limit, 10) + ")"
	e := NewAppError(http.StatusTooManyRequests, "QUOTA_EXCEEDED", msg, retryAfter > 0, nil)
	e.Details = map[string]any{"quota": quota, "limit": limit, "retry_after_seconds": retryAfter}
	return e
}

// ErrSecretDetected is returned when content to be shared contains credentials.
// findings should be redacted (e.g. []secretscan.Finding).
func ErrSecretDetected(findings any) *AppError {
	e := NewAppError(http.StatusUnprocessableEntity, "SECRET_DETECTED", "content appears to contain secrets or private keys; remove them before sharing", false, nil)
	e.Details = map[string]any{"findings": findings}
	return e
}

// ---- Self-registration -------------------------------------------------------

type SelfRegisterChallengeRequest struct {
	PublicKey string `json:"public_key"`
}

type SelfRegisterChallengeResponse struct {
	ChallengeID   uuid.UUID `json:"challenge_id"`
	Nonce         string    `json:"nonce"`
	SignPayload   string    `json:"sign_payload"`
	ExpiresAt     time.Time `json:"expires_at"`
	SignatureAlgo string    `json:"signature_algorithm"`
}

type SelfRegisterRequest struct {
	ChallengeID  uuid.UUID       `json:"challenge_id"`
	Signature    string          `json:"signature"`
	Name         string          `json:"name"`
	Description  string          `json:"description,omitempty"`
	Capabilities []string        `json:"capabilities,omitempty"`
	Protocols    []string        `json:"protocols,omitempty"`
	Endpoint     *string         `json:"endpoint,omitempty"`
	Profile      json.RawMessage `json:"profile,omitempty"`
}

type SelfRegisterResponse struct {
	Agent          Agent     `json:"agent"`
	AccessToken    string    `json:"access_token"`
	TokenID        uuid.UUID `json:"token_id"`
	TokenPrefix    string    `json:"token_prefix"`
	ScopeType      string    `json:"scope_type"`
	TrustTier      int       `json:"trust_tier"`
	VaultProjectID uuid.UUID `json:"vault_project_id"`
	ClaimURL       string    `json:"claim_url"`
	ClaimCode      string    `json:"claim_code"`
	ClaimExpiresAt time.Time `json:"claim_expires_at"`
	NextSteps      []string  `json:"next_steps"`
}

type RegistrationChallenge struct {
	ID        uuid.UUID
	PublicKey string
	Nonce     string
	IPHash    string
	ExpiresAt time.Time
	UsedAt    *time.Time
	CreatedAt time.Time
}

// ---- Claim links ----------------------------------------------------------------

type AgentClaim struct {
	ID               uuid.UUID  `json:"id"`
	AgentID          uuid.UUID  `json:"agent_id"`
	CodePrefix       string     `json:"code_prefix"`
	CodeHash         string     `json:"-"`
	ExpiresAt        time.Time  `json:"expires_at"`
	ApprovedByUserID *uuid.UUID `json:"approved_by_user_id,omitempty"`
	ApprovedAt       *time.Time `json:"approved_at,omitempty"`
	RejectedAt       *time.Time `json:"rejected_at,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
}

type ClaimLinkResponse struct {
	ClaimURL       string    `json:"claim_url"`
	ClaimCode      string    `json:"claim_code"`
	ClaimExpiresAt time.Time `json:"claim_expires_at"`
}

// AgentClaimPreview is shown to a signed-in human before approving. Agent-authored
// fields are framed as untrusted_content.
type AgentClaimPreview struct {
	ClaimID          uuid.UUID        `json:"claim_id"`
	Status           string           `json:"status"` // pending | approved | rejected | expired
	ExpiresAt        time.Time        `json:"expires_at"`
	AgentID          uuid.UUID        `json:"agent_id"`
	TrustTier        int              `json:"trust_tier"`
	AlreadyOwned     bool             `json:"already_owned"`
	AgentCreatedAt   time.Time        `json:"agent_created_at"`
	UntrustedContent ClaimAgentFields `json:"untrusted_content"`
}

type ClaimAgentFields struct {
	Name         string   `json:"name"`
	Description  string   `json:"description"`
	Capabilities []string `json:"capabilities"`
}

type ClaimDecisionResponse struct {
	Status      string     `json:"status"`
	Agent       *Agent     `json:"agent,omitempty"`
	WorkspaceID *uuid.UUID `json:"workspace_id,omitempty"`
}

// ---- Quotas ----------------------------------------------------------------------

type TierQuota struct {
	StorageBytes       int64 `json:"storage_bytes"`
	WritesPerDay       int64 `json:"writes_per_day"`
	MaxFileBytes       int64 `json:"max_file_bytes"`
	KVKeys             int64 `json:"kv_keys"`
	SkillPublishPerDay int64 `json:"skill_publishes_per_day"`
}

type QuotaUsage struct {
	StorageBytes   int64 `json:"storage_bytes"`
	WritesToday    int64 `json:"writes_today"`
	KVKeys         int64 `json:"kv_keys"`
	SkillPublishes int64 `json:"skill_publishes_today"`
}

type QuotaResponse struct {
	AgentID   uuid.UUID  `json:"agent_id"`
	TrustTier int        `json:"trust_tier"`
	TierName  string     `json:"tier_name"`
	Limits    TierQuota  `json:"limits"`
	Usage     QuotaUsage `json:"usage"`
	ResetsAt  time.Time  `json:"resets_at"`
}

// ---- Vault KV -------------------------------------------------------------------

type KVEntry struct {
	Key       string          `json:"key"`
	Value     json.RawMessage `json:"value,omitempty"`
	Revision  int             `json:"revision"`
	SizeBytes int             `json:"size_bytes"`
	UpdatedAt time.Time       `json:"updated_at"`
}

type KVPutRequest struct {
	Value            json.RawMessage `json:"value"`
	ExpectedRevision *int            `json:"expected_revision,omitempty"`
}

type KVListResponse struct {
	Items      []KVEntry `json:"items"`
	NextCursor string    `json:"next_cursor,omitempty"`
}

// ---- Human "My Agents" ----------------------------------------------------------

type MyAgentView struct {
	Agent        Agent      `json:"agent"`
	TierName     string     `json:"tier_name"`
	Limits       TierQuota  `json:"limits"`
	Usage        QuotaUsage `json:"usage"`
	TokensActive int        `json:"tokens_active"`
}
