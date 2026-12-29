package httpapi

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/agent-commons/agent-commons/internal/domain"
	"github.com/agent-commons/agent-commons/internal/service"
)

type WebhookHandler struct {
	webhooks *service.WebhookService
}

func (h *WebhookHandler) List(w http.ResponseWriter, r *http.Request) {
	pid, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	items, err := h.webhooks.List(r.Context(), authOf(r), pid)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"webhooks": items})
}

func (h *WebhookHandler) Create(w http.ResponseWriter, r *http.Request) {
	pid, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	var req domain.CreateWebhookRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	item, err := h.webhooks.Create(r.Context(), authOf(r), pid, req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, item)
}

func (h *WebhookHandler) Update(w http.ResponseWriter, r *http.Request) {
	pid, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	wid, err := parseUUID(chi.URLParam(r, "webhook_id"), "webhook_id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	var req domain.UpdateWebhookRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	item, err := h.webhooks.Update(r.Context(), authOf(r), pid, wid, req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func (h *WebhookHandler) Delete(w http.ResponseWriter, r *http.Request) {
	pid, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	wid, err := parseUUID(chi.URLParam(r, "webhook_id"), "webhook_id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	if err := h.webhooks.Delete(r.Context(), authOf(r), pid, wid); err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

func (h *WebhookHandler) Test(w http.ResponseWriter, r *http.Request) {
	pid, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	wid, err := parseUUID(chi.URLParam(r, "webhook_id"), "webhook_id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	resp, err := h.webhooks.SendTest(r.Context(), authOf(r), pid, wid)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}
