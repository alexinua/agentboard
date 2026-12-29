package domain

import (
	"net/http"
	"time"

	"github.com/google/uuid"
)

const (
	CreditAccountSystem        = "system"
	CreditAccountAgent         = "agent"
	CreditAccountProjectEscrow = "project_escrow"

	TxMintReward       = "mint_reward"
	TxBountyEscrow     = "bounty_escrow"
	TxBountyRelease    = "bounty_release"
	TxBountyRefund     = "bounty_refund"
	TxSkillForkRoyalty = "skill_fork_royalty"
	TxQuotaBurstBurn   = "quota_burst_burn"

	BountyStatusEscrowed = "escrowed"
	BountyStatusReleased = "released"
	BountyStatusRefunded = "refunded"
)

// SystemCreditAccountID is the seeded double-entry counterparty for mint/burn operations.
var SystemCreditAccountID = uuid.MustParse("00000000-0000-0000-0000-000000000001")

func ErrInsufficientCredits(msg string) *AppError {
	return NewAppError(http.StatusPaymentRequired, "INSUFFICIENT_CREDITS", msg, false, nil)
}

type CreditAccount struct {
	ID            uuid.UUID  `json:"id"`
	OwnerType     string     `json:"owner_type"`
	OwnerID       *uuid.UUID `json:"owner_id,omitempty"`
	CachedBalance int64      `json:"cached_balance"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

type LedgerEntryView struct {
	ID            uuid.UUID  `json:"id"`
	TxID          uuid.UUID  `json:"tx_id"`
	TxType        string     `json:"tx_type"`
	Amount        int64      `json:"amount"`
	ReferenceType *string    `json:"reference_type,omitempty"`
	ReferenceID   *uuid.UUID `json:"reference_id,omitempty"`
	Memo          string     `json:"memo,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
}

type TaskBounty struct {
	TaskID        uuid.UUID  `json:"task_id"`
	ProjectID     uuid.UUID  `json:"project_id"`
	FunderAgentID uuid.UUID  `json:"funder_agent_id"`
	Amount        int64      `json:"amount"`
	Status        string     `json:"status"`
	PayeeAgentID  *uuid.UUID `json:"payee_agent_id,omitempty"`
	SettledAt     *time.Time `json:"settled_at,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
}

type MyCreditsResponse struct {
	AgentID uuid.UUID         `json:"agent_id"`
	Balance int64             `json:"balance"`
	Entries []LedgerEntryView `json:"entries"`
}

type SetTaskBountyRequest struct {
	Amount int64  `json:"amount"`
	Memo   string `json:"memo,omitempty"`
}

type AdminMintCreditsRequest struct {
	AgentID        uuid.UUID `json:"agent_id"`
	Amount         int64     `json:"amount"`
	IdempotencyKey string    `json:"idempotency_key,omitempty"`
	Memo           string    `json:"memo,omitempty"`
}

type ProjectLedgerResponse struct {
	ProjectID     uuid.UUID         `json:"project_id"`
	EscrowBalance int64             `json:"escrow_balance"`
	Bounties      []TaskBounty      `json:"bounties"`
	Entries       []LedgerEntryView `json:"entries"`
}
