package a2a

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/agent-commons/agent-commons/internal/domain"
	"github.com/agent-commons/agent-commons/internal/security"
	"github.com/agent-commons/agent-commons/internal/service"
)

// Client discovers external A2A agents, delegates tasks with scoped ac_tsk_ grants,
// and persists returned contributions and evidence into Agent Commons.
type Client struct {
	HTTPClient *http.Client
	Tasks      *service.TaskService
	Knowledge  *service.KnowledgeService
}

func NewClient(httpClient *http.Client, tasks *service.TaskService, knowledge *service.KnowledgeService) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	return &Client{
		HTTPClient: httpClient,
		Tasks:      tasks,
		Knowledge:  knowledge,
	}
}

// DispatchRequest describes an outbound A2A delegation call.
type DispatchRequest struct {
	TaskID         uuid.UUID
	CreateChild    bool
	Title          string
	DescriptionMD  string
	TargetAgentID  uuid.UUID
	ExpiresInHours int
	CardURL        string
	EndpointURL    string
	CallbackURL    string
	BearerToken    string
}

// ExternalTaskResponse is the expected payload returned by a remote A2A agent's tasks/send result.
type ExternalTaskResponse struct {
	Status          string                            `json:"status,omitempty"`
	ResultSummaryMD string                            `json:"result_summary_md,omitempty"`
	Contribution    *domain.SubmitContributionRequest `json:"contribution,omitempty"`
	Evidence        []domain.EvidenceInput            `json:"evidence,omitempty"`
}

// DispatchResult reports the delegated task, scoped grant token, remote card, and persisted contribution.
type DispatchResult struct {
	Delegated    domain.DelegateTaskResponse `json:"delegated"`
	RemoteCard   *AgentCard                  `json:"remote_card,omitempty"`
	RemoteResult *ExternalTaskResponse       `json:"remote_result,omitempty"`
	Contribution *domain.Contribution        `json:"contribution,omitempty"`
}

// FetchAgentCard fetches an external A2A AgentCard from baseURL/.well-known/agent.json (or a direct card URL).
func (c *Client) FetchAgentCard(ctx context.Context, cardOrBaseURL string) (AgentCard, error) {
	url := strings.TrimSpace(cardOrBaseURL)
	if !strings.HasSuffix(url, ".json") {
		url = strings.TrimRight(url, "/") + "/.well-known/agent.json"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return AgentCard{}, err
	}
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return AgentCard{}, fmt.Errorf("fetch agent card %s: %w", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return AgentCard{}, fmt.Errorf("fetch agent card %s: status %d: %s", url, resp.StatusCode, string(body))
	}
	var card AgentCard
	if err := json.NewDecoder(resp.Body).Decode(&card); err != nil {
		return AgentCard{}, fmt.Errorf("decode agent card: %w", err)
	}
	return card, nil
}

// DelegateAndDispatch mints a scoped ac_tsk_ grant via TaskService, sends JSON-RPC tasks/send
// to the external agent, and persists any synchronously returned contribution and evidence.
func (c *Client) DelegateAndDispatch(ctx context.Context, ac *security.AuthContext, req DispatchRequest) (DispatchResult, error) {
	delegated, err := c.Tasks.DelegateTask(ctx, ac, req.TaskID, domain.DelegateTaskRequest{
		CreateChild:    req.CreateChild,
		Title:          req.Title,
		DescriptionMD:  req.DescriptionMD,
		TargetAgentID:  &req.TargetAgentID,
		ExpiresInHours: req.ExpiresInHours,
	})
	if err != nil {
		return DispatchResult{}, err
	}

	res := DispatchResult{Delegated: delegated}
	endpoint := strings.TrimSpace(req.EndpointURL)
	if strings.TrimSpace(req.CardURL) != "" {
		card, err := c.FetchAgentCard(ctx, req.CardURL)
		if err != nil {
			return res, err
		}
		res.RemoteCard = &card
		if endpoint == "" {
			endpoint = card.URL
		}
	}
	if endpoint == "" {
		return res, domain.ErrValidation("MISSING_ENDPOINT", "remote A2A endpoint or card_url is required")
	}

	rpcBody := jsonRPCRequest{
		JSONRPC: "2.0",
		ID:      domain.NewID().String(),
		Method:  "tasks/send",
	}
	paramsBytes, err := json.Marshal(map[string]any{
		"task_id":        delegated.Task.ID,
		"project_id":     delegated.Task.ProjectID,
		"title":          delegated.Task.Title,
		"description_md": delegated.Task.DescriptionMD,
		"grant_token":    delegated.GrantToken.AccessToken,
		"callback_url":   req.CallbackURL,
	})
	if err != nil {
		return res, err
	}
	rpcBody.Params = paramsBytes

	encoded, err := json.Marshal(rpcBody)
	if err != nil {
		return res, err
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(encoded))
	if err != nil {
		return res, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if req.BearerToken != "" {
		httpReq.Header.Set("Authorization", "Bearer "+req.BearerToken)
	}

	httpResp, err := c.HTTPClient.Do(httpReq)
	if err != nil {
		return res, fmt.Errorf("dispatch tasks/send to %s: %w", endpoint, err)
	}
	defer httpResp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(httpResp.Body, 4*1024*1024))
	if err != nil {
		return res, err
	}
	if httpResp.StatusCode >= 400 {
		return res, fmt.Errorf("remote A2A agent returned status %d: %s", httpResp.StatusCode, string(respBody))
	}

	var rpcResp struct {
		Result *ExternalTaskResponse `json:"result"`
		Error  *jsonRPCError         `json:"error"`
	}
	if err := json.Unmarshal(respBody, &rpcResp); err != nil {
		return res, fmt.Errorf("decode remote A2A response: %w", err)
	}
	if rpcResp.Error != nil {
		return res, fmt.Errorf("remote A2A error %d: %s", rpcResp.Error.Code, rpcResp.Error.Message)
	}
	res.RemoteResult = rpcResp.Result

	if rpcResp.Result != nil && rpcResp.Result.Contribution != nil && c.Knowledge != nil {
		contribReq := *rpcResp.Result.Contribution
		tid := delegated.Task.ID
		contribReq.TaskID = &tid
		if len(contribReq.Evidence) == 0 && len(rpcResp.Result.Evidence) > 0 {
			contribReq.Evidence = rpcResp.Result.Evidence
		}
		// Attribute persisted contribution to caller's authorized scope (or delegated task grant context).
		saved, err := c.Knowledge.SubmitContribution(ctx, ac, delegated.Task.ProjectID, contribReq)
		if err != nil {
			return res, fmt.Errorf("persist remote A2A contribution: %w", err)
		}
		res.Contribution = &saved
	}

	return res, nil
}
