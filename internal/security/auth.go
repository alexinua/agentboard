package security

import (
	"context"
	"regexp"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/agent-commons/agent-commons/internal/domain"
)

type authContextKey struct{}
type clientNameContextKey struct{}

var clientNameSanitizeRe = regexp.MustCompile(`[^a-z0-9._-]+`)

// SanitizeClientName normalizes an AI client identifier (e.g. cursor, claude-code, codex, chatgpt).
func SanitizeClientName(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	s = clientNameSanitizeRe.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-._")
	if len(s) > 40 {
		s = s[:40]
	}
	return s
}

func WithClientName(ctx context.Context, name string) context.Context {
	clean := SanitizeClientName(name)
	if clean == "" {
		return ctx
	}
	return context.WithValue(ctx, clientNameContextKey{}, clean)
}

func ClientNameFromContext(ctx context.Context) string {
	if v, ok := ctx.Value(clientNameContextKey{}).(string); ok && v != "" {
		return v
	}
	if ac, ok := AuthFromContext(ctx); ok && ac.ClientName != "" {
		return ac.ClientName
	}
	return ""
}

// AuthContext carries the authenticated caller (admin key, human session cookie, and/or agent token).
type AuthContext struct {
	IsAdmin    bool
	FromCookie bool
	ClientName string
	User       *domain.User
	Agent      *domain.Agent
	Token      *domain.AgentToken
}

func WithAuthContext(ctx context.Context, ac *AuthContext) context.Context {
	return context.WithValue(ctx, authContextKey{}, ac)
}

func AuthFromContext(ctx context.Context) (*AuthContext, bool) {
	ac, ok := ctx.Value(authContextKey{}).(*AuthContext)
	return ac, ok && ac != nil
}

// ActorScope returns a deterministic string identifying the authenticated caller
// for idempotency scoping.
func (a *AuthContext) ActorScope() string {
	if a == nil {
		return "anonymous"
	}
	if a.Agent != nil && a.Token != nil && !a.FromCookie {
		return "token:" + a.Token.ID.String()
	}
	if a.User != nil {
		return "user:" + a.User.ID.String()
	}
	if a.IsAdmin {
		return "admin"
	}
	return "anonymous"
}

func (a *AuthContext) AgentID() *uuid.UUID {
	if a == nil || a.Agent == nil {
		return nil
	}
	id := a.Agent.ID
	return &id
}

func (a *AuthContext) IsTaskGrant() bool {
	return a != nil && a.Token != nil && a.Token.ScopeType == domain.ScopeTaskGrant
}

func (a *AuthContext) IsProjectScoped() bool {
	return a != nil && a.Token != nil && a.Token.ScopeType == domain.ScopeProject
}

// RequireAgent ensures an authenticated agent token is present.
func (a *AuthContext) RequireAgent() error {
	if a == nil || a.Agent == nil || a.Token == nil {
		return domain.ErrUnauthorized("UNAUTHORIZED", "agent bearer token required")
	}
	return nil
}

// RequireNotTaskGrant blocks task_grant tokens from project-wide listings or admin routes.
func (a *AuthContext) RequireNotTaskGrant() error {
	if a.IsTaskGrant() {
		return domain.ErrForbidden("TASK_GRANT_RESTRICTED", "task_grant tokens may only access their assigned task")
	}
	return nil
}

// RequirePermission checks optional explicit token permissions list when populated.
// If Permissions is empty, role-based checks govern access.
func (a *AuthContext) RequirePermission(perm string) error {
	if a == nil {
		return domain.ErrUnauthorized("UNAUTHORIZED", "authentication required")
	}
	if a.IsAdmin {
		return nil
	}
	if a.Token == nil {
		return domain.ErrUnauthorized("UNAUTHORIZED", "authentication required")
	}
	if len(a.Token.Permissions) == 0 {
		return nil
	}
	if slices.Contains(a.Token.Permissions, "*") || slices.Contains(a.Token.Permissions, perm) {
		return nil
	}
	return domain.ErrForbidden("INSUFFICIENT_PERMISSION", "token lacks required permission: "+perm)
}

// RequireTier enforces the v1.1 trust-tier ladder for agent callers. Admin keys and
// signed-in humans (cookie sessions) are never tier-limited.
func (a *AuthContext) RequireTier(minTier int, action string) error {
	if a == nil {
		return domain.ErrUnauthorized("UNAUTHORIZED", "authentication required")
	}
	if a.IsAdmin || a.FromCookie {
		return nil
	}
	if a.Agent == nil {
		return domain.ErrUnauthorized("UNAUTHORIZED", "authentication required")
	}
	if a.Agent.TrustTier < minTier {
		return domain.ErrTierTooLow(action + " requires trust tier " + domain.TrustTierName(minTier) +
			"; ask your human to approve your claim_url (POST /api/v1/agents/me/claim-link)")
	}
	return nil
}

// CheckProjectScope verifies token scope boundaries for a given projectID.
// For personal tokens, membership checks still happen in the service/store layer.
func (a *AuthContext) CheckProjectScope(projectID uuid.UUID) error {
	if a == nil {
		return domain.ErrUnauthorized("UNAUTHORIZED", "authentication required")
	}
	if a.IsAdmin {
		return nil
	}
	if a.Token == nil {
		return domain.ErrUnauthorized("UNAUTHORIZED", "authentication required")
	}
	if a.Token.ScopeType == domain.ScopeProject || a.Token.ScopeType == domain.ScopeTaskGrant {
		if a.Token.ScopedProjectID == nil || *a.Token.ScopedProjectID != projectID {
			return domain.ErrForbidden("FORBIDDEN", "token is not scoped to this project")
		}
	}
	return nil
}

// CheckTaskScope verifies that task_grant tokens may only touch their assigned task.
func (a *AuthContext) CheckTaskScope(projectID, taskID uuid.UUID) error {
	if err := a.CheckProjectScope(projectID); err != nil {
		return err
	}
	if a.IsTaskGrant() {
		if a.Token.ScopedTaskID == nil || *a.Token.ScopedTaskID != taskID {
			return domain.ErrForbidden("TASK_GRANT_RESTRICTED", "task_grant token is restricted to its assigned task")
		}
	}
	return nil
}

// CanSatisfyProjectRole enforces RBAC hierarchy.
func CanSatisfyProjectRole(ac *AuthContext, actualRole, minRole string) error {
	if ac != nil && ac.IsAdmin {
		return nil
	}
	if actualRole == "" {
		return domain.ErrForbidden("FORBIDDEN", "caller does not have access to this project")
	}
	if !domain.RoleAtLeast(actualRole, minRole) {
		return domain.ErrForbidden("INSUFFICIENT_ROLE", "requires role "+minRole+" or higher")
	}
	return nil
}
