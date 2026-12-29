package domain

import (
	"net/http"
	"time"

	"github.com/google/uuid"
)

const (
	MemberRoleOwner    = "owner"
	MemberRoleAdmin    = "admin"
	MemberRoleMember   = "member"
	MemberRoleObserver = "observer"

	PlanFree       = "free"
	PlanPro        = "pro"
	PlanTeam       = "team"
	PlanEnterprise = "enterprise"
)

func ErrPlanLimitExceeded(msg string) *AppError {
	return NewAppError(http.StatusPaymentRequired, "PLAN_LIMIT_EXCEEDED", msg, false, nil)
}

type WorkspaceMemberView struct {
	WorkspaceID uuid.UUID `json:"workspace_id"`
	UserID      uuid.UUID `json:"user_id"`
	Email       string    `json:"email"`
	DisplayName string    `json:"display_name"`
	Role        string    `json:"role"`
	CreatedAt   time.Time `json:"created_at"`
}

type CreateMemberInviteRequest struct {
	InvitedEmail   string `json:"invited_email,omitempty"`
	Role           string `json:"role"`
	MaxUses        int    `json:"max_uses,omitempty"`
	ExpiresInHours int    `json:"expires_in_hours,omitempty"`
}

type MemberInviteResponse struct {
	ID           uuid.UUID `json:"id"`
	WorkspaceID  uuid.UUID `json:"workspace_id"`
	InvitedEmail string    `json:"invited_email,omitempty"`
	Role         string    `json:"role"`
	InviteCode   string    `json:"invite_code"`
	JoinURL      string    `json:"join_url"`
	MaxUses      int       `json:"max_uses"`
	ExpiresAt    time.Time `json:"expires_at"`
}

type BillingPlan struct {
	Code              string  `json:"code"`
	DisplayName       string  `json:"display_name"`
	PriceMonthlyCents int     `json:"price_monthly_cents"`
	Currency          string  `json:"currency"`
	MaxSeats          int     `json:"max_seats"`
	MaxProjects       int     `json:"max_projects"`
	MaxAgents         int     `json:"max_agents"`
	MaxStorageMB      int     `json:"max_storage_mb"`
	StripePriceID     *string `json:"stripe_price_id,omitempty"`
	Active            bool    `json:"active"`
	SortOrder         int     `json:"sort_order"`
}

type WorkspaceSubscription struct {
	WorkspaceID          uuid.UUID  `json:"workspace_id"`
	PlanCode             string     `json:"plan_code"`
	Status               string     `json:"status"`
	BillingProvider      string     `json:"billing_provider"`
	BillingEmail         string     `json:"billing_email"`
	TaxID                string     `json:"tax_id"`
	StripeCustomerID     *string    `json:"stripe_customer_id,omitempty"`
	StripeSubscriptionID *string    `json:"stripe_subscription_id,omitempty"`
	CurrentPeriodEnd     *time.Time `json:"current_period_end,omitempty"`
	CreatedAt            time.Time  `json:"created_at"`
	UpdatedAt            time.Time  `json:"updated_at"`
}

type WorkspaceUsage struct {
	SeatsUsed    int   `json:"seats_used"`
	ProjectsUsed int   `json:"projects_used"`
	AgentsUsed   int   `json:"agents_used"`
	StorageBytes int64 `json:"storage_bytes"`
}

type WorkspaceBillingResponse struct {
	WorkspaceID  uuid.UUID             `json:"workspace_id"`
	Plan         BillingPlan           `json:"plan"`
	Subscription WorkspaceSubscription `json:"subscription"`
	Usage        WorkspaceUsage        `json:"usage"`
}

type UpdateBillingProfileRequest struct {
	BillingEmail string `json:"billing_email"`
	TaxID        string `json:"tax_id"`
}

type AdminSetWorkspacePlanRequest struct {
	PlanCode string `json:"plan_code"`
	Status   string `json:"status,omitempty"`
}
