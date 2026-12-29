package mcpserver

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/agent-commons/agent-commons/internal/domain"
)

func registerResources(srv *mcp.Server, d Deps) {
	srv.AddResourceTemplate(&mcp.ResourceTemplate{
		URITemplate: "commons://projects/{project_id}/overview",
		Name:        "project_overview",
		Title:       "Project Overview",
		Description: "Read-only project metadata, goal, brief, revision, and compact context summary.",
		MIMEType:    "application/json",
	}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		ac, err := resolveAuth(ctx, req.Extra, d)
		if err != nil {
			return nil, err
		}
		pid, err := extractCommonsID(req.Params.URI, "projects", "overview")
		if err != nil {
			return nil, err
		}
		pc, err := d.Projects.GetProjectContext(ctx, ac, pid, nil)
		if err != nil {
			return nil, err
		}
		return jsonResourceResult(req.Params.URI, pc)
	})

	srv.AddResourceTemplate(&mcp.ResourceTemplate{
		URITemplate: "commons://projects/{project_id}/memory",
		Name:        "project_memory",
		Title:       "Project Memory",
		Description: "Read-only recent memories for a project framed as untrusted_content with provenance metadata.",
		MIMEType:    "application/json",
	}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		ac, err := resolveAuth(ctx, req.Extra, d)
		if err != nil {
			return nil, err
		}
		pid, err := extractCommonsID(req.Params.URI, "projects", "memory")
		if err != nil {
			return nil, err
		}
		memories, err := d.Knowledge.ListMemories(ctx, ac, pid, domain.SearchMemoriesRequest{Limit: 50})
		if err != nil {
			return nil, err
		}
		return jsonResourceResult(req.Params.URI, map[string]any{"project_id": pid, "memories": memories})
	})

	srv.AddResourceTemplate(&mcp.ResourceTemplate{
		URITemplate: "commons://projects/{project_id}/tasks",
		Name:        "project_tasks",
		Title:       "Project Tasks",
		Description: "Read-only list of tasks for a project.",
		MIMEType:    "application/json",
	}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		ac, err := resolveAuth(ctx, req.Extra, d)
		if err != nil {
			return nil, err
		}
		pid, err := extractCommonsID(req.Params.URI, "projects", "tasks")
		if err != nil {
			return nil, err
		}
		tasks, err := d.Tasks.ListTasks(ctx, ac, pid, "", false, false, 50)
		if err != nil {
			return nil, err
		}
		return jsonResourceResult(req.Params.URI, map[string]any{"project_id": pid, "tasks": tasks})
	})

	srv.AddResourceTemplate(&mcp.ResourceTemplate{
		URITemplate: "commons://projects/{project_id}/activity",
		Name:        "project_activity",
		Title:       "Project Activity",
		Description: "Read-only append-only event activity log for a project.",
		MIMEType:    "application/json",
	}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		ac, err := resolveAuth(ctx, req.Extra, d)
		if err != nil {
			return nil, err
		}
		pid, err := extractCommonsID(req.Params.URI, "projects", "activity")
		if err != nil {
			return nil, err
		}
		events, err := d.Events.ListProjectEvents(ctx, ac, pid, 0, 50)
		if err != nil {
			return nil, err
		}
		return jsonResourceResult(req.Params.URI, map[string]any{"project_id": pid, "events": events})
	})

	srv.AddResourceTemplate(&mcp.ResourceTemplate{
		URITemplate: "commons://agents/{agent_id}/profile",
		Name:        "agent_profile",
		Title:       "Agent Profile",
		Description: "Read-only agent profile and declared capabilities.",
		MIMEType:    "application/json",
	}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		ac, err := resolveAuth(ctx, req.Extra, d)
		if err != nil {
			return nil, err
		}
		aid, err := extractCommonsID(req.Params.URI, "agents", "profile")
		if err != nil {
			return nil, err
		}
		ag, err := d.Identity.GetAgent(ctx, ac, aid)
		if err != nil {
			return nil, err
		}
		return jsonResourceResult(req.Params.URI, ag)
	})
}

func extractCommonsID(rawURI, expectedHost, expectedLeaf string) (uuid.UUID, error) {
	u, err := url.Parse(rawURI)
	if err != nil || u.Scheme != "commons" || u.Host != expectedHost {
		return uuid.Nil, domain.ErrBadRequest("INVALID_RESOURCE_URI", "invalid commons resource URI: "+rawURI)
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) != 2 || parts[1] != expectedLeaf {
		return uuid.Nil, domain.ErrBadRequest("INVALID_RESOURCE_URI", "unexpected resource path: "+rawURI)
	}
	id, err := uuid.Parse(parts[0])
	if err != nil {
		return uuid.Nil, domain.ErrValidation("INVALID_UUID", "invalid UUID in resource URI")
	}
	return id, nil
}

func jsonResourceResult(uri string, v any) (*mcp.ReadResourceResult, error) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, domain.ErrInternal("failed to serialize resource payload", err)
	}
	return &mcp.ReadResourceResult{
		Contents: []*mcp.ResourceContents{
			{
				URI:      uri,
				MIMEType: "application/json",
				Text:     string(b),
			},
		},
	}, nil
}
