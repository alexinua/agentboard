package domain

import (
	"time"

	"github.com/google/uuid"
)

const (
	WebhookKindSlack   = "slack"
	WebhookKindGeneric = "webhook"

	EventTaskEscalatedToHuman = "task.escalated_to_human"
	EventTaskCommented        = "task.commented"
	EventTaskReopened         = "task.reopened"
	EventTaskAccepted         = "task.accepted"
	EventTaskCompleted        = "task.completed"
)

var AllowedWebhookEvents = map[string]bool{
	EventTaskEscalatedToHuman: true,
	EventTaskCommented:        true,
	EventTaskReopened:         true,
	EventTaskAccepted:         true,
	EventTaskCompleted:        true,
}

// ProjectWebhook is the full database record (never serialize raw URL/Secret directly to HTTP clients).
type ProjectWebhook struct {
	ID              uuid.UUID  `json:"id"`
	ProjectID       uuid.UUID  `json:"project_id"`
	Name            string     `json:"name"`
	Kind            string     `json:"kind"` // slack | webhook
	URL             string     `json:"-"`
	Secret          string     `json:"-"`
	Events          []string   `json:"events"`
	Enabled         bool       `json:"enabled"`
	LastStatusCode  *int       `json:"last_status_code,omitempty"`
	LastError       string     `json:"last_error,omitempty"`
	LastDeliveredAt *time.Time `json:"last_delivered_at,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

// ProjectWebhookView is the safe API representation with masked URL and no secret.
type ProjectWebhookView struct {
	ID              uuid.UUID  `json:"id"`
	ProjectID       uuid.UUID  `json:"project_id"`
	Name            string     `json:"name"`
	Kind            string     `json:"kind"`
	URLMasked       string     `json:"url_masked"`
	HasSecret       bool       `json:"has_secret"`
	Events          []string   `json:"events"`
	Enabled         bool       `json:"enabled"`
	LastStatusCode  *int       `json:"last_status_code,omitempty"`
	LastError       string     `json:"last_error,omitempty"`
	LastDeliveredAt *time.Time `json:"last_delivered_at,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

type CreateWebhookRequest struct {
	Name    string   `json:"name"`
	Kind    string   `json:"kind"` // slack | webhook
	URL     string   `json:"url"`
	Secret  string   `json:"secret,omitempty"`
	Events  []string `json:"events,omitempty"`
	Enabled *bool    `json:"enabled,omitempty"`
}

type UpdateWebhookRequest struct {
	Name    *string  `json:"name,omitempty"`
	URL     *string  `json:"url,omitempty"`
	Secret  *string  `json:"secret,omitempty"`
	Events  []string `json:"events,omitempty"`
	Enabled *bool    `json:"enabled,omitempty"`
}

type WebhookTestResponse struct {
	OK         bool   `json:"ok"`
	StatusCode int    `json:"status_code,omitempty"`
	Error      string `json:"error,omitempty"`
}
