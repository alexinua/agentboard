package httpapi

import (
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/agent-commons/agent-commons/internal/domain"
	"github.com/agent-commons/agent-commons/internal/service"
)

type KnowledgeHandler struct {
	knowledge *service.KnowledgeService
}

func (h *KnowledgeHandler) PublishMemory(w http.ResponseWriter, r *http.Request) {
	pid, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	var req domain.PublishMemoryRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	mem, err := h.knowledge.PublishMemory(r.Context(), authOf(r), pid, req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, mem)
}

func (h *KnowledgeHandler) ListMemories(w http.ResponseWriter, r *http.Request) {
	pid, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	req := domain.SearchMemoriesRequest{
		Query:             r.URL.Query().Get("q"),
		IncludeSuperseded: r.URL.Query().Get("include_superseded") == "true",
		IncludeHistorical: r.URL.Query().Get("include_historical") == "true",
		IncludeDeleted:    r.URL.Query().Get("include_deleted") == "true",
		OnlyDeleted:       r.URL.Query().Get("only_deleted") == "true",
		Limit:             limit,
	}
	if rawAsOf := strings.TrimSpace(r.URL.Query().Get("as_of")); rawAsOf != "" {
		t, err := time.Parse(time.RFC3339, rawAsOf)
		if err != nil {
			writeError(w, r, domain.ErrValidation("INVALID_AS_OF", "as_of must be an RFC3339 timestamp"))
			return
		}
		req.AsOf = &t
	}
	if t := r.URL.Query().Get("memory_type"); t != "" {
		req.MemoryTypes = strings.Split(t, ",")
	}
	if s := r.URL.Query().Get("status"); s != "" {
		req.VerificationStatuses = strings.Split(s, ",")
	}
	if tags := r.URL.Query().Get("tags"); tags != "" {
		req.Tags = strings.Split(tags, ",")
	}
	items, err := h.knowledge.ListMemories(r.Context(), authOf(r), pid, req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"memories": items})
}

func (h *KnowledgeHandler) SearchMemories(w http.ResponseWriter, r *http.Request) {
	var req domain.SearchMemoriesRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	items, err := h.knowledge.SearchMemories(r.Context(), authOf(r), req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"memories": items})
}

func (h *KnowledgeHandler) GetMemory(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	mem, err := h.knowledge.GetMemory(r.Context(), authOf(r), id)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, mem)
}

func (h *KnowledgeHandler) ReviseMemory(w http.ResponseWriter, r *http.Request) {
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
	mem, err := h.knowledge.ReviseMemory(r.Context(), authOf(r), id, req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, mem)
}

func (h *KnowledgeHandler) DeleteMemory(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	permanent := r.URL.Query().Get("permanent") == "true"
	deletedAt, err := h.knowledge.DeleteMemory(r.Context(), authOf(r), id, permanent)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if permanent {
		writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "permanent": true})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "permanent": false, "deleted_at": deletedAt})
}

func (h *KnowledgeHandler) RestoreMemory(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	mem, err := h.knowledge.RestoreMemory(r.Context(), authOf(r), id)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, mem)
}

func (h *KnowledgeHandler) SetMemoryOutcome(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	var req struct {
		OutcomeStatus string `json:"outcome_status"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	mem, err := h.knowledge.SetMemoryOutcome(r.Context(), authOf(r), id, req.OutcomeStatus)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, mem)
}

func (h *KnowledgeHandler) GetPromptCapsule(w http.ResponseWriter, r *http.Request) {
	pid, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	budget, _ := strconv.Atoi(r.URL.Query().Get("budget"))
	capsule, err := h.knowledge.GetPromptCapsule(r.Context(), authOf(r), pid, budget)
	if err != nil {
		writeError(w, r, err)
		return
	}
	w.Header().Set("ETag", capsule.ETag)
	w.Header().Set("Cache-Control", "private, must-revalidate")
	if inm := strings.TrimSpace(r.Header.Get("If-None-Match")); inm != "" {
		for _, part := range strings.Split(inm, ",") {
			if strings.TrimSpace(part) == capsule.ETag || strings.TrimSpace(part) == "*" {
				w.WriteHeader(http.StatusNotModified)
				return
			}
		}
	}
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	writeJSON(w, http.StatusOK, capsule)
}

func (h *KnowledgeHandler) ExportProject(w http.ResponseWriter, r *http.Request) {
	pid, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	if format == "" {
		format = "json"
	}
	exp, md, err := h.knowledge.ExportProject(r.Context(), authOf(r), pid, format)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if format == "markdown" || format == "md" {
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", exp.Project.Slug+"-export.md"))
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, md)
		return
	}
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", exp.Project.Slug+"-export.json"))
	writeJSON(w, http.StatusOK, exp)
}

func (h *KnowledgeHandler) VerifyMemory(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	var req domain.VerifyRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	v, newStatus, err := h.knowledge.VerifyMemory(r.Context(), authOf(r), id, req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"verification": v, "verification_status": newStatus})
}

func (h *KnowledgeHandler) ChallengeMemory(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	var req domain.VerifyRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	req.Verdict = domain.VerdictRefuted
	v, newStatus, err := h.knowledge.VerifyMemory(r.Context(), authOf(r), id, req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"verification": v, "verification_status": newStatus})
}

func (h *KnowledgeHandler) AttachMemoryEvidence(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	var req domain.EvidenceInput
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	ev, err := h.knowledge.AttachMemoryEvidence(r.Context(), authOf(r), id, req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, ev)
}

func (h *KnowledgeHandler) SubmitContribution(w http.ResponseWriter, r *http.Request) {
	pid, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	var req domain.SubmitContributionRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	c, err := h.knowledge.SubmitContribution(r.Context(), authOf(r), pid, req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, c)
}

func (h *KnowledgeHandler) ListContributions(w http.ResponseWriter, r *http.Request) {
	pid, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	items, err := h.knowledge.ListContributions(r.Context(), authOf(r), pid, limit)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"contributions": items})
}

func (h *KnowledgeHandler) GetContribution(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	c, err := h.knowledge.GetContribution(r.Context(), authOf(r), id)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, c)
}

func (h *KnowledgeHandler) SupersedeContribution(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	var req domain.SupersedeContributionRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	c, err := h.knowledge.SupersedeContribution(r.Context(), authOf(r), id, req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, c)
}

func (h *KnowledgeHandler) AttachContributionEvidence(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	var req domain.EvidenceInput
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	ev, err := h.knowledge.AttachContributionEvidence(r.Context(), authOf(r), id, req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, ev)
}

func (h *KnowledgeHandler) ReviewContribution(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	var req domain.VerifyRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	v, newStatus, err := h.knowledge.ReviewContribution(r.Context(), authOf(r), id, req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"verification": v, "status": newStatus})
}

func (h *KnowledgeHandler) UploadArtifact(w http.ResponseWriter, r *http.Request) {
	pid, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	if err := r.ParseMultipartForm(10 << 20); err != nil {
		writeError(w, r, domain.ErrBadRequest("INVALID_MULTIPART", "failed to parse multipart upload: "+err.Error()))
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		writeError(w, r, domain.ErrBadRequest("MISSING_FILE", "multipart field 'file' is required"))
		return
	}
	defer file.Close()

	name := r.FormValue("name")
	if name == "" {
		name = header.Filename
	}
	artifactType := r.FormValue("artifact_type")
	if artifactType == "" {
		artifactType = header.Header.Get("Content-Type")
	}
	version := r.FormValue("version")
	var contribID *uuid.UUID
	if raw := r.FormValue("contribution_id"); raw != "" {
		parsed, err := parseUUID(raw, "contribution_id")
		if err != nil {
			writeError(w, r, err)
			return
		}
		contribID = &parsed
	}

	art, err := h.knowledge.UploadArtifact(r.Context(), authOf(r), pid, contribID, name, artifactType, version, file)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, art)
}

func (h *KnowledgeHandler) ListArtifacts(w http.ResponseWriter, r *http.Request) {
	pid, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	items, err := h.knowledge.ListArtifacts(r.Context(), authOf(r), pid, limit)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"artifacts": items})
}

func (h *KnowledgeHandler) DownloadArtifact(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	art, rc, err := h.knowledge.DownloadArtifact(r.Context(), authOf(r), id)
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
