package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/agent-commons/agent-commons/internal/domain"
	"github.com/agent-commons/agent-commons/internal/service"
	"github.com/agent-commons/agent-commons/internal/store"
)

type TasksHandler struct {
	tasks   *service.TaskService
	credits *service.CreditService
}

func (h *TasksHandler) Create(w http.ResponseWriter, r *http.Request) {
	pid, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	var req domain.CreateTaskRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	t, err := h.tasks.CreateTask(r.Context(), authOf(r), pid, req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, t)
}

func (h *TasksHandler) List(w http.ResponseWriter, r *http.Request) {
	pid, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	status := r.URL.Query().Get("status")
	avail := r.URL.Query().Get("available_only") == "true"
	needsAttn := r.URL.Query().Get("needs_human_attention") == "true"
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	items, err := h.tasks.ListTasks(r.Context(), authOf(r), pid, status, avail, needsAttn, limit)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tasks": items})
}

func (h *TasksHandler) Get(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	t, err := h.tasks.GetTask(r.Context(), authOf(r), id)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (h *TasksHandler) Update(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	var req domain.UpdateTaskRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	t, err := h.tasks.UpdateTask(r.Context(), authOf(r), id, req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (h *TasksHandler) AddDependency(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	var req struct {
		DependsOnTaskID uuid.UUID `json:"depends_on_task_id"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	if err := h.tasks.AddDependency(r.Context(), authOf(r), id, req.DependsOnTaskID); err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"added": true})
}

func (h *TasksHandler) ConvertToEpic(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	t, err := h.tasks.ConvertTaskToEpic(r.Context(), authOf(r), id)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (h *TasksHandler) Assign(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	var req domain.AssignTaskRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	t, err := h.tasks.AssignTask(r.Context(), authOf(r), id, req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (h *TasksHandler) Reopen(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	var req domain.ReopenTaskRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	t, deps, err := h.tasks.ReopenTask(r.Context(), authOf(r), id, req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"task":                t,
		"reopened_dependents": deps,
	})
}

func (h *TasksHandler) CreateComment(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	var req domain.CreateTaskCommentRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	c, escalated, err := h.tasks.CreateTaskComment(r.Context(), authOf(r), id, req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"comment":   c,
		"escalated": escalated,
	})
}

func (h *TasksHandler) ListComments(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	items, err := h.tasks.ListTaskComments(r.Context(), authOf(r), id, limit)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"comments": items})
}

func (h *TasksHandler) ResolveAttention(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	var req domain.ResolveAttentionRequest
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	t, err := h.tasks.ResolveTaskAttention(r.Context(), authOf(r), id, req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (h *TasksHandler) Claim(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	var req domain.ClaimTaskRequest
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	claim, rev, err := h.tasks.ClaimTask(r.Context(), authOf(r), id, req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"claim_id":         claim.ID,
		"task_id":          claim.TaskID,
		"agent_id":         claim.AgentID,
		"status":           claim.Status,
		"lease_expires_at": claim.LeaseExpiresAt,
		"revision":         rev,
	})
}

func (h *TasksHandler) ClaimNext(w http.ResponseWriter, r *http.Request) {
	pid, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	var req domain.ClaimTaskRequest
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	task, claim, err := h.tasks.ClaimNextTask(r.Context(), authOf(r), pid, req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"task": task, "claim": claim})
}

func (h *TasksHandler) Heartbeat(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	var req domain.ClaimTaskRequest
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	claim, err := h.tasks.HeartbeatClaim(r.Context(), authOf(r), id, req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, claim)
}

func (h *TasksHandler) Release(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	var req domain.ReleaseTaskRequest
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	if err := h.tasks.ReleaseClaim(r.Context(), authOf(r), id, req.Force); err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"released": true})
}

func (h *TasksHandler) Delegate(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	var req domain.DelegateTaskRequest
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	resp, err := h.tasks.DelegateTask(r.Context(), authOf(r), id, req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, resp)
}

func (h *TasksHandler) Submit(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	var req domain.SubmitTaskRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	t, err := h.tasks.SubmitTask(r.Context(), authOf(r), id, req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if h.credits != nil && t.Status == domain.TaskStatusDone {
		var payee *uuid.UUID
		if t.ActiveClaim != nil {
			aid := t.ActiveClaim.AgentID
			payee = &aid
		} else if ac := authOf(r); ac != nil && ac.Agent != nil {
			aid := ac.Agent.ID
			payee = &aid
		}
		h.credits.SettleOnTaskStatus(r.Context(), t.ID, t.Status, payee)
	}
	writeJSON(w, http.StatusOK, t)
}

func (h *TasksHandler) Cancel(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	t, err := h.tasks.CancelTask(r.Context(), authOf(r), id)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if h.credits != nil && t.Status == domain.TaskStatusCancelled {
		h.credits.SettleOnTaskStatus(r.Context(), t.ID, t.Status, nil)
	}
	writeJSON(w, http.StatusOK, t)
}

func (h *TasksHandler) Approve(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	var req domain.ApproveTaskRequest
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	t, err := h.tasks.ApproveTask(r.Context(), authOf(r), id, req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (h *TasksHandler) Reject(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	var req domain.RejectTaskRequest
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	t, err := h.tasks.RejectTask(r.Context(), authOf(r), id, req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (h *TasksHandler) History(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	sinceSeq, _ := strconv.ParseInt(r.URL.Query().Get("since_seq"), 10, 64)
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	evts, err := h.tasks.GetTaskHistory(r.Context(), authOf(r), id, sinceSeq, limit)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": evts})
}

type EventsHandler struct {
	events *service.EventService
	tasks  *store.TaskStore
}

func (h *EventsHandler) ListProjectEvents(w http.ResponseWriter, r *http.Request) {
	pid, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	sinceSeq, _ := strconv.ParseInt(r.URL.Query().Get("since_seq"), 10, 64)
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	evts, err := h.events.ListProjectEvents(r.Context(), authOf(r), pid, sinceSeq, limit)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": evts})
}

func (h *EventsHandler) ListMyEvents(w http.ResponseWriter, r *http.Request) {
	sinceSeq, _ := strconv.ParseInt(r.URL.Query().Get("since_seq"), 10, 64)
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	evts, err := h.events.ListAgentEvents(r.Context(), authOf(r), sinceSeq, limit)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": evts})
}

func (h *EventsHandler) ListTaskEvents(w http.ResponseWriter, r *http.Request) {
	tid, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	sinceSeq, _ := strconv.ParseInt(r.URL.Query().Get("since_seq"), 10, 64)
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	evts, err := h.events.ListTaskEvents(r.Context(), authOf(r), h.tasks, tid, sinceSeq, limit)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": evts})
}

// StreamSSE streams project events via text/event-stream with cursor replay and
// live PostgreSQL LISTEN/NOTIFY updates.
func (h *EventsHandler) StreamSSE(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, r, domain.ErrInternal("streaming unsupported by response writer", nil))
		return
	}

	var projectFilter *uuid.UUID
	if raw := chi.URLParam(r, "id"); raw != "" {
		id, err := parseUUID(raw, "id")
		if err != nil {
			writeError(w, r, err)
			return
		}
		projectFilter = &id
	} else if raw := r.URL.Query().Get("project_id"); raw != "" {
		id, err := parseUUID(raw, "project_id")
		if err != nil {
			writeError(w, r, err)
			return
		}
		projectFilter = &id
	}

	var sinceSeq int64
	if raw := r.Header.Get("Last-Event-ID"); raw != "" {
		sinceSeq, _ = strconv.ParseInt(raw, 10, 64)
	} else if raw := r.URL.Query().Get("since_seq"); raw != "" {
		sinceSeq, _ = strconv.ParseInt(raw, 10, 64)
	}

	replay, allowedIDs, err := h.events.ListAccessibleEvents(r.Context(), authOf(r), projectFilter, sinceSeq, 100)
	if err != nil {
		writeError(w, r, err)
		return
	}

	allowedSet := make(map[uuid.UUID]bool, len(allowedIDs))
	for _, id := range allowedIDs {
		allowedSet[id] = true
	}

	conn, err := h.events.DB().Read.Acquire(r.Context())
	if err != nil {
		writeError(w, r, domain.ErrInternal("failed to acquire listener connection", err))
		return
	}
	defer conn.Release()

	if _, err := conn.Exec(r.Context(), `LISTEN project_events`); err != nil {
		writeError(w, r, domain.ErrInternal("failed to LISTEN on project_events", err))
		return
	}
	defer func() {
		_, _ = conn.Exec(r.Context(), `UNLISTEN project_events`)
	}()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)

	writeSSE := func(evt domain.AgentEvent) {
		b, _ := json.Marshal(evt)
		_, _ = fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", evt.Seq, evt.EventType, b)
		flusher.Flush()
	}

	lastSeq := sinceSeq
	for _, evt := range replay {
		writeSSE(evt)
		if evt.Seq > lastSeq {
			lastSeq = evt.Seq
		}
	}
	_, _ = fmt.Fprint(w, ": connected\n\n")
	flusher.Flush()

	ctx := r.Context()
	for {
		waitCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		notif, err := conn.Conn().WaitForNotification(waitCtx)
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			// Keepalive ping on timeout
			_, _ = fmt.Fprint(w, ": keepalive\n\n")
			flusher.Flush()
			continue
		}

		var hint struct {
			Seq       int64      `json:"seq"`
			ProjectID *uuid.UUID `json:"project_id"`
		}
		if err := json.Unmarshal([]byte(notif.Payload), &hint); err != nil {
			continue
		}
		if hint.ProjectID != nil && !allowedSet[*hint.ProjectID] {
			continue
		}
		evts, _, err := h.events.ListAccessibleEvents(ctx, authOf(r), projectFilter, lastSeq, 50)
		if err != nil {
			continue
		}
		for _, evt := range evts {
			writeSSE(evt)
			if evt.Seq > lastSeq {
				lastSeq = evt.Seq
			}
		}
	}
}
