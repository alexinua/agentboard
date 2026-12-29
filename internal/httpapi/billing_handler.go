package httpapi

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/agent-commons/agent-commons/internal/domain"
	"github.com/agent-commons/agent-commons/internal/service"
)

// BillingHandler exposes multi-human team invite & SaaS billing endpoints.
type BillingHandler struct {
	billing *service.BillingService
}

func (h *BillingHandler) ListPlans(w http.ResponseWriter, r *http.Request) {
	plans, err := h.billing.ListPlans(r.Context())
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"plans": plans})
}

func (h *BillingHandler) GetWorkspaceBilling(w http.ResponseWriter, r *http.Request) {
	wsID, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	resp, err := h.billing.GetWorkspaceBilling(r.Context(), authOf(r), wsID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *BillingHandler) UpdateBillingProfile(w http.ResponseWriter, r *http.Request) {
	wsID, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	var req domain.UpdateBillingProfileRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	sub, err := h.billing.UpdateBillingProfile(r.Context(), authOf(r), wsID, req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, sub)
}

func (h *BillingHandler) AdminSetPlan(w http.ResponseWriter, r *http.Request) {
	wsID, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	var req domain.AdminSetWorkspacePlanRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	resp, err := h.billing.AdminSetPlan(r.Context(), authOf(r), wsID, req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *BillingHandler) ListMembers(w http.ResponseWriter, r *http.Request) {
	wsID, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	members, err := h.billing.ListMembers(r.Context(), authOf(r), wsID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"members": members})
}

func (h *BillingHandler) CreateMemberInvite(w http.ResponseWriter, r *http.Request) {
	wsID, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	var req domain.CreateMemberInviteRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	inv, err := h.billing.CreateMemberInvite(r.Context(), authOf(r), wsID, req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, inv)
}

func (h *BillingHandler) AcceptMemberInvite(w http.ResponseWriter, r *http.Request) {
	code := chi.URLParam(r, "code")
	wsID, role, err := h.billing.AcceptMemberInvite(r.Context(), authOf(r), code)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"workspace_id": wsID, "role": role})
}

func (h *BillingHandler) RemoveMember(w http.ResponseWriter, r *http.Request) {
	wsID, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	userID, err := parseUUID(chi.URLParam(r, "user_id"), "user_id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	if err := h.billing.RemoveMember(r.Context(), authOf(r), wsID, userID); err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"removed": true})
}
