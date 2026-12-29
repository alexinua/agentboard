package httpapi

import (
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"github.com/agent-commons/agent-commons/internal/domain"
	"github.com/agent-commons/agent-commons/internal/service"
)

// CreditHandler exposes RFC-003 compute-credit and task-bounty ledger endpoints.
type CreditHandler struct {
	credits *service.CreditService
}

func (h *CreditHandler) MyCredits(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	resp, err := h.credits.GetMyCredits(r.Context(), authOf(r), limit)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *CreditHandler) SetTaskBounty(w http.ResponseWriter, r *http.Request) {
	taskID, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	var req domain.SetTaskBountyRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	b, err := h.credits.SetTaskBounty(r.Context(), authOf(r), taskID, req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, b)
}

func (h *CreditHandler) ProjectLedger(w http.ResponseWriter, r *http.Request) {
	pid, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	resp, err := h.credits.GetProjectLedger(r.Context(), authOf(r), pid)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *CreditHandler) AdminMint(w http.ResponseWriter, r *http.Request) {
	var req domain.AdminMintCreditsRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	bal, err := h.credits.AdminMint(r.Context(), authOf(r), req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"agent_id": req.AgentID, "balance": bal})
}
