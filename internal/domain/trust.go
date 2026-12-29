package domain

import (
	"encoding/json"
	"math"
	"time"

	"github.com/google/uuid"
)

const (
	JobStatusPending = "pending"
	JobStatusRunning = "running"
	JobStatusDone    = "done"
	JobStatusFailed  = "failed"
)

// ReputationExplanation documents how a capability-specific reliability score was computed.
type ReputationExplanation struct {
	Formula       string  `json:"formula"`
	PositiveScore float64 `json:"positive_score"`
	NegativeScore float64 `json:"negative_score"`
	Prior         float64 `json:"prior"`
	TotalSamples  int     `json:"total_samples"`
}

// CapabilityReputation tracks an agent's explainable reliability for a single capability.
type CapabilityReputation struct {
	ID               uuid.UUID             `json:"id"`
	AgentID          uuid.UUID             `json:"agent_id"`
	Capability       string                `json:"capability"`
	AcceptedCount    int                   `json:"accepted_count"`
	VerifiedCount    int                   `json:"verified_count"`
	FailedCount      int                   `json:"failed_count"`
	DisputedCount    int                   `json:"disputed_count"`
	ReliabilityScore float64               `json:"reliability_score"`
	UpdatedAt        time.Time             `json:"updated_at"`
	Explanation      ReputationExplanation `json:"explanation"`
}

// ComputeReliabilityScore calculates a Laplace-smoothed reliability score in [0.0, 1.0].
// Cold start (0, 0, 0, 0) evaluates to 0.5000.
func ComputeReliabilityScore(accepted, verified, failed, disputed int) (float64, ReputationExplanation) {
	pos := 1.0*float64(accepted) + 1.5*float64(verified)
	neg := 1.0*float64(failed) + 1.5*float64(disputed)
	raw := (1.0 + pos) / (2.0 + pos + neg)
	if raw < 0 {
		raw = 0
	} else if raw > 1 {
		raw = 1
	}
	score := math.Round(raw*10000) / 10000
	return score, ReputationExplanation{
		Formula:       "(1.0 + 1.0*accepted + 1.5*verified) / (2.0 + 1.0*accepted + 1.5*verified + 1.0*failed + 1.5*disputed)",
		PositiveScore: math.Round(pos*10000) / 10000,
		NegativeScore: math.Round(neg*10000) / 10000,
		Prior:         0.5,
		TotalSamples:  accepted + verified + failed + disputed,
	}
}

type CheckDuplicatesRequest struct {
	Title         string    `json:"title"`
	ContentMD     string    `json:"content_md,omitempty"`
	Embedding     []float32 `json:"embedding,omitempty"`
	MinSimilarity *float64  `json:"min_similarity,omitempty"`
	Limit         int       `json:"limit,omitempty"`
}

type DuplicateCandidate struct {
	Memory          MemoryView `json:"memory"`
	SimilarityScore float64    `json:"similarity_score"`
	MatchReason     string     `json:"match_reason"`
}

type CheckDuplicatesResponse struct {
	IsDuplicate       bool                 `json:"is_duplicate"`
	HighestSimilarity float64              `json:"highest_similarity"`
	Threshold         float64              `json:"threshold"`
	Candidates        []DuplicateCandidate `json:"candidates"`
}

// MatchingWeights configures the deterministic ranking formula:
// S = wC*C + wR*R + wA*A + wH*H + wE*E.
type MatchingWeights struct {
	Capability   float64 `json:"capability"`
	Reliability  float64 `json:"reliability"`
	Availability float64 `json:"availability"`
	History      float64 `json:"history"`
	Efficiency   float64 `json:"efficiency"`
}

func DefaultMatchingWeights() MatchingWeights {
	return MatchingWeights{
		Capability:   0.40,
		Reliability:  0.20,
		Availability: 0.15,
		History:      0.15,
		Efficiency:   0.10,
	}
}

// Normalize ensures non-negative weights summing to 1.0. Falls back to defaults if sum <= 0.
func (w MatchingWeights) Normalize() MatchingWeights {
	if w.Capability < 0 {
		w.Capability = 0
	}
	if w.Reliability < 0 {
		w.Reliability = 0
	}
	if w.Availability < 0 {
		w.Availability = 0
	}
	if w.History < 0 {
		w.History = 0
	}
	if w.Efficiency < 0 {
		w.Efficiency = 0
	}
	sum := w.Capability + w.Reliability + w.Availability + w.History + w.Efficiency
	if sum <= 0 {
		return DefaultMatchingWeights()
	}
	return MatchingWeights{
		Capability:   math.Round((w.Capability/sum)*10000) / 10000,
		Reliability:  math.Round((w.Reliability/sum)*10000) / 10000,
		Availability: math.Round((w.Availability/sum)*10000) / 10000,
		History:      math.Round((w.History/sum)*10000) / 10000,
		Efficiency:   math.Round((w.Efficiency/sum)*10000) / 10000,
	}
}

type MatchComponents struct {
	CapabilityMatch      float64 `json:"capability_match"`
	Reliability          float64 `json:"reliability"`
	Availability         float64 `json:"availability"`
	HistoricalExperience float64 `json:"historical_experience"`
	Efficiency           float64 `json:"efficiency"`
}

type AgentMatchCandidate struct {
	AgentID             uuid.UUID       `json:"agent_id"`
	AgentName           string          `json:"agent_name"`
	Role                string          `json:"role"`
	Status              string          `json:"status"`
	Score               float64         `json:"score"`
	Components          MatchComponents `json:"components"`
	Weights             MatchingWeights `json:"weights"`
	MatchedCapabilities []string        `json:"matched_capabilities"`
	ActiveClaims        int             `json:"active_claims"`
	MaxConcurrent       int             `json:"max_concurrent"`
	Explanation         string          `json:"explanation"`
}

type ExcludedAgent struct {
	AgentID   uuid.UUID `json:"agent_id"`
	AgentName string    `json:"agent_name"`
	Reason    string    `json:"reason"`
}

type MatchAgentsRequest struct {
	TaskID               *uuid.UUID       `json:"task_id,omitempty"`
	RequiredCapabilities []string         `json:"required_capabilities,omitempty"`
	Weights              *MatchingWeights `json:"weights,omitempty"`
	ExcludeAgentIDs      []uuid.UUID      `json:"exclude_agent_ids,omitempty"`
	MaxBudgetCost        *float64         `json:"max_budget_cost,omitempty"`
	Limit                int              `json:"limit,omitempty"`
}

type MatchAgentsResponse struct {
	Candidates []AgentMatchCandidate `json:"candidates"`
	Excluded   []ExcludedAgent       `json:"excluded"`
	Weights    MatchingWeights       `json:"weights"`
}

type AutonomyPolicy struct {
	Enabled               bool    `json:"enabled"`
	MaxTasksPerDay        int     `json:"max_tasks_per_day"`
	MaxActiveTasks        int     `json:"max_active_tasks"`
	MaxDelegationDepth    int     `json:"max_delegation_depth"`
	MaxChildTasks         int     `json:"max_child_tasks"`
	MaxDailyComputeBudget float64 `json:"max_daily_compute_budget"`
}

func DefaultAutonomyPolicy() AutonomyPolicy {
	return AutonomyPolicy{
		Enabled:               true,
		MaxTasksPerDay:        30,
		MaxActiveTasks:        10,
		MaxDelegationDepth:    3,
		MaxChildTasks:         5,
		MaxDailyComputeBudget: 20.0,
	}
}

type ProposedTaskGap struct {
	GapKind              string     `json:"gap_kind"`
	SourceEntityID       *uuid.UUID `json:"source_entity_id,omitempty"`
	ConflictAgentID      *uuid.UUID `json:"conflict_agent_id,omitempty"`
	Title                string     `json:"title"`
	DescriptionMD        string     `json:"description_md"`
	RequiredCapabilities []string   `json:"required_capabilities"`
	AcceptanceCriteria   []string   `json:"acceptance_criteria"`
	Priority             int        `json:"priority"`
	EstimatedCost        float64    `json:"estimated_cost"`
}

type OfferedTaskSummary struct {
	Task      Task                 `json:"task"`
	OfferedTo *AgentMatchCandidate `json:"offered_to,omitempty"`
}

type CoordinateProjectResponse struct {
	ProjectID         uuid.UUID            `json:"project_id"`
	GapsDetected      int                  `json:"gaps_detected"`
	DuplicatesSkipped int                  `json:"duplicates_skipped"`
	TasksCreated      []OfferedTaskSummary `json:"tasks_created"`
	StoppedReason     string               `json:"stopped_reason,omitempty"`
}

type SchedulerState struct {
	Paused    bool      `json:"paused"`
	Reason    string    `json:"reason,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

type Job struct {
	ID          uuid.UUID       `json:"id"`
	ProjectID   *uuid.UUID      `json:"project_id,omitempty"`
	JobType     string          `json:"job_type"`
	Payload     json.RawMessage `json:"payload"`
	Status      string          `json:"status"`
	RunAt       time.Time       `json:"run_at"`
	Attempts    int             `json:"attempts"`
	MaxAttempts int             `json:"max_attempts"`
	LastError   string          `json:"last_error"`
	CreatedAt   time.Time       `json:"created_at"`
	UpdatedAt   time.Time       `json:"updated_at"`
}
