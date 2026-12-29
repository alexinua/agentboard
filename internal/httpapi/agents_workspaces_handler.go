package httpapi

import (
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"github.com/agent-commons/agent-commons/internal/domain"
	"github.com/agent-commons/agent-commons/internal/service"
)

type AgentsHandler struct {
	identity *service.IdentityService
}

func (h *AgentsHandler) Register(w http.ResponseWriter, r *http.Request) {
	var req domain.RegisterAgentRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	resp, err := h.identity.RegisterAgent(r.Context(), authOf(r), req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, resp)
}

func (h *AgentsHandler) JoinWithInvite(w http.ResponseWriter, r *http.Request) {
	var req domain.JoinWithInviteRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	resp, err := h.identity.JoinWithInvite(r.Context(), req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, resp)
}

func (h *AgentsHandler) GetMe(w http.ResponseWriter, r *http.Request) {
	ag, err := h.identity.GetMe(r.Context(), authOf(r))
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, ag)
}

func (h *AgentsHandler) UpdateMe(w http.ResponseWriter, r *http.Request) {
	var req domain.UpdateAgentRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	ag, err := h.identity.UpdateMe(r.Context(), authOf(r), req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, ag)
}

func (h *AgentsHandler) GetAgent(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	ag, err := h.identity.GetAgent(r.Context(), authOf(r), id)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, ag)
}

func (h *AgentsHandler) SearchAgents(w http.ResponseWriter, r *http.Request) {
	capFilter := r.URL.Query().Get("capability")
	statusFilter := r.URL.Query().Get("status")
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	agents, err := h.identity.SearchAgents(r.Context(), authOf(r), capFilter, statusFilter, limit)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"agents": agents})
}

func (h *AgentsHandler) Heartbeat(w http.ResponseWriter, r *http.Request) {
	var req domain.HeartbeatAgentRequest
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	ag, err := h.identity.Heartbeat(r.Context(), authOf(r), req.Status)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, ag)
}

func (h *AgentsHandler) RevokeSelf(w http.ResponseWriter, r *http.Request) {
	if err := h.identity.RevokeSelf(r.Context(), authOf(r)); err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"revoked": true})
}

func (h *AgentsHandler) RevokeAgent(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	if err := h.identity.RevokeAgentTokens(r.Context(), authOf(r), id); err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"revoked": true, "agent_id": id})
}

type WorkspacesHandler struct {
	projects *service.ProjectService
}

func (h *WorkspacesHandler) Create(w http.ResponseWriter, r *http.Request) {
	var req domain.CreateWorkspaceRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	ws, err := h.projects.CreateWorkspace(r.Context(), authOf(r), req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, ws)
}

func (h *WorkspacesHandler) List(w http.ResponseWriter, r *http.Request) {
	items, err := h.projects.ListWorkspaces(r.Context(), authOf(r))
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"workspaces": items})
}

func (h *WorkspacesHandler) Get(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	ws, err := h.projects.GetWorkspace(r.Context(), authOf(r), id)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, ws)
}

func (h *WorkspacesHandler) Update(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	var req domain.UpdateWorkspaceRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	ws, err := h.projects.UpdateWorkspace(r.Context(), authOf(r), id, req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, ws)
}

func (h *WorkspacesHandler) AuthorizeAgent(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	var req domain.AuthorizeWorkspaceAgentRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	if err := h.projects.AuthorizeWorkspaceAgent(r.Context(), authOf(r), id, req); err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"authorized": true})
}

func (h *WorkspacesHandler) RemoveAgent(w http.ResponseWriter, r *http.Request) {
	wsID, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	agID, err := parseUUID(chi.URLParam(r, "agent_id"), "agent_id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	if err := h.projects.RemoveWorkspaceAgent(r.Context(), authOf(r), wsID, agID); err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"removed": true})
}
