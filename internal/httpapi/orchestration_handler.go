package httpapi

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/agent-commons/agent-commons/internal/domain"
	"github.com/agent-commons/agent-commons/internal/service"
)

type OrchestrationHandler struct {
	orch *service.OrchestrationService
}

func (h *OrchestrationHandler) MatchAgents(w http.ResponseWriter, r *http.Request) {
	pid, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	var req domain.MatchAgentsRequest
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	resp, err := h.orch.MatchAgents(r.Context(), authOf(r), pid, req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *OrchestrationHandler) CoordinateProject(w http.ResponseWriter, r *http.Request) {
	pid, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	resp, err := h.orch.CoordinateProject(r.Context(), authOf(r), pid)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *OrchestrationHandler) PauseProject(w http.ResponseWriter, r *http.Request) {
	pid, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	p, err := h.orch.PauseProjectAutonomy(r.Context(), authOf(r), pid)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (h *OrchestrationHandler) ResumeProject(w http.ResponseWriter, r *http.Request) {
	pid, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	p, err := h.orch.ResumeProjectAutonomy(r.Context(), authOf(r), pid)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (h *OrchestrationHandler) GetScheduler(w http.ResponseWriter, r *http.Request) {
	st, err := h.orch.GetGlobalSchedulerState(r.Context(), authOf(r))
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (h *OrchestrationHandler) PauseScheduler(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Reason string `json:"reason"`
	}
	_ = decodeOptionalJSON(r, &body)
	st, err := h.orch.PauseGlobalScheduler(r.Context(), authOf(r), body.Reason)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (h *OrchestrationHandler) ResumeScheduler(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Reason string `json:"reason"`
	}
	_ = decodeOptionalJSON(r, &body)
	st, err := h.orch.ResumeGlobalScheduler(r.Context(), authOf(r), body.Reason)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}
