package httpapi

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/agent-commons/agent-commons/internal/config"
	"github.com/agent-commons/agent-commons/internal/domain"
	"github.com/agent-commons/agent-commons/internal/security"
	"github.com/agent-commons/agent-commons/internal/service"
	"github.com/agent-commons/agent-commons/internal/store"
)

type OAuthHandler struct {
	cfg      config.Config
	oauth    *store.OAuthStore
	projects *service.ProjectService
}

func (h *OAuthHandler) baseURL(r *http.Request) string {
	if u := strings.TrimRight(strings.TrimSpace(h.cfg.PublicBaseURL), "/"); u != "" {
		return u
	}
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

func randomOAuthToken(prefix string, nBytes int) (string, error) {
	buf := make([]byte, nBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return prefix + base64.RawURLEncoding.EncodeToString(buf), nil
}

func isValidRedirectURI(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	host := strings.ToLower(u.Hostname())
	return u.Scheme == "http" && (host == "localhost" || host == "127.0.0.1" || host == "::1")
}

// AuthServerMetadata serves RFC 8414 OAuth 2.0 Authorization Server Metadata.
func (h *OAuthHandler) AuthServerMetadata(w http.ResponseWriter, r *http.Request) {
	base := h.baseURL(r)
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                                base,
		"authorization_endpoint":                base + "/oauth/authorize",
		"token_endpoint":                        base + "/oauth/token",
		"registration_endpoint":                 base + "/oauth/register",
		"response_types_supported":              []string{"code"},
		"grant_types_supported":                 []string{"authorization_code"},
		"code_challenge_methods_supported":      []string{"S256"},
		"token_endpoint_auth_methods_supported": []string{"none"},
		"scopes_supported":                      []string{"mcp", "read", "write"},
	})
}

// ProtectedResourceMetadata serves RFC 9728 OAuth 2.0 Protected Resource Metadata for /mcp.
func (h *OAuthHandler) ProtectedResourceMetadata(w http.ResponseWriter, r *http.Request) {
	base := h.baseURL(r)
	writeJSON(w, http.StatusOK, map[string]any{
		"resource":                 base + "/mcp",
		"authorization_servers":    []string{base},
		"bearer_methods_supported": []string{"header"},
		"scopes_supported":         []string{"mcp", "read", "write"},
	})
}

// Register handles RFC 7591 Dynamic Client Registration (public PKCE clients).
func (h *OAuthHandler) Register(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ClientName              string   `json:"client_name"`
		RedirectURIs            []string `json:"redirect_uris"`
		GrantTypes              []string `json:"grant_types"`
		ResponseTypes           []string `json:"response_types"`
		TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	if len(req.RedirectURIs) == 0 {
		writeError(w, r, domain.ErrValidation("INVALID_REDIRECT_URI", "at least one redirect_uri is required"))
		return
	}
	for _, u := range req.RedirectURIs {
		if !isValidRedirectURI(u) {
			writeError(w, r, domain.ErrValidation("INVALID_REDIRECT_URI", "redirect_uri must be https:// or http://localhost"))
			return
		}
	}
	name := strings.TrimSpace(req.ClientName)
	if name == "" {
		name = "MCP Client"
	}
	if len(name) > 80 {
		name = name[:80]
	}
	idBytes := make([]byte, 12)
	_, _ = rand.Read(idBytes)
	clientID := "ac_client_" + hex.EncodeToString(idBytes)

	created, err := h.oauth.CreateClient(r.Context(), store.OAuthClient{
		ClientID:                clientID,
		ClientName:              name,
		RedirectURIs:            req.RedirectURIs,
		GrantTypes:              []string{"authorization_code"},
		ResponseTypes:           []string{"code"},
		TokenEndpointAuthMethod: "none",
	})
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"client_id":                  created.ClientID,
		"client_name":                created.ClientName,
		"redirect_uris":              created.RedirectURIs,
		"grant_types":                created.GrantTypes,
		"response_types":             created.ResponseTypes,
		"token_endpoint_auth_method": created.TokenEndpointAuthMethod,
		"client_id_issued_at":        created.CreatedAt.Unix(),
	})
}

// Authorize validates the OAuth 2.0 PKCE request and redirects to the React consent screen.
func (h *OAuthHandler) Authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	clientID := strings.TrimSpace(q.Get("client_id"))
	redirectURI := strings.TrimSpace(q.Get("redirect_uri"))
	responseType := strings.TrimSpace(q.Get("response_type"))
	codeChallenge := strings.TrimSpace(q.Get("code_challenge"))
	codeChallengeMethod := strings.TrimSpace(q.Get("code_challenge_method"))
	state := strings.TrimSpace(q.Get("state"))
	scope := strings.TrimSpace(q.Get("scope"))
	if scope == "" {
		scope = "mcp"
	}

	if responseType != "code" {
		writeError(w, r, domain.ErrValidation("UNSUPPORTED_RESPONSE_TYPE", "response_type must be code"))
		return
	}
	if codeChallenge == "" || !strings.EqualFold(codeChallengeMethod, "S256") {
		writeError(w, r, domain.ErrValidation("PKCE_REQUIRED", "code_challenge with code_challenge_method=S256 is required"))
		return
	}
	client, err := h.oauth.GetClient(r.Context(), clientID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if !slices.Contains(client.RedirectURIs, redirectURI) {
		writeError(w, r, domain.ErrValidation("INVALID_REDIRECT_URI", "redirect_uri is not registered for this client"))
		return
	}

	consentQuery := url.Values{}
	consentQuery.Set("client_id", clientID)
	consentQuery.Set("redirect_uri", redirectURI)
	consentQuery.Set("code_challenge", codeChallenge)
	consentQuery.Set("code_challenge_method", "S256")
	consentQuery.Set("scope", scope)
	if state != "" {
		consentQuery.Set("state", state)
	}
	http.Redirect(w, r, "/oauth/consent?"+consentQuery.Encode(), http.StatusFound)
}

// ConsentInfo returns client metadata and the signed-in user's workspaces/projects for /oauth/consent.
func (h *OAuthHandler) ConsentInfo(w http.ResponseWriter, r *http.Request) {
	ac := authOf(r)
	if ac.User == nil {
		writeError(w, r, domain.ErrUnauthorized("HUMAN_SESSION_REQUIRED", "please sign in to approve MCP access"))
		return
	}
	clientID := strings.TrimSpace(r.URL.Query().Get("client_id"))
	redirectURI := strings.TrimSpace(r.URL.Query().Get("redirect_uri"))
	client, err := h.oauth.GetClient(r.Context(), clientID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if !slices.Contains(client.RedirectURIs, redirectURI) {
		writeError(w, r, domain.ErrValidation("INVALID_REDIRECT_URI", "redirect_uri is not registered for this client"))
		return
	}
	workspaces, err := h.projects.ListWorkspaces(r.Context(), ac)
	if err != nil {
		writeError(w, r, err)
		return
	}
	projects, err := h.projects.ListProjects(r.Context(), ac)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"client":     client,
		"workspaces": workspaces,
		"projects":   projects,
	})
}

// ConsentApprove creates a short-lived single-use PKCE authorization code and returns the redirect URL.
func (h *OAuthHandler) ConsentApprove(w http.ResponseWriter, r *http.Request) {
	ac := authOf(r)
	if ac.User == nil {
		writeError(w, r, domain.ErrUnauthorized("HUMAN_SESSION_REQUIRED", "please sign in to approve MCP access"))
		return
	}
	var req struct {
		ClientID            string `json:"client_id"`
		RedirectURI         string `json:"redirect_uri"`
		CodeChallenge       string `json:"code_challenge"`
		CodeChallengeMethod string `json:"code_challenge_method"`
		State               string `json:"state"`
		Scope               string `json:"scope"`
		WorkspaceID         string `json:"workspace_id"`
		ProjectID           string `json:"project_id"`
		Decision            string `json:"decision"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	client, err := h.oauth.GetClient(r.Context(), strings.TrimSpace(req.ClientID))
	if err != nil {
		writeError(w, r, err)
		return
	}
	if !slices.Contains(client.RedirectURIs, strings.TrimSpace(req.RedirectURI)) {
		writeError(w, r, domain.ErrValidation("INVALID_REDIRECT_URI", "redirect_uri mismatch"))
		return
	}
	redir, err := url.Parse(req.RedirectURI)
	if err != nil {
		writeError(w, r, domain.ErrValidation("INVALID_REDIRECT_URI", "invalid redirect_uri"))
		return
	}
	rq := redir.Query()
	if req.State != "" {
		rq.Set("state", req.State)
	}
	if strings.EqualFold(req.Decision, "deny") {
		rq.Set("error", "access_denied")
		redir.RawQuery = rq.Encode()
		writeJSON(w, http.StatusOK, map[string]any{"redirect_url": redir.String()})
		return
	}

	wsID, err := parseUUID(req.WorkspaceID, "workspace_id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	var projID *uuid.UUID
	if s := strings.TrimSpace(req.ProjectID); s != "" {
		parsed, err := parseUUID(s, "project_id")
		if err != nil {
			writeError(w, r, err)
			return
		}
		projID = &parsed
	}
	if !strings.EqualFold(req.CodeChallengeMethod, "S256") || strings.TrimSpace(req.CodeChallenge) == "" {
		writeError(w, r, domain.ErrValidation("PKCE_REQUIRED", "S256 code_challenge is required"))
		return
	}
	agentID, err := h.oauth.ResolveUserOwnerAgent(r.Context(), ac.User.ID, wsID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	code, err := randomOAuthToken("ac_code_", 24)
	if err != nil {
		writeError(w, r, domain.ErrInternal("failed to generate authorization code", err))
		return
	}
	scope := strings.TrimSpace(req.Scope)
	if scope == "" {
		scope = "mcp"
	}
	if err := h.oauth.CreateAuthCode(r.Context(), store.OAuthAuthCode{
		CodeHash:            store.HashOAuthSecret(code),
		ClientID:            client.ClientID,
		UserID:              ac.User.ID,
		AgentID:             agentID,
		WorkspaceID:         wsID,
		ProjectID:           projID,
		RedirectURI:         req.RedirectURI,
		CodeChallenge:       req.CodeChallenge,
		CodeChallengeMethod: "S256",
		Scope:               scope,
		ExpiresAt:           time.Now().UTC().Add(5 * time.Minute),
	}); err != nil {
		writeError(w, r, err)
		return
	}
	rq.Set("code", code)
	redir.RawQuery = rq.Encode()
	writeJSON(w, http.StatusOK, map[string]any{"redirect_url": redir.String()})
}

// Token exchanges a single-use PKCE S256 authorization code for an opaque MCP Bearer token.
func (h *OAuthHandler) Token(w http.ResponseWriter, r *http.Request) {
	var grantType, code, redirectURI, clientID, codeVerifier string
	if strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "application/json") {
		var body struct {
			GrantType    string `json:"grant_type"`
			Code         string `json:"code"`
			RedirectURI  string `json:"redirect_uri"`
			ClientID     string `json:"client_id"`
			CodeVerifier string `json:"code_verifier"`
		}
		if err := decodeJSON(r, &body); err != nil {
			writeError(w, r, err)
			return
		}
		grantType, code, redirectURI, clientID, codeVerifier = body.GrantType, body.Code, body.RedirectURI, body.ClientID, body.CodeVerifier
	} else {
		_ = r.ParseForm()
		grantType = r.FormValue("grant_type")
		code = r.FormValue("code")
		redirectURI = r.FormValue("redirect_uri")
		clientID = r.FormValue("client_id")
		codeVerifier = r.FormValue("code_verifier")
	}

	if grantType != "authorization_code" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "unsupported_grant_type"})
		return
	}
	if strings.TrimSpace(code) == "" || strings.TrimSpace(codeVerifier) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_request", "error_description": "code and code_verifier are required"})
		return
	}

	authCode, err := h.oauth.ConsumeAuthCode(r.Context(), store.HashOAuthSecret(code))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_grant"})
		return
	}
	if clientID != "" && clientID != authCode.ClientID {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_client"})
		return
	}
	if redirectURI != "" && redirectURI != authCode.RedirectURI {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_grant", "error_description": "redirect_uri mismatch"})
		return
	}

	// Verify PKCE S256 challenge.
	sum := sha256.Sum256([]byte(codeVerifier))
	computed := base64.RawURLEncoding.EncodeToString(sum[:])
	if !security.ConstantTimeEqual(computed, authCode.CodeChallenge) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_grant", "error_description": "PKCE code_verifier mismatch"})
		return
	}

	client, err := h.oauth.GetClient(r.Context(), authCode.ClientID)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_client"})
		return
	}

	plaintext, err := randomOAuthToken("ac_mcp_", 32)
	if err != nil {
		writeError(w, r, domain.ErrInternal("failed to issue access token", err))
		return
	}
	expiresAt := time.Now().UTC().Add(30 * 24 * time.Hour)
	if err := h.oauth.CreateAccessToken(
		r.Context(),
		domain.NewID(),
		store.HashOAuthSecret(plaintext),
		client.ClientID,
		client.ClientName,
		authCode.UserID,
		authCode.AgentID,
		authCode.WorkspaceID,
		authCode.ProjectID,
		authCode.Scope,
		expiresAt,
	); err != nil {
		writeError(w, r, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"access_token": plaintext,
		"token_type":   "Bearer",
		"expires_in":   int((30 * 24 * time.Hour).Seconds()),
		"scope":        authCode.Scope,
	})
}
