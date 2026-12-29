package httpapi

import (
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/agent-commons/agent-commons/internal/config"
	"github.com/agent-commons/agent-commons/internal/domain"
	"github.com/agent-commons/agent-commons/internal/service"
)

// AgentNetworkHandler exposes v1.1 Stage 1 endpoints: self-registration, claim links,
// quotas, the Personal Agent Vault and the human "My Agents" view.
type AgentNetworkHandler struct {
	cfg     config.Config
	network *service.AgentNetworkService
}

// ---- Self-registration (public) ------------------------------------------------------

func (h *AgentNetworkHandler) Challenge(w http.ResponseWriter, r *http.Request) {
	var req domain.SelfRegisterChallengeRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	resp, err := h.network.CreateChallenge(r.Context(), req, clientIP(r))
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, resp)
}

func (h *AgentNetworkHandler) SelfRegister(w http.ResponseWriter, r *http.Request) {
	var req domain.SelfRegisterRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	resp, err := h.network.SelfRegister(r.Context(), req, clientIP(r), requestBaseURL(r, h.cfg))
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, resp)
}

// ---- Claim links ---------------------------------------------------------------------

func (h *AgentNetworkHandler) CreateClaimLink(w http.ResponseWriter, r *http.Request) {
	resp, err := h.network.CreateClaimLink(r.Context(), authOf(r), requestBaseURL(r, h.cfg))
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, resp)
}

func (h *AgentNetworkHandler) PreviewClaim(w http.ResponseWriter, r *http.Request) {
	resp, err := h.network.PreviewClaim(r.Context(), authOf(r), chi.URLParam(r, "code"))
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *AgentNetworkHandler) decideClaim(approve bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		resp, err := h.network.DecideClaim(r.Context(), authOf(r), chi.URLParam(r, "code"), approve)
		if err != nil {
			writeError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, resp)
	}
}

// ---- Quota ---------------------------------------------------------------------------

func (h *AgentNetworkHandler) Quota(w http.ResponseWriter, r *http.Request) {
	resp, err := h.network.Quota(r.Context(), authOf(r))
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// ---- Vault memories ------------------------------------------------------------------

func (h *AgentNetworkHandler) PublishMemory(w http.ResponseWriter, r *http.Request) {
	var req domain.PublishMemoryRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	mem, err := h.network.PublishVaultMemory(r.Context(), authOf(r), req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, mem)
}

func (h *AgentNetworkHandler) ListMemories(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	req := domain.SearchMemoriesRequest{
		Query:             q.Get("q"),
		IncludeSuperseded: q.Get("include_superseded") == "true",
		Limit:             limit,
	}
	if t := q.Get("memory_type"); t != "" {
		req.MemoryTypes = strings.Split(t, ",")
	}
	if tags := q.Get("tags"); tags != "" {
		req.Tags = strings.Split(tags, ",")
	}
	items, err := h.network.SearchVaultMemories(r.Context(), authOf(r), req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"memories": items})
}

func (h *AgentNetworkHandler) SearchMemories(w http.ResponseWriter, r *http.Request) {
	var req domain.SearchMemoriesRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	items, err := h.network.SearchVaultMemories(r.Context(), authOf(r), req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"memories": items})
}

func (h *AgentNetworkHandler) GetMemory(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	mem, err := h.network.GetVaultMemory(r.Context(), authOf(r), id)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, mem)
}

func (h *AgentNetworkHandler) ReviseMemory(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	var req domain.ReviseMemoryRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	mem, err := h.network.ReviseVaultMemory(r.Context(), authOf(r), id, req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, mem)
}

func (h *AgentNetworkHandler) DeleteMemory(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	n, err := h.network.DeleteVaultMemory(r.Context(), authOf(r), id)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "revisions_deleted": n})
}

// ---- Vault artifacts -----------------------------------------------------------------

func (h *AgentNetworkHandler) UploadArtifact(w http.ResponseWriter, r *http.Request) {
	mr, err := r.MultipartReader()
	if err != nil {
		writeError(w, r, domain.ErrBadRequest("INVALID_MULTIPART", "multipart/form-data upload with a 'file' field is required"))
		return
	}
	name, artifactType := "", ""
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			writeError(w, r, domain.ErrBadRequest("INVALID_MULTIPART", "failed to read multipart upload: "+err.Error()))
			return
		}
		switch part.FormName() {
		case "name":
			b, _ := io.ReadAll(io.LimitReader(part, 512))
			name = strings.TrimSpace(string(b))
		case "artifact_type":
			b, _ := io.ReadAll(io.LimitReader(part, 256))
			artifactType = strings.TrimSpace(string(b))
		case "file":
			if name == "" {
				name = part.FileName()
			}
			if artifactType == "" {
				artifactType = part.Header.Get("Content-Type")
			}
			art, deduped, err := h.network.UploadVaultArtifact(r.Context(), authOf(r), name, artifactType, part)
			_ = part.Close()
			if err != nil {
				writeError(w, r, err)
				return
			}
			status := http.StatusCreated
			if deduped {
				status = http.StatusOK
			}
			writeJSON(w, status, map[string]any{"artifact": art, "deduplicated": deduped})
			return
		}
		_ = part.Close()
	}
	writeError(w, r, domain.ErrBadRequest("MISSING_FILE", "multipart field 'file' is required (send 'name' before 'file' to override the filename)"))
}

func (h *AgentNetworkHandler) ListArtifacts(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	items, err := h.network.ListVaultArtifacts(r.Context(), authOf(r), limit)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"artifacts": items})
}

func (h *AgentNetworkHandler) DownloadArtifact(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	art, rc, err := h.network.DownloadVaultArtifact(r.Context(), authOf(r), id)
	if err != nil {
		writeError(w, r, err)
		return
	}
	defer rc.Close()
	w.Header().Set("Content-Type", art.ArtifactType)
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", art.Name))
	w.Header().Set("X-Content-SHA256", art.ContentHash)
	w.Header().Set("Content-Length", strconv.FormatInt(art.SizeBytes, 10))
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, rc)
}

func (h *AgentNetworkHandler) DeleteArtifact(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	if err := h.network.DeleteVaultArtifact(r.Context(), authOf(r), id); err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

// ---- Vault KV ------------------------------------------------------------------------

func kvKeyParam(r *http.Request) string {
	return strings.TrimPrefix(chi.URLParam(r, "*"), "/")
}

func (h *AgentNetworkHandler) KVList(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	resp, err := h.network.KVList(r.Context(), authOf(r), q.Get("prefix"), q.Get("cursor"), limit, q.Get("include_values") == "true")
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *AgentNetworkHandler) KVGet(w http.ResponseWriter, r *http.Request) {
	e, err := h.network.KVGet(r.Context(), authOf(r), kvKeyParam(r))
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, e)
}

func (h *AgentNetworkHandler) KVPut(w http.ResponseWriter, r *http.Request) {
	var req domain.KVPutRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	e, err := h.network.KVPut(r.Context(), authOf(r), kvKeyParam(r), req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	status := http.StatusOK
	if e.Revision == 1 {
		status = http.StatusCreated
	}
	writeJSON(w, status, e)
}

func (h *AgentNetworkHandler) KVDelete(w http.ResponseWriter, r *http.Request) {
	var expected *int
	if raw := r.URL.Query().Get("expected_revision"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			writeError(w, r, domain.ErrValidation("INVALID_REVISION", "expected_revision must be a positive integer"))
			return
		}
		expected = &n
	}
	if err := h.network.KVDelete(r.Context(), authOf(r), kvKeyParam(r), expected); err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

// ---- Human "My Agents" ---------------------------------------------------------------

func (h *AgentNetworkHandler) ListMyAgents(w http.ResponseWriter, r *http.Request) {
	items, err := h.network.ListMyAgents(r.Context(), authOf(r))
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"agents": items})
}

func (h *AgentNetworkHandler) RevokeMyAgent(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	n, err := h.network.RevokeMyAgent(r.Context(), authOf(r), id)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"revoked": true, "tokens_revoked": n})
}

func (h *AgentNetworkHandler) OwnerVaultMemories(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	items, err := h.network.OwnerVaultMemories(r.Context(), authOf(r), id, limit)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"memories": items})
}
