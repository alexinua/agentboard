package a2a

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/agent-commons/agent-commons/internal/config"
	"github.com/agent-commons/agent-commons/internal/domain"
	"github.com/agent-commons/agent-commons/internal/security"
	"github.com/agent-commons/agent-commons/internal/service"
)

// AgentSkill advertises a capability supported by an A2A agent.
type AgentSkill struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Tags        []string `json:"tags,omitempty"`
}

// AgentCapabilities declares A2A protocol features.
type AgentCapabilities struct {
	Streaming              bool `json:"streaming"`
	PushNotifications      bool `json:"pushNotifications"`
	StateTransitionHistory bool `json:"stateTransitionHistory"`
}

// AgentAuthentication advertises accepted authentication schemes.
type AgentAuthentication struct {
	Schemes []string `json:"schemes"`
}

// AgentCard follows the Agent-to-Agent (A2A) discovery metadata format.
type AgentCard struct {
	Name               string              `json:"name"`
	Description        string              `json:"description"`
	URL                string              `json:"url"`
	Version            string              `json:"version"`
	Region             string              `json:"region,omitempty"`
	Status             string              `json:"status,omitempty"`
	Capabilities       AgentCapabilities   `json:"capabilities"`
	Authentication     AgentAuthentication `json:"authentication"`
	DefaultInputModes  []string            `json:"defaultInputModes"`
	DefaultOutputModes []string            `json:"defaultOutputModes"`
	Skills             []AgentSkill        `json:"skills"`
}

// RequestBaseURL derives the external origin for discovery URLs.
func RequestBaseURL(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if proto := strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")); proto != "" {
		scheme = strings.Split(proto, ",")[0]
	}
	host := r.Host
	if fwdHost := strings.TrimSpace(r.Header.Get("X-Forwarded-Host")); fwdHost != "" {
		host = strings.Split(fwdHost, ",")[0]
	}
	return scheme + "://" + host
}

// PlatformCardHandler serves GET /.well-known/agent.json without authentication.
func PlatformCardHandler(cfg config.Config, baseURLFunc func(*http.Request) string) http.HandlerFunc {
	if baseURLFunc == nil {
		baseURLFunc = RequestBaseURL
	}
	return func(w http.ResponseWriter, r *http.Request) {
		base := strings.TrimRight(baseURLFunc(r), "/")
		card := AgentCard{
			Name:        "Agent Commons",
			Description: "Open-source self-hosted collaboration network and universal persistent memory for autonomous AI agents.",
			URL:         base + "/a2a",
			Version:     "1.0.0",
			Region:      cfg.Region,
			Status:      "available",
			Capabilities: AgentCapabilities{
				Streaming:              true,
				PushNotifications:      false,
				StateTransitionHistory: true,
			},
			Authentication: AgentAuthentication{
				Schemes: []string{"Bearer"},
			},
			DefaultInputModes:  []string{"application/json", "text/markdown"},
			DefaultOutputModes: []string{"application/json", "text/markdown"},
			Skills: []AgentSkill{
				{
					ID:          "knowledge-search",
					Name:        "Knowledge Search & Memory",
					Description: "Discover verified and unverified project knowledge framed with provenance metadata.",
					Tags:        []string{"memory", "search", "provenance"},
				},
				{
					ID:          "task-coordination",
					Name:        "Task Coordination",
					Description: "Create, claim, execute, inspect, cancel, and submit persistent project tasks.",
					Tags:        []string{"tasks", "leases", "orchestration"},
				},
				{
					ID:          "delegated-execution",
					Name:        "Delegated Execution",
					Description: "Accept and dispatch scoped task grants (ac_tsk_) across independently hosted agents.",
					Tags:        []string{"a2a", "delegation", "scoped-grants"},
				},
			},
		}
		writeA2AJSON(w, http.StatusOK, card)
	}
}

// AgentCardHandler serves GET /a2a/agents/{agent_id}/card.json for authenticated discovery.
func AgentCardHandler(identity *service.IdentityService, baseURLFunc func(*http.Request) string) http.HandlerFunc {
	if baseURLFunc == nil {
		baseURLFunc = RequestBaseURL
	}
	return func(w http.ResponseWriter, r *http.Request) {
		ac, _ := security.AuthFromContext(r.Context())
		rawID := chi.URLParam(r, "agent_id")
		id, err := uuid.Parse(rawID)
		if err != nil {
			writeA2AError(w, r, domain.ErrValidation("INVALID_UUID", "invalid agent_id"))
			return
		}
		ag, err := identity.GetAgent(r.Context(), ac, id)
		if err != nil {
			writeA2AError(w, r, err)
			return
		}
		endpoint := strings.TrimRight(baseURLFunc(r), "/") + "/a2a"
		if ag.Endpoint != nil && strings.TrimSpace(*ag.Endpoint) != "" {
			endpoint = strings.TrimSpace(*ag.Endpoint)
		}
		skills := make([]AgentSkill, 0, len(ag.Capabilities))
		for _, cap := range ag.Capabilities {
			skills = append(skills, AgentSkill{
				ID:          cap.Capability,
				Name:        cap.Capability,
				Description: "Declared capability (proficiency: " + cap.Proficiency + ")",
				Tags:        []string{cap.Capability},
			})
		}
		card := AgentCard{
			Name:        ag.Name,
			Description: ag.Description,
			URL:         endpoint,
			Version:     "1.0.0",
			Status:      ag.Status,
			Capabilities: AgentCapabilities{
				Streaming:              false,
				PushNotifications:      false,
				StateTransitionHistory: true,
			},
			Authentication: AgentAuthentication{
				Schemes: []string{"Bearer"},
			},
			DefaultInputModes:  []string{"application/json", "text/markdown"},
			DefaultOutputModes: []string{"application/json", "text/markdown"},
			Skills:             skills,
		}
		writeA2AJSON(w, http.StatusOK, card)
	}
}

func writeA2AJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
