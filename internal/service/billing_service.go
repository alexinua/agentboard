package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/agent-commons/agent-commons/internal/domain"
	"github.com/agent-commons/agent-commons/internal/security"
	"github.com/agent-commons/agent-commons/internal/store"
)

type BillingService struct {
	billing    *store.BillingStore
	publicBase string
}

func NewBillingService(billing *store.BillingStore, publicBaseURL string) *BillingService {
	return &BillingService{
		billing:    billing,
		publicBase: strings.TrimRight(strings.TrimSpace(publicBaseURL), "/"),
	}
}

func generateHumanInviteCode() (string, error) {
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	h := strings.ToUpper(hex.EncodeToString(b))
	return "HUM-" + h[:4] + "-" + h[4:], nil
}

func (s *BillingService) ListPlans(ctx context.Context) ([]domain.BillingPlan, error) {
	return s.billing.ListPlans(ctx)
}

func (s *BillingService) requireWorkspaceAccess(ctx context.Context, ac *security.AuthContext, workspaceID uuid.UUID, requireAdmin bool) error {
	if ac == nil {
		return domain.ErrUnauthorized("AUTH_REQUIRED", "authentication required")
	}
	if ac.IsAdmin {
		return nil
	}
	if ac.User == nil {
		return domain.ErrForbidden("USER_REQUIRED", "a human workspace session is required")
	}
	role, err := s.billing.GetWorkspaceMemberRole(ctx, workspaceID, ac.User.ID)
	if err != nil {
		return err
	}
	if role == "" {
		return domain.ErrNotFound("WORKSPACE_NOT_FOUND", "workspace not found")
	}
	if requireAdmin && role != domain.MemberRoleOwner && role != domain.MemberRoleAdmin {
		return domain.ErrForbidden("INSUFFICIENT_ROLE", "workspace owner or admin role is required")
	}
	return nil
}

func (s *BillingService) GetWorkspaceBilling(ctx context.Context, ac *security.AuthContext, workspaceID uuid.UUID) (domain.WorkspaceBillingResponse, error) {
	if err := s.requireWorkspaceAccess(ctx, ac, workspaceID, false); err != nil {
		return domain.WorkspaceBillingResponse{}, err
	}
	sub, plan, err := s.billing.EnsureSubscription(ctx, workspaceID)
	if err != nil {
		return domain.WorkspaceBillingResponse{}, err
	}
	usage, err := s.billing.GetWorkspaceUsage(ctx, workspaceID)
	if err != nil {
		return domain.WorkspaceBillingResponse{}, err
	}
	return domain.WorkspaceBillingResponse{
		WorkspaceID:  workspaceID,
		Plan:         plan,
		Subscription: sub,
		Usage:        usage,
	}, nil
}

func (s *BillingService) UpdateBillingProfile(ctx context.Context, ac *security.AuthContext, workspaceID uuid.UUID, req domain.UpdateBillingProfileRequest) (domain.WorkspaceSubscription, error) {
	if err := s.requireWorkspaceAccess(ctx, ac, workspaceID, true); err != nil {
		return domain.WorkspaceSubscription{}, err
	}
	return s.billing.UpdateBillingProfile(ctx, workspaceID, strings.TrimSpace(req.BillingEmail), strings.TrimSpace(req.TaxID))
}

func (s *BillingService) AdminSetPlan(ctx context.Context, ac *security.AuthContext, workspaceID uuid.UUID, req domain.AdminSetWorkspacePlanRequest) (domain.WorkspaceBillingResponse, error) {
	if ac == nil || !ac.IsAdmin {
		return domain.WorkspaceBillingResponse{}, domain.ErrForbidden("ADMIN_REQUIRED", "X-Admin-Key is required to change workspace plan manually")
	}
	sub, plan, err := s.billing.SetWorkspacePlan(ctx, workspaceID, strings.TrimSpace(req.PlanCode), strings.TrimSpace(req.Status))
	if err != nil {
		return domain.WorkspaceBillingResponse{}, err
	}
	usage, err := s.billing.GetWorkspaceUsage(ctx, workspaceID)
	if err != nil {
		return domain.WorkspaceBillingResponse{}, err
	}
	return domain.WorkspaceBillingResponse{
		WorkspaceID:  workspaceID,
		Plan:         plan,
		Subscription: sub,
		Usage:        usage,
	}, nil
}

func (s *BillingService) CheckProjectQuota(ctx context.Context, workspaceID uuid.UUID) error {
	_, plan, err := s.billing.EnsureSubscription(ctx, workspaceID)
	if err != nil {
		return err
	}
	if plan.MaxProjects <= 0 {
		return nil
	}
	usage, err := s.billing.GetWorkspaceUsage(ctx, workspaceID)
	if err != nil {
		return err
	}
	if usage.ProjectsUsed >= plan.MaxProjects {
		return domain.ErrPlanLimitExceeded("workspace reached plan project limit; upgrade plan to create more projects")
	}
	return nil
}

func (s *BillingService) ListMembers(ctx context.Context, ac *security.AuthContext, workspaceID uuid.UUID) ([]domain.WorkspaceMemberView, error) {
	if err := s.requireWorkspaceAccess(ctx, ac, workspaceID, false); err != nil {
		return nil, err
	}
	return s.billing.ListWorkspaceMembers(ctx, workspaceID)
}

func (s *BillingService) CreateMemberInvite(ctx context.Context, ac *security.AuthContext, workspaceID uuid.UUID, req domain.CreateMemberInviteRequest) (domain.MemberInviteResponse, error) {
	if err := s.requireWorkspaceAccess(ctx, ac, workspaceID, true); err != nil {
		return domain.MemberInviteResponse{}, err
	}
	role := strings.TrimSpace(req.Role)
	if role == "" {
		role = domain.MemberRoleMember
	}
	switch role {
	case domain.MemberRoleAdmin, domain.MemberRoleMember, domain.MemberRoleObserver:
	default:
		return domain.MemberInviteResponse{}, domain.ErrValidation("INVALID_ROLE", "role must be admin, member, or observer")
	}
	maxUses := req.MaxUses
	if maxUses <= 0 || maxUses > 50 {
		maxUses = 1
	}
	hours := req.ExpiresInHours
	if hours <= 0 || hours > 720 {
		hours = 168
	}
	code, err := generateHumanInviteCode()
	if err != nil {
		return domain.MemberInviteResponse{}, err
	}
	expiresAt := time.Now().Add(time.Duration(hours) * time.Hour)
	var invitedBy *uuid.UUID
	if ac.User != nil {
		id := ac.User.ID
		invitedBy = &id
	}
	id, err := s.billing.CreateMemberInvite(
		ctx, workspaceID, strings.ToLower(strings.TrimSpace(req.InvitedEmail)),
		role, security.HashInviteCode(code), invitedBy, maxUses, expiresAt,
	)
	if err != nil {
		return domain.MemberInviteResponse{}, err
	}
	joinURL := "/join/" + code
	if s.publicBase != "" {
		joinURL = s.publicBase + joinURL
	}
	return domain.MemberInviteResponse{
		ID:           id,
		WorkspaceID:  workspaceID,
		InvitedEmail: strings.ToLower(strings.TrimSpace(req.InvitedEmail)),
		Role:         role,
		InviteCode:   code,
		JoinURL:      joinURL,
		MaxUses:      maxUses,
		ExpiresAt:    expiresAt,
	}, nil
}

func (s *BillingService) AcceptMemberInvite(ctx context.Context, ac *security.AuthContext, code string) (uuid.UUID, string, error) {
	if ac == nil || ac.User == nil {
		return uuid.Nil, "", domain.ErrUnauthorized("USER_REQUIRED", "sign in with Google or Email to accept a teammate invite")
	}
	cleaned := strings.ToUpper(strings.TrimSpace(code))
	if cleaned == "" {
		return uuid.Nil, "", domain.ErrValidation("INVITE_CODE_REQUIRED", "invite code is required")
	}
	var consoleAgentID *uuid.UUID
	if ac.Agent != nil {
		id := ac.Agent.ID
		consoleAgentID = &id
	}
	return s.billing.AcceptMemberInvite(ctx, security.HashInviteCode(cleaned), ac.User.ID, strings.ToLower(strings.TrimSpace(ac.User.Email)), consoleAgentID)
}

func (s *BillingService) RemoveMember(ctx context.Context, ac *security.AuthContext, workspaceID, userID uuid.UUID) error {
	if err := s.requireWorkspaceAccess(ctx, ac, workspaceID, true); err != nil {
		return err
	}
	return s.billing.RemoveWorkspaceMember(ctx, workspaceID, userID)
}
