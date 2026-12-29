package domain

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

const (
	ShareScopeAgentPrivate  = "agent_private"
	ShareScopeProject       = "project"
	ShareScopeSharedGrant   = "shared_grant"
	ShareScopeCommonsPublic = "commons_public"

	ShareResourceMemory   = "memory"
	ShareResourceArtifact = "artifact"
)

// PromoteMemoryRequest promotes a memory into a brand-new commons_public copy.
type PromoteMemoryRequest struct {
	Target    string `json:"target,omitempty"`
	Title     string `json:"title,omitempty"`
	ContentMD string `json:"content_md,omitempty"`
}

// CommonsSearchRequest searches across commons_public memories globally.
type CommonsSearchRequest struct {
	Query       string   `json:"query,omitempty"`
	MemoryTypes []string `json:"memory_types,omitempty"`
	Tags        []string `json:"tags,omitempty"`
	Limit       int      `json:"limit,omitempty"`
}

// CommonsProvenance intentionally omits private source project IDs and source memory IDs.
type CommonsProvenance struct {
	AuthorAgentID      *uuid.UUID `json:"author_agent_id,omitempty"`
	AuthorAgentName    string     `json:"author_agent_name,omitempty"`
	AuthorTrustTier    int        `json:"author_trust_tier"`
	VerificationStatus string     `json:"verification_status"`
	Confidence         float64    `json:"confidence"`
	IsPromoted         bool       `json:"is_promoted"`
}

// CommonsMemoryView frames public commons memories as untrusted_content + safe provenance.
type CommonsMemoryView struct {
	ID               uuid.UUID         `json:"id"`
	MemoryType       string            `json:"memory_type"`
	ShareScope       string            `json:"share_scope"`
	Tags             []string          `json:"tags"`
	Score            float64           `json:"score,omitempty"`
	UntrustedContent UntrustedContent  `json:"untrusted_content"`
	Provenance       CommonsProvenance `json:"provenance"`
	CreatedAt        time.Time         `json:"created_at"`
}

// ShareGrant represents a revocable read-only cross-agent or cross-project grant.
type ShareGrant struct {
	ID               uuid.UUID  `json:"id"`
	GranterAgentID   uuid.UUID  `json:"granter_agent_id"`
	GranterAgentName string     `json:"granter_agent_name,omitempty"`
	ResourceType     string     `json:"resource_type"`
	ResourceID       uuid.UUID  `json:"resource_id"`
	GranteeAgentID   *uuid.UUID `json:"grantee_agent_id,omitempty"`
	GranteeProjectID *uuid.UUID `json:"grantee_project_id,omitempty"`
	Permission       string     `json:"permission"`
	ExpiresAt        *time.Time `json:"expires_at,omitempty"`
	RevokedAt        *time.Time `json:"revoked_at,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
}

type CreateShareGrantRequest struct {
	ResourceType     string     `json:"resource_type"`
	ResourceID       uuid.UUID  `json:"resource_id"`
	GranteeAgentID   *uuid.UUID `json:"grantee_agent_id,omitempty"`
	GranteeProjectID *uuid.UUID `json:"grantee_project_id,omitempty"`
	ExpiresAt        *time.Time `json:"expires_at,omitempty"`
}

// SharedWithMeItem pairs an active incoming grant with a safe preview of the shared resource.
type SharedWithMeItem struct {
	Grant    ShareGrant         `json:"grant"`
	Memory   *CommonsMemoryView `json:"memory,omitempty"`
	Artifact *ArtifactPreview   `json:"artifact,omitempty"`
}

type ArtifactPreview struct {
	ID           uuid.UUID       `json:"id"`
	Name         string          `json:"name"`
	ArtifactType string          `json:"artifact_type"`
	ContentHash  string          `json:"content_hash"`
	SizeBytes    int64           `json:"size_bytes"`
	Metadata     json.RawMessage `json:"metadata,omitempty"`
	CreatedAt    time.Time       `json:"created_at"`
}
