package service

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/agent-commons/agent-commons/internal/domain"
	"github.com/agent-commons/agent-commons/internal/security"
	"github.com/agent-commons/agent-commons/internal/store"
)

type WebhookService struct {
	webhooks *store.WebhookStore
	projects *store.ProjectStore
	client   *http.Client

	// AllowInsecureLocalForTest disables HTTPS/private-IP checks ONLY in automated tests using httptest.Server.
	AllowInsecureLocalForTest bool
}

func NewWebhookService(webhooks *store.WebhookStore, projects *store.ProjectStore) *WebhookService {
	return &WebhookService{
		webhooks: webhooks,
		projects: projects,
		client:   &http.Client{Timeout: 5 * time.Second},
	}
}

func MaskWebhookURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "configured"
	}
	path := u.Path
	if len(path) > 12 {
		path = path[:8] + "…" + path[len(path)-4:]
	} else if path != "" {
		path = "/…"
	}
	return u.Scheme + "://" + u.Host + path
}

func toWebhookView(w domain.ProjectWebhook) domain.ProjectWebhookView {
	return domain.ProjectWebhookView{
		ID:              w.ID,
		ProjectID:       w.ProjectID,
		Name:            w.Name,
		Kind:            w.Kind,
		URLMasked:       MaskWebhookURL(w.URL),
		HasSecret:       w.Secret != "",
		Events:          w.Events,
		Enabled:         w.Enabled,
		LastStatusCode:  w.LastStatusCode,
		LastError:       w.LastError,
		LastDeliveredAt: w.LastDeliveredAt,
		CreatedAt:       w.CreatedAt,
		UpdatedAt:       w.UpdatedAt,
	}
}

func validateWebhookEvents(events []string) ([]string, error) {
	if len(events) == 0 {
		return []string{domain.EventTaskEscalatedToHuman}, nil
	}
	seen := make(map[string]bool, len(events))
	out := make([]string, 0, len(events))
	for _, ev := range events {
		ev = strings.TrimSpace(ev)
		if !domain.AllowedWebhookEvents[ev] {
			return nil, domain.ErrValidation("INVALID_WEBHOOK_EVENT", "unsupported webhook event: "+ev)
		}
		if !seen[ev] {
			seen[ev] = true
			out = append(out, ev)
		}
	}
	return out, nil
}

func (s *WebhookService) ValidateWebhookURL(raw string) error {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return domain.ErrValidation("INVALID_WEBHOOK_URL", "must be a valid absolute URL")
	}
	if !s.AllowInsecureLocalForTest && u.Scheme != "https" {
		return domain.ErrValidation("HTTPS_REQUIRED", "webhook URL must use https://")
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return domain.ErrValidation("INVALID_WEBHOOK_URL", "webhook URL scheme must be https or http")
	}
	if s.AllowInsecureLocalForTest {
		return nil
	}
	host := u.Hostname()
	if strings.EqualFold(host, "localhost") {
		return domain.ErrValidation("SSRF_BLOCKED", "localhost webhook URLs are not allowed")
	}
	if ip := net.ParseIP(host); ip != nil {
		if isPrivateOrLocalIP(ip) {
			return domain.ErrValidation("SSRF_BLOCKED", "private or loopback webhook IPs are not allowed")
		}
		return nil
	}
	ips, err := net.LookupIP(host)
	if err != nil {
		return domain.ErrValidation("DNS_LOOKUP_FAILED", "could not resolve webhook hostname")
	}
	for _, ip := range ips {
		if isPrivateOrLocalIP(ip) {
			return domain.ErrValidation("SSRF_BLOCKED", "webhook hostname resolves to a private or loopback IP")
		}
	}
	return nil
}

func isPrivateOrLocalIP(ip net.IP) bool {
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified()
}

func (s *WebhookService) requireMaintainer(ctx context.Context, ac *security.AuthContext, projectID uuid.UUID) error {
	if ac == nil {
		return domain.ErrUnauthorized("AUTH_REQUIRED", "authentication required")
	}
	if err := ac.RequireNotTaskGrant(); err != nil {
		return err
	}
	if ac.IsAdmin {
		return nil
	}
	if ac.Agent == nil {
		return domain.ErrUnauthorized("AUTH_REQUIRED", "authentication required")
	}
	role, err := s.projects.GetProjectAgentRole(ctx, projectID, ac.Agent.ID)
	if err != nil {
		return err
	}
	return security.CanSatisfyProjectRole(ac, role, domain.RoleMaintainer)
}

func (s *WebhookService) List(ctx context.Context, ac *security.AuthContext, projectID uuid.UUID) ([]domain.ProjectWebhookView, error) {
	if err := s.requireMaintainer(ctx, ac, projectID); err != nil {
		return nil, err
	}
	items, err := s.webhooks.ListByProject(ctx, projectID)
	if err != nil {
		return nil, err
	}
	views := make([]domain.ProjectWebhookView, 0, len(items))
	for _, w := range items {
		views = append(views, toWebhookView(w))
	}
	return views, nil
}

func (s *WebhookService) Create(ctx context.Context, ac *security.AuthContext, projectID uuid.UUID, req domain.CreateWebhookRequest) (domain.ProjectWebhookView, error) {
	if err := s.requireMaintainer(ctx, ac, projectID); err != nil {
		return domain.ProjectWebhookView{}, err
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return domain.ProjectWebhookView{}, domain.ErrValidation("NAME_REQUIRED", "webhook name is required")
	}
	kind := strings.TrimSpace(req.Kind)
	if kind != domain.WebhookKindSlack && kind != domain.WebhookKindGeneric {
		return domain.ProjectWebhookView{}, domain.ErrValidation("INVALID_KIND", "kind must be slack or webhook")
	}
	if err := s.ValidateWebhookURL(req.URL); err != nil {
		return domain.ProjectWebhookView{}, err
	}
	events, err := validateWebhookEvents(req.Events)
	if err != nil {
		return domain.ProjectWebhookView{}, err
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	w, err := s.webhooks.Create(ctx, domain.ProjectWebhook{
		ProjectID: projectID,
		Name:      name,
		Kind:      kind,
		URL:       strings.TrimSpace(req.URL),
		Secret:    strings.TrimSpace(req.Secret),
		Events:    events,
		Enabled:   enabled,
	})
	if err != nil {
		return domain.ProjectWebhookView{}, err
	}
	return toWebhookView(w), nil
}

func (s *WebhookService) Update(ctx context.Context, ac *security.AuthContext, projectID, webhookID uuid.UUID, req domain.UpdateWebhookRequest) (domain.ProjectWebhookView, error) {
	if err := s.requireMaintainer(ctx, ac, projectID); err != nil {
		return domain.ProjectWebhookView{}, err
	}
	if req.URL != nil {
		trimmed := strings.TrimSpace(*req.URL)
		if err := s.ValidateWebhookURL(trimmed); err != nil {
			return domain.ProjectWebhookView{}, err
		}
		req.URL = &trimmed
	}
	if req.Name != nil {
		trimmed := strings.TrimSpace(*req.Name)
		if trimmed == "" {
			return domain.ProjectWebhookView{}, domain.ErrValidation("NAME_REQUIRED", "webhook name cannot be empty")
		}
		req.Name = &trimmed
	}
	if req.Secret != nil {
		trimmed := strings.TrimSpace(*req.Secret)
		req.Secret = &trimmed
	}
	if req.Events != nil {
		evs, err := validateWebhookEvents(req.Events)
		if err != nil {
			return domain.ProjectWebhookView{}, err
		}
		req.Events = evs
	}
	w, err := s.webhooks.Update(ctx, projectID, webhookID, req)
	if err != nil {
		return domain.ProjectWebhookView{}, err
	}
	return toWebhookView(w), nil
}

func (s *WebhookService) Delete(ctx context.Context, ac *security.AuthContext, projectID, webhookID uuid.UUID) error {
	if err := s.requireMaintainer(ctx, ac, projectID); err != nil {
		return err
	}
	return s.webhooks.Delete(ctx, projectID, webhookID)
}

func (s *WebhookService) SendTest(ctx context.Context, ac *security.AuthContext, projectID, webhookID uuid.UUID) (domain.WebhookTestResponse, error) {
	if err := s.requireMaintainer(ctx, ac, projectID); err != nil {
		return domain.WebhookTestResponse{}, err
	}
	w, err := s.webhooks.Get(ctx, projectID, webhookID)
	if err != nil {
		return domain.WebhookTestResponse{}, err
	}
	code, delErr := s.deliver(ctx, w, "webhook.test", map[string]any{
		"project_id": projectID.String(),
		"message":    "Test notification from Agent Commons",
		"summary":    "Your Slack/webhook notification channel is connected and working.",
	})
	errStr := ""
	if delErr != nil {
		errStr = delErr.Error()
	}
	s.webhooks.RecordDelivery(ctx, w.ID, code, errStr)
	return domain.WebhookTestResponse{
		OK:         delErr == nil && code >= 200 && code < 300,
		StatusCode: code,
		Error:      errStr,
	}, nil
}

// DispatchAsync sends notifications asynchronously without blocking API callers.
func (s *WebhookService) DispatchAsync(projectID uuid.UUID, eventType string, data map[string]any) {
	if s == nil || s.webhooks == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		targets, err := s.webhooks.ListEnabledForEvent(ctx, projectID, eventType)
		if err != nil || len(targets) == 0 {
			return
		}
		for _, w := range targets {
			code, delErr := s.deliver(ctx, w, eventType, data)
			errStr := ""
			if delErr != nil {
				errStr = delErr.Error()
			}
			s.webhooks.RecordDelivery(ctx, w.ID, code, errStr)
		}
	}()
}

func (s *WebhookService) deliver(ctx context.Context, w domain.ProjectWebhook, eventType string, data map[string]any) (int, error) {
	var body []byte
	var err error
	if w.Kind == domain.WebhookKindSlack {
		title, _ := data["title"].(string)
		summary, _ := data["summary"].(string)
		if summary == "" {
			summary, _ = data["reason"].(string)
		}
		if summary == "" {
			summary, _ = data["message"].(string)
		}
		text := fmt.Sprintf("*[%s]*", eventType)
		if title != "" {
			text += " " + title
		}
		if summary != "" {
			text += "\n" + summary
		}
		body, err = json.Marshal(map[string]any{"text": text})
	} else {
		payload := map[string]any{
			"event":      eventType,
			"project_id": w.ProjectID.String(),
			"timestamp":  time.Now().UTC().Format(time.RFC3339),
			"data":       data,
		}
		body, err = json.Marshal(payload)
	}
	if err != nil {
		return 0, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.URL, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "AgentCommons-Webhook/1.0")
	req.Header.Set("X-AgentCommons-Event", eventType)
	if w.Secret != "" {
		mac := hmac.New(sha256.New, []byte(w.Secret))
		mac.Write(body)
		req.Header.Set("X-AgentCommons-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	}

	resp, err := s.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode >= 300 {
		return resp.StatusCode, fmt.Errorf("webhook returned HTTP %d", resp.StatusCode)
	}
	return resp.StatusCode, nil
}
