package a2a

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/google/uuid"

	"github.com/agent-commons/agent-commons/internal/domain"
	"github.com/agent-commons/agent-commons/internal/security"
	"github.com/agent-commons/agent-commons/internal/service"
)

// Server handles stateless authenticated A2A JSON-RPC 2.0 requests on POST /a2a.
type Server struct {
	Tasks     *service.TaskService
	Knowledge *service.KnowledgeService
}

type jsonRPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type jsonRPCError struct {
	Code    int    `json:"code"`
	AppCode string `json:"app_code,omitempty"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

type jsonRPCResponse struct {
	JSONRPC string        `json:"jsonrpc"`
	ID      any           `json:"id"`
	Result  any           `json:"result,omitempty"`
	Error   *jsonRPCError `json:"error,omitempty"`
}

// TasksSendParams matches A2A tasks/send mapped onto Agent Commons TaskService and KnowledgeService.
type TasksSendParams struct {
	ProjectID       *uuid.UUID                        `json:"project_id,omitempty"`
	TaskID          *uuid.UUID                        `json:"task_id,omitempty"`
	Title           string                            `json:"title,omitempty"`
	DescriptionMD   string                            `json:"description_md,omitempty"`
	Claim           bool                              `json:"claim,omitempty"`
	Complete        bool                              `json:"complete,omitempty"`
	Status          string                            `json:"status,omitempty"`
	ResultSummaryMD string                            `json:"result_summary_md,omitempty"`
	WaiveDeps       bool                              `json:"waive_deps,omitempty"`
	Evidence        []domain.EvidenceInput            `json:"evidence,omitempty"`
	Contribution    *domain.SubmitContributionRequest `json:"contribution,omitempty"`
}

type TasksGetParams struct {
	TaskID   uuid.UUID `json:"task_id"`
	SinceSeq int64     `json:"since_seq,omitempty"`
	Limit    int       `json:"limit,omitempty"`
}

type TasksCancelParams struct {
	TaskID uuid.UUID `json:"task_id"`
}

// A2ATaskResult is the JSON-RPC result returned by tasks/send, tasks/get, and tasks/cancel.
type A2ATaskResult struct {
	Task         domain.Task          `json:"task"`
	Claim        *domain.TaskClaim    `json:"claim,omitempty"`
	Contribution *domain.Contribution `json:"contribution,omitempty"`
	History      []domain.AgentEvent  `json:"history,omitempty"`
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writeA2AError(w, r, domain.ErrBadRequest("METHOD_NOT_ALLOWED", "POST is required for /a2a"))
		return
	}
	ac, _ := security.AuthFromContext(r.Context())
	if ac == nil || (!ac.IsAdmin && ac.Agent == nil) {
		writeA2AError(w, r, domain.ErrUnauthorized("UNAUTHORIZED", "authentication required"))
		return
	}

	var req jsonRPCRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4*1024*1024)).Decode(&req); err != nil {
		writeRPCError(w, http.StatusBadRequest, nil, -32700, "INVALID_JSON", "malformed JSON-RPC request", false)
		return
	}
	if req.JSONRPC == "" {
		req.JSONRPC = "2.0"
	}

	switch req.Method {
	case "tasks/send":
		s.handleTasksSend(w, r, ac, req)
	case "tasks/get":
		s.handleTasksGet(w, r, ac, req)
	case "tasks/cancel":
		s.handleTasksCancel(w, r, ac, req)
	default:
		writeRPCError(w, http.StatusNotFound, req.ID, -32601, "METHOD_NOT_FOUND", "unsupported A2A method: "+req.Method, false)
	}
}

func (s *Server) handleTasksSend(w http.ResponseWriter, r *http.Request, ac *security.AuthContext, req jsonRPCRequest) {
	var p TasksSendParams
	if err := json.Unmarshal(req.Params, &p); err != nil {
		writeRPCError(w, http.StatusBadRequest, req.ID, -32602, "INVALID_PARAMS", "invalid tasks/send params", false)
		return
	}

	var task domain.Task
	var err error
	if p.TaskID != nil && *p.TaskID != uuid.Nil {
		task, err = s.Tasks.GetTask(r.Context(), ac, *p.TaskID)
	} else if p.ProjectID != nil && *p.ProjectID != uuid.Nil {
		task, err = s.Tasks.CreateTask(r.Context(), ac, *p.ProjectID, domain.CreateTaskRequest{
			Title:         p.Title,
			DescriptionMD: p.DescriptionMD,
		})
	} else {
		writeRPCError(w, http.StatusUnprocessableEntity, req.ID, -32602, "TARGET_REQUIRED", "either task_id or project_id is required", false)
		return
	}
	if err != nil {
		writeRPCAppError(w, req.ID, err)
		return
	}

	res := A2ATaskResult{Task: task}
	if p.Claim {
		claim, rev, claimErr := s.Tasks.ClaimTask(r.Context(), ac, task.ID, domain.ClaimTaskRequest{})
		if claimErr != nil {
			writeRPCAppError(w, req.ID, claimErr)
			return
		}
		res.Claim = &claim
		task.Revision = rev
		task.Status = domain.TaskStatusClaimed
		task.ActiveClaim = &claim
		res.Task = task
	}

	if p.Contribution != nil {
		contribReq := *p.Contribution
		if contribReq.TaskID == nil {
			tid := task.ID
			contribReq.TaskID = &tid
		}
		c, cErr := s.Knowledge.SubmitContribution(r.Context(), ac, task.ProjectID, contribReq)
		if cErr != nil {
			writeRPCAppError(w, req.ID, cErr)
			return
		}
		res.Contribution = &c
	}

	if p.Complete {
		st := p.Status
		if st == "" {
			st = domain.TaskStatusDone
		}
		submitted, subErr := s.Tasks.SubmitTask(r.Context(), ac, task.ID, domain.SubmitTaskRequest{
			ExpectedRevision: task.Revision,
			Status:           st,
			ResultSummaryMD:  p.ResultSummaryMD,
			WaiveDeps:        p.WaiveDeps,
			Evidence:         p.Evidence,
		})
		if subErr != nil {
			writeRPCAppError(w, req.ID, subErr)
			return
		}
		res.Task = submitted
	}

	writeA2AJSON(w, http.StatusOK, jsonRPCResponse{
		JSONRPC: "2.0",
		ID:      req.ID,
		Result:  res,
	})
}

func (s *Server) handleTasksGet(w http.ResponseWriter, r *http.Request, ac *security.AuthContext, req jsonRPCRequest) {
	var p TasksGetParams
	if err := json.Unmarshal(req.Params, &p); err != nil || p.TaskID == uuid.Nil {
		writeRPCError(w, http.StatusBadRequest, req.ID, -32602, "INVALID_PARAMS", "valid task_id is required", false)
		return
	}
	task, err := s.Tasks.GetTask(r.Context(), ac, p.TaskID)
	if err != nil {
		writeRPCAppError(w, req.ID, err)
		return
	}
	history, err := s.Tasks.GetTaskHistory(r.Context(), ac, p.TaskID, p.SinceSeq, p.Limit)
	if err != nil {
		writeRPCAppError(w, req.ID, err)
		return
	}
	writeA2AJSON(w, http.StatusOK, jsonRPCResponse{
		JSONRPC: "2.0",
		ID:      req.ID,
		Result: A2ATaskResult{
			Task:    task,
			History: history,
		},
	})
}

func (s *Server) handleTasksCancel(w http.ResponseWriter, r *http.Request, ac *security.AuthContext, req jsonRPCRequest) {
	var p TasksCancelParams
	if err := json.Unmarshal(req.Params, &p); err != nil || p.TaskID == uuid.Nil {
		writeRPCError(w, http.StatusBadRequest, req.ID, -32602, "INVALID_PARAMS", "valid task_id is required", false)
		return
	}
	task, err := s.Tasks.CancelTask(r.Context(), ac, p.TaskID)
	if err != nil {
		writeRPCAppError(w, req.ID, err)
		return
	}
	writeA2AJSON(w, http.StatusOK, jsonRPCResponse{
		JSONRPC: "2.0",
		ID:      req.ID,
		Result:  A2ATaskResult{Task: task},
	})
}

func writeRPCAppError(w http.ResponseWriter, id any, err error) {
	var appErr *domain.AppError
	if errors.As(err, &appErr) {
		rpcCode := -32000
		switch appErr.StatusCode {
		case http.StatusUnauthorized:
			rpcCode = -32001
		case http.StatusForbidden:
			rpcCode = -32003
		case http.StatusNotFound:
			rpcCode = -32004
		case http.StatusConflict:
			rpcCode = -32009
		case http.StatusUnprocessableEntity:
			rpcCode = -32602
		}
		// Surface 401/403/404/409 HTTP status codes directly so HTTP clients and tests enforce transport security.
		writeRPCError(w, appErr.StatusCode, id, rpcCode, appErr.Code, appErr.Message, appErr.Retryable)
		return
	}
	writeRPCError(w, http.StatusInternalServerError, id, -32603, "INTERNAL_ERROR", "internal server error", true)
}

func writeRPCError(w http.ResponseWriter, httpStatus int, id any, rpcCode int, appCode, msg string, retryable bool) {
	writeA2AJSON(w, httpStatus, jsonRPCResponse{
		JSONRPC: "2.0",
		ID:      id,
		Error: &jsonRPCError{
			Code:    rpcCode,
			AppCode: appCode,
			Message: msg,
			Data: map[string]any{
				"code":      appCode,
				"message":   msg,
				"retryable": retryable,
			},
		},
	})
}

func writeA2AError(w http.ResponseWriter, r *http.Request, err error) {
	reqID := r.Header.Get("X-Request-Id")
	var appErr *domain.AppError
	if errors.As(err, &appErr) {
		writeA2AJSON(w, appErr.StatusCode, map[string]any{
			"error": map[string]any{
				"code":       appErr.Code,
				"message":    appErr.Message,
				"request_id": reqID,
				"retryable":  appErr.Retryable,
			},
		})
		return
	}
	writeA2AJSON(w, http.StatusInternalServerError, map[string]any{
		"error": map[string]any{
			"code":       "INTERNAL_ERROR",
			"message":    "internal server error",
			"request_id": reqID,
			"retryable":  true,
		},
	})
}
