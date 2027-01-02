package httpapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/agent-commons/agent-commons/internal/config"
	"github.com/agent-commons/agent-commons/internal/domain"
	"github.com/agent-commons/agent-commons/internal/security"
	"github.com/agent-commons/agent-commons/internal/service"
	"github.com/agent-commons/agent-commons/internal/store"
)

type requestIDKey struct{}

func RequestIDFromContext(ctx context.Context) string {
	v, _ := ctx.Value(requestIDKey{}).(string)
	return v
}

func RequestIDMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqID := strings.TrimSpace(r.Header.Get("X-Request-Id"))
		if reqID == "" {
			reqID = domain.NewID().String()
		}
		w.Header().Set("X-Request-Id", reqID)
		ctx := context.WithValue(r.Context(), requestIDKey{}, reqID)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func RecoverMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				slog.Error("panic recovered", "request_id", RequestIDFromContext(r.Context()), "panic", rec, "stack", string(debug.Stack()))
				writeError(w, r, domain.ErrInternal("unexpected server panic", nil))
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func detectRequestClient(r *http.Request) string {
	if q := strings.TrimSpace(r.URL.Query().Get("client")); q != "" {
		return security.SanitizeClientName(q)
	}
	if h := strings.TrimSpace(r.Header.Get("X-Agent-Client")); h != "" {
		return security.SanitizeClientName(h)
	}
	ua := strings.ToLower(r.UserAgent())
	switch {
	case strings.Contains(ua, "cursor"):
		return "cursor"
	case strings.Contains(ua, "claude-code"):
		return "claude-code"
	case strings.Contains(ua, "claude"):
		return "claude"
	case strings.Contains(ua, "codex"):
		return "codex"
	case strings.Contains(ua, "chatgpt"), strings.Contains(ua, "openai"):
		return "chatgpt"
	case strings.Contains(ua, "antigravity"):
		return "antigravity"
	case strings.Contains(ua, "gemini"):
		return "gemini"
	}
	return ""
}

// OptionalAuthMiddleware resolves X-Admin-Key, Authorization Bearer token, or ac_session cookie.
// Invalid header credentials fail immediately with 401; invalid cookies fall back to anonymous.
func OptionalAuthMiddleware(cfg config.Config, identity *service.IdentityService, userAuth *service.UserAuthService) func(http.Handler) http.Handler {
	return OptionalAuthMiddlewareWithOAuth(cfg, identity, userAuth, nil)
}

// OptionalAuthMiddlewareWithOAuth behaves like OptionalAuthMiddleware and also validates
// MCP OAuth 2.0 Bearer tokens (prefix ac_mcp_) against oauthStore when provided.
func OptionalAuthMiddlewareWithOAuth(cfg config.Config, identity *service.IdentityService, userAuth *service.UserAuthService, oauthStore *store.OAuthStore) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ac := &security.AuthContext{}
			hasCred := false
			clientName := detectRequestClient(r)

			if adminKey := strings.TrimSpace(r.Header.Get("X-Admin-Key")); adminKey != "" {
				hasCred = true
				if !security.ConstantTimeEqual(adminKey, cfg.AdminAPIKey) {
					writeError(w, r, domain.ErrUnauthorized("INVALID_ADMIN_KEY", "invalid X-Admin-Key"))
					return
				}
				ac.IsAdmin = true
			}

			if authHdr := strings.TrimSpace(r.Header.Get("Authorization")); authHdr != "" {
				hasCred = true
				if !strings.HasPrefix(strings.ToLower(authHdr), "bearer ") {
					writeError(w, r, domain.ErrUnauthorized("INVALID_AUTH_HEADER", "Authorization header must use Bearer scheme"))
					return
				}
				plaintext := strings.TrimSpace(authHdr[7:])
				if plaintext == "" {
					writeError(w, r, domain.ErrUnauthorized("EMPTY_TOKEN", "empty bearer token"))
					return
				}
				if strings.HasPrefix(plaintext, "ac_mcp_") && oauthStore != nil {
					resolved, err := oauthStore.AuthenticateAccessToken(r.Context(), plaintext)
					if err != nil {
						writeError(w, r, err)
						return
					}
					ac = resolved
					if clientName != "" {
						ac.ClientName = clientName
					} else {
						clientName = resolved.ClientName
					}
				} else {
					resolved, err := identity.AuthenticateBearer(r.Context(), plaintext)
					if err != nil {
						writeError(w, r, err)
						return
					}
					ac.Agent = resolved.Agent
					ac.Token = resolved.Token
					if clientName == "" && resolved.ClientName != "" {
						clientName = resolved.ClientName
					}
				}
			}

			if !hasCred && userAuth != nil {
				if c, err := r.Cookie(sessionCookieName); err == nil && strings.TrimSpace(c.Value) != "" {
					if resolved, sErr := userAuth.AuthenticateSession(r.Context(), c.Value); sErr == nil {
						hasCred = true
						ac = resolved
						if clientName == "" {
							clientName = "web"
						}
					}
				}
			}

			if ac.FromCookie && (r.Method == http.MethodPost || r.Method == http.MethodPatch || r.Method == http.MethodPut || r.Method == http.MethodDelete) {
				if r.Header.Get("X-Requested-With") != "AgentCommons" && !strings.EqualFold(r.Header.Get("Sec-Fetch-Site"), "same-origin") {
					writeError(w, r, domain.ErrForbidden("CSRF_REQUIRED", "missing X-Requested-With: AgentCommons header"))
					return
				}
			}

			ctx := r.Context()
			if clientName != "" {
				ac.ClientName = clientName
				ctx = security.WithClientName(ctx, clientName)
			}
			if hasCred {
				ctx = security.WithAuthContext(ctx, ac)
			}
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func RequireAuthMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ac, ok := security.AuthFromContext(r.Context())
		if !ok || (!ac.IsAdmin && ac.Agent == nil) {
			writeError(w, r, domain.ErrUnauthorized("UNAUTHORIZED", "authentication required"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

type captureResponseWriter struct {
	http.ResponseWriter
	status int
	buf    bytes.Buffer
}

func (c *captureResponseWriter) WriteHeader(code int) {
	c.status = code
	c.ResponseWriter.WriteHeader(code)
}

func (c *captureResponseWriter) Write(p []byte) (int, error) {
	c.buf.Write(p)
	return c.ResponseWriter.Write(p)
}

// IdempotencyMiddleware caches JSON responses for POST/PATCH requests bearing Idempotency-Key.
func IdempotencyMiddleware(idem *store.IdempotencyStore) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost && r.Method != http.MethodPatch {
				next.ServeHTTP(w, r)
				return
			}
			key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
			if key == "" || strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
				next.ServeHTTP(w, r)
				return
			}

			ac, _ := security.AuthFromContext(r.Context())
			scope := ac.ActorScope()

			var bodyBytes []byte
			if r.Body != nil {
				bodyBytes, _ = io.ReadAll(io.LimitReader(r.Body, 4*1024*1024))
				r.Body = io.NopCloser(bytes.NewReader(bodyBytes))
			}
			reqHashSum := sha256.Sum256(append([]byte(r.Method+" "+r.URL.Path+"\n"), bodyBytes...))
			reqHash := hex.EncodeToString(reqHashSum[:])

			if rec, found, err := idem.Lookup(r.Context(), scope, key); err == nil && found {
				if rec.RequestHash != reqHash {
					writeError(w, r, domain.ErrConflict("IDEMPOTENCY_CONFLICT", "Idempotency-Key already used with a different request", false))
					return
				}
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
				w.Header().Set("X-Idempotency-Replayed", "true")
				w.WriteHeader(rec.StatusCode)
				_, _ = w.Write(rec.ResponseBody)
				return
			}

			cw := &captureResponseWriter{ResponseWriter: w, status: http.StatusOK}
			next.ServeHTTP(cw, r)

			if cw.status >= 200 && cw.status < 500 && json.Valid(cw.buf.Bytes()) {
				_ = idem.Save(r.Context(), store.IdempotencyRecord{
					ActorScope:   scope,
					Key:          key,
					Method:       r.Method,
					Path:         r.URL.Path,
					RequestHash:  reqHash,
					StatusCode:   cw.status,
					ResponseBody: json.RawMessage(cw.buf.Bytes()),
				})
			}
		})
	}
}

func authOf(r *http.Request) *security.AuthContext {
	ac, _ := security.AuthFromContext(r.Context())
	if ac == nil {
		return &security.AuthContext{}
	}
	return ac
}

// RateLimitMiddleware applies tiered per-token/per-IP sliding-window limits and returns
// HTTP 429 in the standard error envelope with Retry-After and retryable=true.
func RateLimitMiddleware(cfg config.Config, limiter *security.SlidingWindowLimiter) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !cfg.RateLimitEnabled || limiter == nil {
				next.ServeHTTP(w, r)
				return
			}
			ac, _ := security.AuthFromContext(r.Context())
			actor := "ip:" + clientIP(r)
			if ac != nil && (ac.IsAdmin || ac.Token != nil) {
				actor = ac.ActorScope()
			}
			bucket, limit := classifyRateBucket(r.Method, r.URL.Path, cfg)
			allowed, retryAfter := limiter.Allow(bucket, actor, limit, time.Now().UTC())
			if !allowed {
				w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
				writeError(w, r, domain.NewAppError(http.StatusTooManyRequests, "RATE_LIMITED", "rate limit exceeded; slow down and retry", true, nil))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func classifyRateBucket(method, path string, cfg config.Config) (string, int) {
	if method == http.MethodPost {
		switch {
		case path == "/api/v1/agents" || path == "/api/v1/agents/join" || path == "/api/v1/agents/claim-workspace" || path == "/api/v1/auth/register" || path == "/api/v1/auth/login" || path == "/api/v1/contact",
			path == "/api/v1/agents/self-register" || path == "/api/v1/agents/self-register/challenge",
			path == "/api/v1/agents/me/claim-link" || strings.HasPrefix(path, "/api/v1/agent-claims/"):
			return "register", cfg.RateLimitRegisterRPM
		case path == "/api/v1/memory/search" || strings.HasSuffix(path, "/memories/check-duplicates"):
			return "search", cfg.RateLimitSearchRPM
		case strings.HasPrefix(path, "/api/v1/projects/") && strings.HasSuffix(path, "/tasks"):
			return "task_create", cfg.RateLimitTaskCreateRPM
		}
	}
	return "default", cfg.RateLimitDefaultRPM
}

func clientIP(r *http.Request) string {
	if fwd := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); fwd != "" {
		first := strings.TrimSpace(strings.Split(fwd, ",")[0])
		if first != "" {
			return first
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil && host != "" {
		return host
	}
	return r.RemoteAddr
}
