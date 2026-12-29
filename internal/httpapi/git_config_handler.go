package httpapi

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/agent-commons/agent-commons/internal/domain"
	"github.com/agent-commons/agent-commons/internal/service"
)

// GitConfigHandler exposes per-project Git provider settings and reviewer accept/merge gate endpoints.
type GitConfigHandler struct {
	gitCfg *service.GitConfigService
}

func (h *GitConfigHandler) GetConfig(w http.ResponseWriter, r *http.Request) {
	pid, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	cfg, err := h.gitCfg.GetProjectGitConfig(r.Context(), authOf(r), pid)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, cfg)
}

func (h *GitConfigHandler) UpdateConfig(w http.ResponseWriter, r *http.Request) {
	pid, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	var req domain.UpdateProjectGitConfigRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	cfg, err := h.gitCfg.UpdateProjectGitConfig(r.Context(), authOf(r), pid, req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, cfg)
}

func (h *GitConfigHandler) AcceptTask(w http.ResponseWriter, r *http.Request) {
	tid, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	var req domain.AcceptTaskRequest
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	resp, err := h.gitCfg.AcceptTask(r.Context(), authOf(r), tid, req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}
