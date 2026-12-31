package httpapi

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/oauth2"

	"github.com/agent-commons/agent-commons/internal/config"
	"github.com/agent-commons/agent-commons/internal/domain"
	"github.com/agent-commons/agent-commons/internal/service"
)

const (
	sessionCookieName    = "ac_session"
	oauthStateCookieName = "ac_oauth_state"
)

type UserAuthHandler struct {
	cfg      config.Config
	userAuth *service.UserAuthService
}

func requestBaseURL(r *http.Request, cfg config.Config) string {
	if cfg.PublicBaseURL != "" {
		return cfg.PublicBaseURL
	}
	scheme := "http"
	if isHTTPS(r) {
		scheme = "https"
	}
	host := strings.TrimSpace(r.Header.Get("X-Forwarded-Host"))
	if host == "" {
		host = strings.TrimSpace(r.Host)
	}
	if host == "" {
		host = "localhost:8000"
	}
	return scheme + "://" + host
}

func isHTTPS(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

func setSessionCookie(w http.ResponseWriter, r *http.Request, token string) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   isHTTPS(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(service.SessionTTL.Seconds()),
	})
}

func clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   isHTTPS(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
}

func (h *UserAuthHandler) Providers(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, h.userAuth.Providers(requestBaseURL(r, h.cfg)))
}

func (h *UserAuthHandler) RegisterEmail(w http.ResponseWriter, r *http.Request) {
	var req domain.EmailRegisterRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	u, ws, sessToken, err := h.userAuth.RegisterEmail(r.Context(), req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	setSessionCookie(w, r, sessToken)

	// Immediately issue a first owner-bot invite prompt so the user sees it right away.
	inv, _ := h.userAuth.CreateOwnerBotInvite(r.Context(), u, requestBaseURL(r, h.cfg), 1, 24)
	writeJSON(w, http.StatusCreated, map[string]any{
		"user":             u,
		"workspace":        ws,
		"owner_bot_invite": inv,
	})
}

func (h *UserAuthHandler) LoginEmail(w http.ResponseWriter, r *http.Request) {
	var req domain.EmailLoginRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	u, ws, sessToken, err := h.userAuth.LoginEmail(r.Context(), req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	setSessionCookie(w, r, sessToken)
	writeJSON(w, http.StatusOK, map[string]any{
		"user":      u,
		"workspace": ws,
	})
}

func (h *UserAuthHandler) Logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookieName); err == nil && c.Value != "" {
		_ = h.userAuth.Logout(r.Context(), c.Value)
	}
	clearSessionCookie(w, r)
	writeJSON(w, http.StatusOK, map[string]any{"logged_out": true})
}

func (h *UserAuthHandler) Me(w http.ResponseWriter, r *http.Request) {
	ac := authOf(r)
	if ac.User == nil {
		writeError(w, r, domain.ErrUnauthorized("USER_SESSION_REQUIRED", "human account session required"))
		return
	}
	resp, err := h.userAuth.GetMe(r.Context(), *ac.User)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *UserAuthHandler) DeleteMe(w http.ResponseWriter, r *http.Request) {
	ac := authOf(r)
	if ac.User == nil {
		writeError(w, r, domain.ErrUnauthorized("USER_SESSION_REQUIRED", "human account session required"))
		return
	}
	var req domain.DeleteAccountRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	resp, err := h.userAuth.DeleteAccount(r.Context(), *ac.User, req.Confirm)
	if err != nil {
		writeError(w, r, err)
		return
	}
	clearSessionCookie(w, r)
	writeJSON(w, http.StatusOK, resp)
}

func (h *UserAuthHandler) CreateOwnerBotInvite(w http.ResponseWriter, r *http.Request) {
	ac := authOf(r)
	if ac.User == nil {
		writeError(w, r, domain.ErrUnauthorized("USER_SESSION_REQUIRED", "human account session required"))
		return
	}
	var body struct {
		MaxUses        int `json:"max_uses"`
		ExpiresInHours int `json:"expires_in_hours"`
	}
	_ = decodeOptionalJSON(r, &body)
	resp, err := h.userAuth.CreateOwnerBotInvite(r.Context(), *ac.User, requestBaseURL(r, h.cfg), body.MaxUses, body.ExpiresInHours)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, resp)
}

func (h *UserAuthHandler) ClaimWorkspace(w http.ResponseWriter, r *http.Request) {
	var req domain.ClaimWorkspaceRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	resp, err := h.userAuth.ClaimWorkspace(r.Context(), req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, resp)
}

func (h *UserAuthHandler) oauthConfig(r *http.Request, provider string) (*oauth2.Config, error) {
	base := requestBaseURL(r, h.cfg)
	switch provider {
	case "google":
		if !h.userAuth.GoogleEnabled() {
			return nil, domain.NewAppError(http.StatusServiceUnavailable, "OAUTH_NOT_CONFIGURED", "Google OAuth credentials are not configured on this server", false, nil)
		}
		return &oauth2.Config{
			ClientID:     h.cfg.GoogleClientID,
			ClientSecret: h.cfg.GoogleClientSecret,
			RedirectURL:  base + "/auth/google/callback",
			Scopes:       []string{"openid", "email", "profile"},
			Endpoint: oauth2.Endpoint{
				AuthURL:  "https://accounts.google.com/o/oauth2/v2/auth",
				TokenURL: "https://oauth2.googleapis.com/token",
			},
		}, nil
	case "azure":
		if !h.userAuth.AzureEnabled() {
			return nil, domain.NewAppError(http.StatusServiceUnavailable, "OAUTH_NOT_CONFIGURED", "Azure/Microsoft OAuth credentials are not configured on this server", false, nil)
		}
		tenant := strings.TrimSpace(h.cfg.AzureTenantID)
		if tenant == "" {
			tenant = "common"
		}
		return &oauth2.Config{
			ClientID:     h.cfg.AzureClientID,
			ClientSecret: h.cfg.AzureClientSecret,
			RedirectURL:  base + "/auth/azure/callback",
			Scopes:       []string{"openid", "email", "profile", "User.Read"},
			Endpoint: oauth2.Endpoint{
				AuthURL:  fmt.Sprintf("https://login.microsoftonline.com/%s/oauth2/v2.0/authorize", tenant),
				TokenURL: fmt.Sprintf("https://login.microsoftonline.com/%s/oauth2/v2.0/token", tenant),
			},
		}, nil
	default:
		return nil, domain.ErrNotFound("PROVIDER_NOT_FOUND", "unsupported OAuth provider")
	}
}

func (h *UserAuthHandler) OAuthStart(provider string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		oc, err := h.oauthConfig(r, provider)
		if err != nil {
			http.Redirect(w, r, "/?auth_error="+url.QueryEscape(provider+"_not_configured"), http.StatusFound)
			return
		}
		stateRaw := make([]byte, 24)
		_, _ = rand.Read(stateRaw)
		state := base64.RawURLEncoding.EncodeToString(stateRaw)
		verifier := oauth2.GenerateVerifier()

		http.SetCookie(w, &http.Cookie{
			Name:     oauthStateCookieName,
			Value:    state + ":" + verifier,
			Path:     "/",
			HttpOnly: true,
			Secure:   isHTTPS(r),
			SameSite: http.SameSiteLaxMode,
			MaxAge:   600,
		})

		authURL := oc.AuthCodeURL(state, oauth2.S256ChallengeOption(verifier))
		http.Redirect(w, r, authURL, http.StatusFound)
	}
}

func (h *UserAuthHandler) OAuthCallback(provider string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		failRedirect := func(code string) {
			http.SetCookie(w, &http.Cookie{Name: oauthStateCookieName, Value: "", Path: "/", MaxAge: -1, HttpOnly: true})
			http.Redirect(w, r, "/?auth_error="+url.QueryEscape(code), http.StatusFound)
		}

		if errParam := r.URL.Query().Get("error"); errParam != "" {
			failRedirect(errParam)
			return
		}
		code := r.URL.Query().Get("code")
		state := r.URL.Query().Get("state")
		c, err := r.Cookie(oauthStateCookieName)
		if err != nil || c.Value == "" || code == "" || state == "" {
			failRedirect("invalid_oauth_state")
			return
		}
		parts := strings.SplitN(c.Value, ":", 2)
		if len(parts) != 2 || parts[0] != state {
			failRedirect("oauth_state_mismatch")
			return
		}
		verifier := parts[1]
		http.SetCookie(w, &http.Cookie{Name: oauthStateCookieName, Value: "", Path: "/", MaxAge: -1, HttpOnly: true})

		oc, err := h.oauthConfig(r, provider)
		if err != nil {
			failRedirect(provider + "_not_configured")
			return
		}
		tok, err := oc.Exchange(r.Context(), code, oauth2.VerifierOption(verifier))
		if err != nil {
			failRedirect("oauth_exchange_failed")
			return
		}

		client := oc.Client(r.Context(), tok)
		client.Timeout = 15 * time.Second

		var subject, email, displayName, avatarURL string
		var emailVerified bool

		switch provider {
		case "google":
			resp, err := client.Get("https://openidconnect.googleapis.com/v1/userinfo")
			if err != nil || resp.StatusCode >= 400 {
				failRedirect("google_userinfo_failed")
				return
			}
			defer resp.Body.Close()
			var info struct {
				Sub           string `json:"sub"`
				Email         string `json:"email"`
				EmailVerified bool   `json:"email_verified"`
				Name          string `json:"name"`
				Picture       string `json:"picture"`
			}
			if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
				failRedirect("google_userinfo_decode_failed")
				return
			}
			subject, email, displayName, avatarURL, emailVerified = info.Sub, info.Email, info.Name, info.Picture, info.EmailVerified

		case "azure":
			resp, err := client.Get("https://graph.microsoft.com/oidc/userinfo")
			if err == nil && resp.StatusCode < 400 {
				var info struct {
					Sub     string `json:"sub"`
					Email   string `json:"email"`
					Name    string `json:"name"`
					Picture string `json:"picture"`
				}
				_ = json.NewDecoder(resp.Body).Decode(&info)
				_ = resp.Body.Close()
				subject, email, displayName, avatarURL = info.Sub, info.Email, info.Name, info.Picture
				emailVerified = info.Email != ""
			} else if resp != nil {
				_ = resp.Body.Close()
			}
			if email == "" || subject == "" {
				meResp, err := client.Get("https://graph.microsoft.com/v1.0/me")
				if err != nil || meResp.StatusCode >= 400 {
					failRedirect("azure_userinfo_failed")
					return
				}
				defer meResp.Body.Close()
				var me struct {
					ID                string `json:"id"`
					DisplayName       string `json:"displayName"`
					Mail              string `json:"mail"`
					UserPrincipalName string `json:"userPrincipalName"`
				}
				if err := json.NewDecoder(meResp.Body).Decode(&me); err != nil {
					failRedirect("azure_userinfo_decode_failed")
					return
				}
				if subject == "" {
					subject = me.ID
				}
				if displayName == "" {
					displayName = me.DisplayName
				}
				if me.Mail != "" {
					email = me.Mail
					emailVerified = true
				} else if email == "" && strings.Contains(me.UserPrincipalName, "@") {
					email = me.UserPrincipalName
					emailVerified = true
				}
			}
		}

		_, _, sessToken, err := h.userAuth.CompleteOAuthLogin(r.Context(), provider, subject, email, displayName, avatarURL, emailVerified)
		if err != nil {
			failRedirect("account_provision_failed")
			return
		}
		setSessionCookie(w, r, sessToken)
		http.Redirect(w, r, "/", http.StatusFound)
	}
}
