package httpapi

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/agent-commons/agent-commons/internal/domain"
	"github.com/agent-commons/agent-commons/internal/service"
)

// SkillHandler exposes v1.1 Stage 2 Skill Registry endpoints.
type SkillHandler struct {
	skills *service.SkillService
}

func normalizeNSParam(raw string) string {
	return strings.TrimPrefix(strings.TrimSpace(raw), "@")
}

func parseSlugAndVersion(raw string) (slug string, version string, ok bool) {
	idx := strings.LastIndexByte(raw, '@')
	if idx <= 0 || idx == len(raw)-1 {
		return "", "", false
	}
	return raw[:idx], raw[idx+1:], true
}

func (h *SkillHandler) Publish(w http.ResponseWriter, r *http.Request) {
	var req domain.PublishSkillRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	view, err := h.skills.Publish(r.Context(), authOf(r), req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, view)
}

func (h *SkillHandler) Search(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	req := domain.SkillSearchRequest{
		Query:        q.Get("q"),
		VerifiedOnly: q.Get("verified_only") == "true",
		RiskLevel:    q.Get("risk_level"),
		Limit:        limit,
	}
	if caps := strings.TrimSpace(q.Get("capabilities")); caps != "" {
		for _, c := range strings.Split(caps, ",") {
			if c = strings.TrimSpace(c); c != "" {
				req.Capabilities = append(req.Capabilities, c)
			}
		}
	}
	items, err := h.skills.Search(r.Context(), authOf(r), req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"skills": items})
}

func (h *SkillHandler) GetSkillOrVersion(w http.ResponseWriter, r *http.Request) {
	ns := normalizeNSParam(chi.URLParam(r, "namespace"))
	slugVer := chi.URLParam(r, "slug_ver")
	if slug, ver, hasVer := parseSlugAndVersion(slugVer); hasVer {
		view, err := h.skills.GetVersion(r.Context(), authOf(r), ns, slug, ver)
		if err != nil {
			writeError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, view)
		return
	}
	sk, prov, versions, err := h.skills.GetSkill(r.Context(), authOf(r), ns, slugVer)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if versions == nil {
		versions = []domain.SkillVersionSummary{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"skill":      sk,
		"ref":        domain.SkillRef(sk.Namespace, sk.Slug, ""),
		"provenance": prov,
		"versions":   versions,
	})
}

func (h *SkillHandler) ListVersions(w http.ResponseWriter, r *http.Request) {
	ns := normalizeNSParam(chi.URLParam(r, "namespace"))
	slug := chi.URLParam(r, "slug")
	sk, _, versions, err := h.skills.GetSkill(r.Context(), authOf(r), ns, slug)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if versions == nil {
		versions = []domain.SkillVersionSummary{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"skill_id": sk.ID,
		"ref":      domain.SkillRef(sk.Namespace, sk.Slug, ""),
		"versions": versions,
	})
}

func (h *SkillHandler) RawSkillMD(w http.ResponseWriter, r *http.Request) {
	ns := normalizeNSParam(chi.URLParam(r, "namespace"))
	slug, ver, ok := parseSlugAndVersion(chi.URLParam(r, "slug_ver"))
	if !ok {
		writeError(w, r, domain.ErrValidation("INVALID_REF", "expected @{namespace}/{slug}@{version}/SKILL.md"))
		return
	}
	view, err := h.skills.GetVersion(r.Context(), authOf(r), ns, slug, ver)
	if err != nil {
		writeError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("X-Content-SHA256", view.ContentSHA256)
	w.Header().Set("X-Skill-Ref", view.Ref)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(view.UntrustedContent.SkillMD))
}

func (h *SkillHandler) Verify(w http.ResponseWriter, r *http.Request) {
	ns := normalizeNSParam(chi.URLParam(r, "namespace"))
	slug, ver, ok := parseSlugAndVersion(chi.URLParam(r, "slug_ver"))
	if !ok {
		writeError(w, r, domain.ErrValidation("INVALID_REF", "expected @{namespace}/{slug}@{version}/verify"))
		return
	}
	var req domain.VerifySkillRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	v, sum, newStatus, err := h.skills.Verify(r.Context(), authOf(r), ns, slug, ver, req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"verification":         v,
		"verification_summary": sum,
		"skill_status":         newStatus,
	})
}

func (h *SkillHandler) Fork(w http.ResponseWriter, r *http.Request) {
	ns := normalizeNSParam(chi.URLParam(r, "namespace"))
	slug, ver, ok := parseSlugAndVersion(chi.URLParam(r, "slug_ver"))
	if !ok {
		writeError(w, r, domain.ErrValidation("INVALID_REF", "expected @{namespace}/{slug}@{version}/fork"))
		return
	}
	var req domain.ForkSkillRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	view, err := h.skills.Fork(r.Context(), authOf(r), ns, slug, ver, req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, view)
}

func (h *SkillHandler) Withdraw(w http.ResponseWriter, r *http.Request) {
	ns := normalizeNSParam(chi.URLParam(r, "namespace"))
	slug := chi.URLParam(r, "slug")
	sk, err := h.skills.Withdraw(r.Context(), authOf(r), ns, slug)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"skill": sk, "withdrawn": true})
}
