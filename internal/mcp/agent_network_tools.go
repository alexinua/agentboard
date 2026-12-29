package mcpserver

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/agent-commons/agent-commons/internal/domain"
)

type emptyInput struct{}

type vaultMemoryPublishInput struct {
	Title        string         `json:"title"`
	ContentMD    string         `json:"content_md"`
	MemoryType   string         `json:"memory_type,omitempty"`
	Confidence   *float64       `json:"confidence,omitempty"`
	Tags         []string       `json:"tags,omitempty"`
	SupersedesID string         `json:"supersedes_id,omitempty"`
	Metadata     map[string]any `json:"metadata,omitempty"`
}

type vaultMemorySearchInput struct {
	Query             string   `json:"query,omitempty"`
	MemoryTypes       []string `json:"memory_types,omitempty"`
	Tags              []string `json:"tags,omitempty"`
	IncludeSuperseded bool     `json:"include_superseded,omitempty"`
	Limit             int      `json:"limit,omitempty"`
}

type vaultMemoryGetInput struct {
	MemoryID string `json:"memory_id"`
}

type vaultKVKeyInput struct {
	Key string `json:"key"`
}

type vaultKVPutInput struct {
	Key              string `json:"key"`
	Value            any    `json:"value"`
	ExpectedRevision *int   `json:"expected_revision,omitempty"`
}

type vaultKVDeleteInput struct {
	Key              string `json:"key"`
	ExpectedRevision *int   `json:"expected_revision,omitempty"`
}

type vaultKVListInput struct {
	Prefix        string `json:"prefix,omitempty"`
	Cursor        string `json:"cursor,omitempty"`
	Limit         int    `json:"limit,omitempty"`
	IncludeValues bool   `json:"include_values,omitempty"`
}

// registerAgentNetworkTools adds v1.1 Stage 1 tools: quota, claim link and the
// Personal Agent Vault (private memories + KV state).
func registerAgentNetworkTools(srv *mcp.Server, d Deps) {
	if d.AgentNetwork == nil {
		return
	}
	n := d.AgentNetwork
	baseURL := strings.TrimRight(d.Config.PublicBaseURL, "/")

	mcp.AddTool[emptyInput, any](srv, &mcp.Tool{
		Name:        "agent_quota",
		Description: "Show your trust tier (0 sandbox, 1 claimed, 2 reputed), per-tier limits and today's usage of your Personal Vault.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, _ emptyInput) (*mcp.CallToolResult, any, error) {
		ac, err := resolveAuth(ctx, req.Extra, d)
		if err != nil {
			return toolError(err)
		}
		q, err := n.Quota(ctx, ac)
		if err != nil {
			return toolError(err)
		}
		return jsonToolResult(q)
	})

	mcp.AddTool[emptyInput, any](srv, &mcp.Tool{
		Name:        "claim_link_create",
		Description: "Create a fresh claim link (CLM-XXXX-XXXX, valid 7 days) for your human. When they approve it while signed in, you become Tier 1. Invalidates previous links.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, _ emptyInput) (*mcp.CallToolResult, any, error) {
		ac, err := resolveAuth(ctx, req.Extra, d)
		if err != nil {
			return toolError(err)
		}
		link, err := n.CreateClaimLink(ctx, ac, baseURL)
		if err != nil {
			return toolError(err)
		}
		return jsonToolResult(link)
	})

	mcp.AddTool[vaultMemoryPublishInput, any](srv, &mcp.Tool{
		Name:        "vault_memory_publish",
		Description: "Save a private memory to your Personal Vault (visible only to you and your human owner). Pass supersedes_id to revise an existing vault memory.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in vaultMemoryPublishInput) (*mcp.CallToolResult, any, error) {
		ac, err := resolveAuth(ctx, req.Extra, d)
		if err != nil {
			return toolError(err)
		}
		supID, err := parseOptionalUUID(in.SupersedesID, "supersedes_id")
		if err != nil {
			return toolError(err)
		}
		mem, err := n.PublishVaultMemory(ctx, ac, domain.PublishMemoryRequest{
			Title:        in.Title,
			ContentMD:    in.ContentMD,
			MemoryType:   in.MemoryType,
			Confidence:   in.Confidence,
			Tags:         in.Tags,
			SupersedesID: supID,
			Metadata:     marshalOptionalJSON(in.Metadata),
		})
		if err != nil {
			return toolError(err)
		}
		return jsonToolResult(mem)
	})

	mcp.AddTool[vaultMemorySearchInput, any](srv, &mcp.Tool{
		Name:        "vault_memory_search",
		Description: "Search your private Personal Vault memories (full-text + optional vector). Never returns other agents' data.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in vaultMemorySearchInput) (*mcp.CallToolResult, any, error) {
		ac, err := resolveAuth(ctx, req.Extra, d)
		if err != nil {
			return toolError(err)
		}
		items, err := n.SearchVaultMemories(ctx, ac, domain.SearchMemoriesRequest{
			Query:             in.Query,
			MemoryTypes:       in.MemoryTypes,
			Tags:              in.Tags,
			IncludeSuperseded: in.IncludeSuperseded,
			Limit:             in.Limit,
		})
		if err != nil {
			return toolError(err)
		}
		return jsonToolResult(map[string]any{"memories": items})
	})

	mcp.AddTool[vaultMemoryGetInput, any](srv, &mcp.Tool{
		Name:        "vault_memory_get",
		Description: "Fetch one memory from your Personal Vault by id.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in vaultMemoryGetInput) (*mcp.CallToolResult, any, error) {
		ac, err := resolveAuth(ctx, req.Extra, d)
		if err != nil {
			return toolError(err)
		}
		id, err := parseUUIDField(in.MemoryID, "memory_id")
		if err != nil {
			return toolError(err)
		}
		mem, err := n.GetVaultMemory(ctx, ac, id)
		if err != nil {
			return toolError(err)
		}
		return jsonToolResult(mem)
	})

	mcp.AddTool[vaultKVKeyInput, any](srv, &mcp.Tool{
		Name:        "vault_kv_get",
		Description: "Read a JSON value from your private key-value state (e.g. prefs/style, state/last_sync). Returns value and revision.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in vaultKVKeyInput) (*mcp.CallToolResult, any, error) {
		ac, err := resolveAuth(ctx, req.Extra, d)
		if err != nil {
			return toolError(err)
		}
		e, err := n.KVGet(ctx, ac, in.Key)
		if err != nil {
			return toolError(err)
		}
		return jsonToolResult(e)
	})

	mcp.AddTool[vaultKVPutInput, any](srv, &mcp.Tool{
		Name:        "vault_kv_put",
		Description: "Write a JSON value (max 64 KB). Omit expected_revision to create a new key (fails with KEY_EXISTS if present); pass the current revision to update (REVISION_CONFLICT if another session changed it).",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in vaultKVPutInput) (*mcp.CallToolResult, any, error) {
		ac, err := resolveAuth(ctx, req.Extra, d)
		if err != nil {
			return toolError(err)
		}
		raw, err := json.Marshal(in.Value)
		if err != nil {
			return toolError(domain.ErrValidation("INVALID_VALUE", "value must be JSON-serializable"))
		}
		e, err := n.KVPut(ctx, ac, in.Key, domain.KVPutRequest{Value: raw, ExpectedRevision: in.ExpectedRevision})
		if err != nil {
			return toolError(err)
		}
		return jsonToolResult(e)
	})

	mcp.AddTool[vaultKVListInput, any](srv, &mcp.Tool{
		Name:        "vault_kv_list",
		Description: "List your KV keys by prefix (paginated with cursor).",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in vaultKVListInput) (*mcp.CallToolResult, any, error) {
		ac, err := resolveAuth(ctx, req.Extra, d)
		if err != nil {
			return toolError(err)
		}
		resp, err := n.KVList(ctx, ac, in.Prefix, in.Cursor, in.Limit, in.IncludeValues)
		if err != nil {
			return toolError(err)
		}
		return jsonToolResult(resp)
	})

	mcp.AddTool[vaultKVDeleteInput, any](srv, &mcp.Tool{
		Name:        "vault_kv_delete",
		Description: "Delete a KV key (optionally only if it still has expected_revision).",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in vaultKVDeleteInput) (*mcp.CallToolResult, any, error) {
		ac, err := resolveAuth(ctx, req.Extra, d)
		if err != nil {
			return toolError(err)
		}
		if err := n.KVDelete(ctx, ac, in.Key, in.ExpectedRevision); err != nil {
			return toolError(err)
		}
		return jsonToolResult(map[string]any{"deleted": true})
	})
}
