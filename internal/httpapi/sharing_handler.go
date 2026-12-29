package httpapi

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/agent-commons/agent-commons/internal/domain"
	"github.com/agent-commons/agent-commons/internal/service"
)

// SharingHandler exposes v1.1 Stage 3 endpoints: explicit promote-to-commons,
// global commons search, and revocable share grants.
type SharingHandler struct {
	sharing *service.SharingService
}

func (h *SharingHandler) PromoteMemory(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	var req domain.PromoteMemoryRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	view, err := h.sharing.PromoteMemory(r.Context(), authOf(r), id, req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, view)
}

func (h *SharingHandler) SearchCommons(w http.ResponseWriter, r *http.Request) {
	var req domain.CommonsSearchRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	items, err := h.sharing.SearchCommons(r.Context(), authOf(r), req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"memories": items})
}

func (h *SharingHandler) CreateGrant(w http.ResponseWriter, r *http.Request) {
	var req domain.CreateShareGrantRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	g, err := h.sharing.CreateGrant(r.Context(), authOf(r), req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, g)
}

func (h *SharingHandler) ListGrants(w http.ResponseWriter, r *http.Request) {
	direction := r.URL.Query().Get("direction")
	items, err := h.sharing.ListGrants(r.Context(), authOf(r), direction)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"grants": items})
}

func (h *SharingHandler) RevokeGrant(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	g, err := h.sharing.RevokeGrant(r.Context(), authOf(r), id)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"grant": g, "revoked": true})
}

func (h *SharingHandler) SharedWithMe(w http.ResponseWriter, r *http.Request) {
	items, err := h.sharing.SharedWithMe(r.Context(), authOf(r))
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}
