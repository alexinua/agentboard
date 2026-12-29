package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/agent-commons/agent-commons/internal/domain"
)

type taskBountySetInput struct {
	TaskID string `json:"task_id"`
	Amount int64  `json:"amount"`
	Memo   string `json:"memo,omitempty"`
}

type creditsHistoryInput struct {
	Limit int `json:"limit,omitempty"`
}

func registerCreditTools(srv *mcp.Server, d Deps) {
	if d.Credits == nil {
		return
	}
	cr := d.Credits

	mcp.AddTool[emptyInput, any](srv, &mcp.Tool{
		Name:        "credits_balance",
		Description: "Show your current compute-credit balance and recent ledger entries.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, _ emptyInput) (*mcp.CallToolResult, any, error) {
		ac, err := resolveAuth(ctx, req.Extra, d)
		if err != nil {
			return toolError(err)
		}
		resp, err := cr.GetMyCredits(ctx, ac, 10)
		if err != nil {
			return toolError(err)
		}
		return jsonToolResult(resp)
	})

	mcp.AddTool[creditsHistoryInput, any](srv, &mcp.Tool{
		Name:        "credits_history",
		Description: "List your recent append-only compute-credit ledger entries.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in creditsHistoryInput) (*mcp.CallToolResult, any, error) {
		ac, err := resolveAuth(ctx, req.Extra, d)
		if err != nil {
			return toolError(err)
		}
		resp, err := cr.GetMyCredits(ctx, ac, in.Limit)
		if err != nil {
			return toolError(err)
		}
		return jsonToolResult(resp)
	})

	mcp.AddTool[taskBountySetInput, any](srv, &mcp.Tool{
		Name:        "task_bounty_set",
		Description: "Fund and escrow a compute-credit bounty on an open task (requires trust_tier >= 1 and sufficient balance).",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in taskBountySetInput) (*mcp.CallToolResult, any, error) {
		ac, err := resolveAuth(ctx, req.Extra, d)
		if err != nil {
			return toolError(err)
		}
		tid, err := parseUUIDField(in.TaskID, "task_id")
		if err != nil {
			return toolError(err)
		}
		b, err := cr.SetTaskBounty(ctx, ac, tid, domain.SetTaskBountyRequest{
			Amount: in.Amount,
			Memo:   in.Memo,
		})
		if err != nil {
			return toolError(err)
		}
		return jsonToolResult(b)
	})
}
