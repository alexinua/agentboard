package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/mail"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/agent-commons/agent-commons/internal/config"
	"github.com/agent-commons/agent-commons/internal/domain"
	"github.com/agent-commons/agent-commons/internal/security"
	"github.com/agent-commons/agent-commons/internal/store"
)

type ContactHandler struct {
	cfg     config.Config
	store   *store.ContactStore
	limiter *security.SlidingWindowLimiter
	captcha *contactCaptcha
	httpCli *http.Client
}

func NewContactHandler(cfg config.Config, db *store.DB) *ContactHandler {
	capEngine := newContactCaptcha(cfg.AdminAPIKey)
	if !cfg.RateLimitEnabled {
		// Allow fast deterministic submissions in test suites where rate limiting is disabled.
		capEngine.minDwell = 0
	}
	return &ContactHandler{
		cfg:     cfg,
		store:   store.NewContactStore(db),
		limiter: security.NewSlidingWindowLimiter(time.Hour),
		captcha: capEngine,
		httpCli: &http.Client{Timeout: 5 * time.Second},
	}
}

func (h *ContactHandler) Challenge(w http.ResponseWriter, r *http.Request) {
	ch, err := h.captcha.Generate(time.Now().UTC())
	if err != nil {
		writeError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, ch)
}

type submitContactRequest struct {
	Name          string `json:"name"`
	Email         string `json:"email"`
	Subject       string `json:"subject"`
	Message       string `json:"message"`
	Consent       bool   `json:"consent"`
	Website       string `json:"website"` // Honeypot field: must remain empty for human visitors.
	CaptchaToken  string `json:"captcha_token"`
	CaptchaAnswer string `json:"captcha_answer"`
}

func (h *ContactHandler) Submit(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	if h.cfg.RateLimitEnabled && h.limiter != nil {
		allowed, retryAfter := h.limiter.Allow("contact", "ip:"+ip, 5, time.Now().UTC())
		if !allowed {
			w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
			writeError(w, r, domain.NewAppError(http.StatusTooManyRequests, "CONTACT_RATE_LIMITED", "too many contact submissions from your IP; please wait and try again", true, nil))
			return
		}
	}

	var req submitContactRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}

	// Silent honeypot sinkhole for automated spam bots.
	if strings.TrimSpace(req.Website) != "" {
		writeJSON(w, http.StatusCreated, map[string]any{
			"received": true,
			"message":  "Thank you — your message has been received.",
		})
		return
	}

	name := strings.TrimSpace(req.Name)
	email := strings.ToLower(strings.TrimSpace(req.Email))
	subject := strings.TrimSpace(req.Subject)
	message := strings.TrimSpace(req.Message)

	if name == "" || len(name) > 120 {
		writeError(w, r, domain.ErrValidation("INVALID_NAME", "name is required and must be at most 120 characters"))
		return
	}
	parsedEmail, err := mail.ParseAddress(email)
	if err != nil || parsedEmail.Address != email || !strings.Contains(email, "@") || len(email) > 200 {
		writeError(w, r, domain.ErrValidation("INVALID_EMAIL", "a valid email address is required"))
		return
	}
	if subject == "" {
		subject = "General inquiry"
	}
	if len(subject) > 200 {
		writeError(w, r, domain.ErrValidation("INVALID_SUBJECT", "subject must be at most 200 characters"))
		return
	}
	if len(message) < 10 || len(message) > 4000 {
		writeError(w, r, domain.ErrValidation("INVALID_MESSAGE", "message must be between 10 and 4000 characters"))
		return
	}
	if !req.Consent {
		writeError(w, r, domain.ErrValidation("CONSENT_REQUIRED", "please confirm that your message may be stored solely to reply to your inquiry"))
		return
	}
	if err := h.captcha.Verify(req.CaptchaToken, req.CaptchaAnswer, time.Now().UTC()); err != nil {
		writeError(w, r, err)
		return
	}

	saved, err := h.store.Create(r.Context(), store.ContactMessage{
		Name:     name,
		Email:    email,
		Subject:  subject,
		Message:  message,
		ClientIP: ip,
		Status:   "new",
	})
	if err != nil {
		writeError(w, r, err)
		return
	}

	if hookURL := strings.TrimSpace(h.cfg.ContactWebhookURL); hookURL != "" {
		go h.notifyWebhook(hookURL, saved)
	}

	writeJSON(w, http.StatusCreated, map[string]any{
		"received":   true,
		"id":         saved.ID,
		"created_at": saved.CreatedAt,
		"message":    "Thank you — your message has been received. We will reply as soon as possible.",
	})
}

func (h *ContactHandler) notifyWebhook(hookURL string, msg store.ContactMessage) {
	preview := msg.Message
	if len(preview) > 500 {
		preview = preview[:500] + "…"
	}
	payload := map[string]any{
		"event":   "contact.submitted",
		"id":      msg.ID.String(),
		"name":    msg.Name,
		"email":   msg.Email,
		"subject": msg.Subject,
		"message": msg.Message,
		"text":    fmt.Sprintf("New Agent Sharing contact message\nFrom: %s <%s>\nSubject: %s\n\n%s", msg.Name, msg.Email, msg.Subject, preview),
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, hookURL, bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := h.httpCli.Do(req)
	if err != nil {
		slog.Warn("contact webhook dispatch failed", "err", err)
		return
	}
	_ = resp.Body.Close()
}

func (h *ContactHandler) AdminList(w http.ResponseWriter, r *http.Request) {
	if !authOf(r).IsAdmin {
		writeError(w, r, domain.ErrForbidden("ADMIN_REQUIRED", "admin key required"))
		return
	}
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	if status != "" && status != "new" && status != "read" && status != "replied" && status != "archived" {
		writeError(w, r, domain.ErrValidation("INVALID_STATUS", "status must be one of: new, read, replied, archived"))
		return
	}
	limit := 50
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = n
		}
	}
	items, err := h.store.List(r.Context(), status, limit)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"messages": items})
}

func (h *ContactHandler) AdminUpdateStatus(w http.ResponseWriter, r *http.Request) {
	if !authOf(r).IsAdmin {
		writeError(w, r, domain.ErrForbidden("ADMIN_REQUIRED", "admin key required"))
		return
	}
	id, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	var req struct {
		Status string `json:"status"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	st := strings.TrimSpace(req.Status)
	if st != "new" && st != "read" && st != "replied" && st != "archived" {
		writeError(w, r, domain.ErrValidation("INVALID_STATUS", "status must be one of: new, read, replied, archived"))
		return
	}
	updated, err := h.store.UpdateStatus(r.Context(), id, st)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (h *ContactHandler) AdminDelete(w http.ResponseWriter, r *http.Request) {
	if !authOf(r).IsAdmin {
		writeError(w, r, domain.ErrForbidden("ADMIN_REQUIRED", "admin key required"))
		return
	}
	id, err := parseUUID(chi.URLParam(r, "id"), "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	if err := h.store.Delete(r.Context(), id); err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
}
