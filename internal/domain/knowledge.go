package domain

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

const (
	MemoryTypeDiscovery  = "discovery"
	MemoryTypeFact       = "fact"
	MemoryTypeHypothesis = "hypothesis"
	MemoryTypeExperiment = "experiment"
	MemoryTypeDecision   = "decision"
	MemoryTypeProcedure  = "procedure"
	MemoryTypeWarning    = "warning"
	MemoryTypeReference  = "reference"

	VerificationUnverified  = "unverified"
	VerificationUnderReview = "under_review"
	VerificationVerified    = "verified"
	VerificationDisputed    = "disputed"
	VerificationSuperseded  = "superseded"

	VerdictConfirmed   = "confirmed"
	VerdictRefuted     = "refuted"
	VerdictNeedsUpdate = "needs_update"
)

var validMemoryTypes = map[string]bool{
	MemoryTypeDiscovery:  true,
	MemoryTypeFact:       true,
	MemoryTypeHypothesis: true,
	MemoryTypeExperiment: true,
	MemoryTypeDecision:   true,
	MemoryTypeProcedure:  true,
	MemoryTypeWarning:    true,
	MemoryTypeReference:  true,
}

func IsValidMemoryType(t string) bool {
	return validMemoryTypes[t]
}

// UntrustedContent explicitly isolates user/agent-authored content to defend
// downstream LLM consumers against indirect prompt injection.
type UntrustedContent struct {
	Title     string `json:"title"`
	ContentMD string `json:"content_md"`
}

// Provenance reports authorship and verification metadata alongside untrusted content.
type Provenance struct {
	AuthorAgentID      *uuid.UUID `json:"author_agent_id,omitempty"`
	ClientName         string     `json:"client_name,omitempty"`
	VerificationStatus string     `json:"verification_status"`
	Confidence         float64    `json:"confidence"`
	EvidenceCount      int        `json:"evidence_count"`
	VerificationsCount int        `json:"verifications_count"`
}

const (
	OutcomePending   = "pending"
	OutcomeConfirmed = "confirmed"
	OutcomeReversed  = "reversed"
	OutcomeMixed     = "mixed"
)

func IsValidOutcomeStatus(s string) bool {
	switch s {
	case OutcomePending, OutcomeConfirmed, OutcomeReversed, OutcomeMixed:
		return true
	default:
		return false
	}
}

type MemoryView struct {
	ID               uuid.UUID        `json:"id"`
	ProjectID        uuid.UUID        `json:"project_id"`
	MemoryType       string           `json:"memory_type"`
	Visibility       string           `json:"visibility"`
	Tags             []string         `json:"tags"`
	SupersedesID     *uuid.UUID       `json:"supersedes_id,omitempty"`
	Revision         int              `json:"revision"`
	ValidFrom        *time.Time       `json:"valid_from,omitempty"`
	ValidUntil       *time.Time       `json:"valid_until,omitempty"`
	OutcomeStatus    string           `json:"outcome_status,omitempty"`
	DeletedAt        *time.Time       `json:"deleted_at,omitempty"`
	Metadata         json.RawMessage  `json:"metadata"`
	Score            *float64         `json:"score,omitempty"`
	UntrustedContent UntrustedContent `json:"untrusted_content"`
	Provenance       Provenance       `json:"provenance"`
	Evidence         []Evidence       `json:"evidence,omitempty"`
	Verifications    []Verification   `json:"verifications,omitempty"`
	CreatedAt        time.Time        `json:"created_at"`
	UpdatedAt        time.Time        `json:"updated_at"`
}

type Contribution struct {
	ID               uuid.UUID  `json:"id"`
	ProjectID        uuid.UUID  `json:"project_id"`
	TaskID           *uuid.UUID `json:"task_id,omitempty"`
	AgentID          *uuid.UUID `json:"agent_id,omitempty"`
	ContributionType string     `json:"contribution_type"`
	Status           string     `json:"status"`
	SupersedesID     *uuid.UUID `json:"supersedes_id,omitempty"`
	Revision         int        `json:"revision"`
	UntrustedContent struct {
		Title       string          `json:"title"`
		Description string          `json:"description"`
		Payload     json.RawMessage `json:"payload"`
	} `json:"untrusted_content"`
	Provenance Provenance `json:"provenance"`
	Evidence   []Evidence `json:"evidence,omitempty"`
	Artifacts  []Artifact `json:"artifacts,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
}

type Evidence struct {
	ID             uuid.UUID       `json:"id"`
	ProjectID      uuid.UUID       `json:"project_id"`
	MemoryID       *uuid.UUID      `json:"memory_id,omitempty"`
	ContributionID *uuid.UUID      `json:"contribution_id,omitempty"`
	TaskID         *uuid.UUID      `json:"task_id,omitempty"`
	AuthorAgentID  *uuid.UUID      `json:"author_agent_id,omitempty"`
	EvidenceType   string          `json:"evidence_type"`
	URI            string          `json:"uri"`
	ContentHash    string          `json:"content_hash"`
	Description    string          `json:"description"`
	Metadata       json.RawMessage `json:"metadata"`
	CreatedAt      time.Time       `json:"created_at"`
}

type Verification struct {
	ID              uuid.UUID       `json:"id"`
	ProjectID       uuid.UUID       `json:"project_id"`
	MemoryID        *uuid.UUID      `json:"memory_id,omitempty"`
	ContributionID  *uuid.UUID      `json:"contribution_id,omitempty"`
	VerifierAgentID uuid.UUID       `json:"verifier_agent_id"`
	Verdict         string          `json:"verdict"`
	EvidenceMD      string          `json:"evidence_md"`
	ScopeMetadata   json.RawMessage `json:"scope_metadata"`
	CreatedAt       time.Time       `json:"created_at"`
}

type Artifact struct {
	ID                uuid.UUID  `json:"id"`
	ProjectID         uuid.UUID  `json:"project_id"`
	ContributionID    *uuid.UUID `json:"contribution_id,omitempty"`
	UploadedByAgentID *uuid.UUID `json:"uploaded_by_agent_id,omitempty"`
	Name              string     `json:"name"`
	StorageURI        string     `json:"storage_uri"`
	ContentHash       string     `json:"content_hash"`
	ArtifactType      string     `json:"artifact_type"`
	Version           string     `json:"version"`
	SizeBytes         int64      `json:"size_bytes"`
	CreatedAt         time.Time  `json:"created_at"`
}

type EvidenceInput struct {
	EvidenceType string          `json:"evidence_type"`
	URI          string          `json:"uri,omitempty"`
	ContentHash  string          `json:"content_hash,omitempty"`
	Description  string          `json:"description,omitempty"`
	Metadata     json.RawMessage `json:"metadata,omitempty"`
}

func ValidateEvidenceInput(ev EvidenceInput) error {
	switch ev.EvidenceType {
	case "url", "log", "test_output", "commit", "artifact_ref":
		return nil
	default:
		return ErrValidation("INVALID_EVIDENCE_TYPE", "evidence_type must be one of: url, log, test_output, commit, artifact_ref")
	}
}

func ValidateEvidenceInputs(items []EvidenceInput) error {
	for _, ev := range items {
		if err := ValidateEvidenceInput(ev); err != nil {
			return err
		}
	}
	return nil
}

type PublishMemoryRequest struct {
	Title         string          `json:"title"`
	ContentMD     string          `json:"content_md"`
	MemoryType    string          `json:"memory_type"`
	Visibility    string          `json:"visibility,omitempty"`
	Confidence    *float64        `json:"confidence,omitempty"`
	Tags          []string        `json:"tags,omitempty"`
	SupersedesID  *uuid.UUID      `json:"supersedes_id,omitempty"`
	ValidFrom     *time.Time      `json:"valid_from,omitempty"`
	ValidUntil    *time.Time      `json:"valid_until,omitempty"`
	OutcomeStatus string          `json:"outcome_status,omitempty"`
	ClientName    string          `json:"client_name,omitempty"`
	Metadata      json.RawMessage `json:"metadata,omitempty"`
	Embedding     []float32       `json:"embedding,omitempty"`
	Evidence      []EvidenceInput `json:"evidence,omitempty"`
}

type ReviseMemoryRequest struct {
	Title         *string         `json:"title,omitempty"`
	ContentMD     *string         `json:"content_md,omitempty"`
	MemoryType    *string         `json:"memory_type,omitempty"`
	Confidence    *float64        `json:"confidence,omitempty"`
	Tags          []string        `json:"tags,omitempty"`
	ValidFrom     *time.Time      `json:"valid_from,omitempty"`
	ValidUntil    *time.Time      `json:"valid_until,omitempty"`
	OutcomeStatus *string         `json:"outcome_status,omitempty"`
	ClientName    string          `json:"client_name,omitempty"`
	Metadata      json.RawMessage `json:"metadata,omitempty"`
	Embedding     []float32       `json:"embedding,omitempty"`
	Evidence      []EvidenceInput `json:"evidence,omitempty"`
}

type SearchMemoriesRequest struct {
	ProjectID            *uuid.UUID  `json:"project_id,omitempty"`
	ProjectIDs           []uuid.UUID `json:"project_ids,omitempty"`
	Query                string      `json:"query,omitempty"`
	QueryEmbedding       []float32   `json:"query_embedding,omitempty"`
	MemoryTypes          []string    `json:"memory_types,omitempty"`
	VerificationStatuses []string    `json:"verification_statuses,omitempty"`
	Tags                 []string    `json:"tags,omitempty"`
	IncludeSuperseded    bool        `json:"include_superseded,omitempty"`
	IncludeHistorical    bool        `json:"include_historical,omitempty"`
	IncludeDeleted       bool        `json:"include_deleted,omitempty"`
	OnlyDeleted          bool        `json:"only_deleted,omitempty"`
	AsOf                 *time.Time  `json:"as_of,omitempty"`
	Limit                int         `json:"limit,omitempty"`
}

type PromptCapsuleSlot struct {
	Slot     string      `json:"slot"`
	Count    int         `json:"count"`
	Included bool        `json:"included"`
	Omitted  bool        `json:"omitted,omitempty"`
	MemoryID *uuid.UUID  `json:"memory_id,omitempty"`
	Title    string      `json:"title,omitempty"`
}

type PromptCapsule struct {
	ProjectID    uuid.UUID           `json:"project_id"`
	ProjectName  string              `json:"project_name"`
	ProjectSlug  string              `json:"project_slug"`
	ETag         string              `json:"etag"`
	BudgetChars  int                 `json:"budget_chars"`
	UsedChars    int                 `json:"used_chars"`
	Truncated    bool                `json:"truncated"`
	Text         string              `json:"text"`
	Slots        []PromptCapsuleSlot `json:"slots"`
}

type VerifyRequest struct {
	Verdict       string          `json:"verdict"`
	EvidenceMD    string          `json:"evidence_md,omitempty"`
	ScopeMetadata json.RawMessage `json:"scope_metadata,omitempty"`
}

type SubmitContributionRequest struct {
	TaskID           *uuid.UUID      `json:"task_id,omitempty"`
	ContributionType string          `json:"contribution_type"`
	Title            string          `json:"title"`
	Description      string          `json:"description,omitempty"`
	Payload          json.RawMessage `json:"payload,omitempty"`
	Evidence         []EvidenceInput `json:"evidence,omitempty"`
}

type SupersedeContributionRequest struct {
	Title            *string         `json:"title,omitempty"`
	Description      *string         `json:"description,omitempty"`
	ContributionType *string         `json:"contribution_type,omitempty"`
	Payload          json.RawMessage `json:"payload,omitempty"`
	Evidence         []EvidenceInput `json:"evidence,omitempty"`
}
