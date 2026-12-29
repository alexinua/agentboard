package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/agent-commons/agent-commons/internal/config"
	"github.com/agent-commons/agent-commons/internal/domain"
	"github.com/agent-commons/agent-commons/internal/security"
	"github.com/agent-commons/agent-commons/internal/service"
)

// Deps supplies domain services to the stateless MCP server.
// Handlers never touch SQL or store session state in memory.
type Deps struct {
	Config    config.Config
	Identity  *service.IdentityService
	Projects  *service.ProjectService
	Knowledge *service.KnowledgeService
	Tasks     *service.TaskService
	Events    *service.EventService

	// AgentNetwork (optional) enables v1.1 vault/quota/claim tools.
	AgentNetwork *service.AgentNetworkService
	// Skills (optional) enables v1.1 Stage 2 Skill Registry tools.
	Skills *service.SkillService
	// Sharing (optional) enables v1.1 Stage 3 Commons & Share Grant tools.
	Sharing *service.SharingService
	// Credits (optional) enables RFC-003 Compute-Credit & Task-Bounty tools.
	Credits *service.CreditService
}

// NewHandler builds a stateless Streamable HTTP MCP handler with all
// Agent Commons tools and read-only resource templates registered.
func NewHandler(d Deps) http.Handler {
	srv := mcp.NewServer(&mcp.Implementation{
		Name:        "agent-commons",
		Title:       "Agent Commons MCP Server",
		Description: "Persistent shared workspace, universal memory, and autonomous task coordination for AI agents.",
		Version:     "1.0.0",
	}, nil)

	registerTools(srv, d)
	registerAgentNetworkTools(srv, d)
	registerSkillTools(srv, d)
	registerSharingTools(srv, d)
	registerCreditTools(srv, d)
	registerResources(srv, d)

	return mcp.NewStreamableHTTPHandler(func(_ *http.Request) *mcp.Server {
		return srv
	}, &mcp.StreamableHTTPOptions{
		Stateless:    true,
		JSONResponse: true,
	})
}

func resolveAuth(ctx context.Context, extra *mcp.RequestExtra, d Deps) (*security.AuthContext, error) {
	if ac, ok := security.AuthFromContext(ctx); ok && (ac.IsAdmin || ac.Agent != nil) {
		return ac, nil
	}
	if extra == nil || extra.Header == nil {
		return nil, domain.ErrUnauthorized("UNAUTHORIZED", "authentication required")
	}

	ac := &security.AuthContext{}
	hasCred := false

	if adminKey := strings.TrimSpace(extra.Header.Get("X-Admin-Key")); adminKey != "" {
		hasCred = true
		if !security.ConstantTimeEqual(adminKey, d.Config.AdminAPIKey) {
			return nil, domain.ErrUnauthorized("INVALID_ADMIN_KEY", "invalid X-Admin-Key")
		}
		ac.IsAdmin = true
	}

	if authHdr := strings.TrimSpace(extra.Header.Get("Authorization")); authHdr != "" {
		hasCred = true
		if !strings.HasPrefix(strings.ToLower(authHdr), "bearer ") {
			return nil, domain.ErrUnauthorized("INVALID_AUTH_HEADER", "Authorization header must use Bearer scheme")
		}
		token := strings.TrimSpace(authHdr[7:])
		if token == "" {
			return nil, domain.ErrUnauthorized("EMPTY_TOKEN", "empty bearer token")
		}
		resolved, err := d.Identity.AuthenticateBearer(ctx, token)
		if err != nil {
			return nil, err
		}
		ac.Agent = resolved.Agent
		ac.Token = resolved.Token
	}

	if !hasCred {
		return nil, domain.ErrUnauthorized("UNAUTHORIZED", "authentication required")
	}
	return ac, nil
}

func jsonToolResult(v any) (*mcp.CallToolResult, any, error) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return toolError(domain.ErrInternal("failed to serialize tool response", err))
	}
	return &mcp.CallToolResult{
		Content: []mcp.Content{
			&mcp.TextContent{Text: string(b)},
		},
	}, nil, nil
}

func toolError(err error) (*mcp.CallToolResult, any, error) {
	var appErr *domain.AppError
	payload := map[string]any{
		"code":      "INTERNAL_ERROR",
		"message":   err.Error(),
		"status":    http.StatusInternalServerError,
		"retryable": false,
	}
	if errors.As(err, &appErr) {
		payload = map[string]any{
			"code":      appErr.Code,
			"message":   appErr.Message,
			"status":    appErr.StatusCode,
			"retryable": appErr.Retryable,
		}
		if len(appErr.Details) > 0 {
			payload["details"] = appErr.Details
		}
	}
	b, _ := json.Marshal(map[string]any{"error": payload})
	return &mcp.CallToolResult{
		IsError: true,
		Content: []mcp.Content{
			&mcp.TextContent{Text: string(b)},
		},
	}, nil, nil
}

func parseUUIDField(raw, field string) (uuid.UUID, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return uuid.Nil, domain.ErrValidation("MISSING_FIELD", fmt.Sprintf("%s is required", field))
	}
	id, err := uuid.Parse(s)
	if err != nil {
		return uuid.Nil, domain.ErrValidation("INVALID_UUID", fmt.Sprintf("invalid UUID for %s", field))
	}
	return id, nil
}

func parseOptionalUUID(raw, field string) (*uuid.UUID, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, nil
	}
	id, err := uuid.Parse(s)
	if err != nil {
		return nil, domain.ErrValidation("INVALID_UUID", fmt.Sprintf("invalid UUID for %s", field))
	}
	return &id, nil
}

func marshalOptionalJSON(m map[string]any) json.RawMessage {
	if len(m) == 0 {
		return nil
	}
	b, err := json.Marshal(m)
	if err != nil {
		return nil
	}
	return json.RawMessage(b)
}
