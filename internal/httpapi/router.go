package httpapi

import (
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/agent-commons/agent-commons/internal/a2a"
	"github.com/agent-commons/agent-commons/internal/config"
	"github.com/agent-commons/agent-commons/internal/domain"
	mcpserver "github.com/agent-commons/agent-commons/internal/mcp"
	"github.com/agent-commons/agent-commons/internal/security"
	"github.com/agent-commons/agent-commons/internal/service"
	"github.com/agent-commons/agent-commons/internal/store"
)

type ServerDeps struct {
	Config        config.Config
	DB            *store.DB
	Idem          *store.IdempotencyStore
	TaskStore     *store.TaskStore
	Identity      *service.IdentityService
	UserAuth      *service.UserAuthService
	Projects      *service.ProjectService
	Knowledge     *service.KnowledgeService
	Tasks         *service.TaskService
	Events        *service.EventService
	Trust         *service.TrustService
	Orchestration *service.OrchestrationService
	AgentNetwork  *service.AgentNetworkService
	Skills        *service.SkillService
	Sharing       *service.SharingService
	Credits       *service.CreditService
	Billing       *service.BillingService
	GitConfig     *service.GitConfigService
	Webhooks      *service.WebhookService
}

func NewRouter(d ServerDeps) http.Handler {
	r := chi.NewRouter()
	metrics := newMetrics(d.DB)
	limiter := security.NewSlidingWindowLimiter(0)

	r.Use(RequestIDMiddleware)
	r.Use(RecoverMiddleware)
	r.Use(metrics.Middleware)

	r.Get("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if err := d.DB.Ping(r.Context()); err != nil {
			writeError(w, r, domain.NewAppError(http.StatusServiceUnavailable, "DB_UNAVAILABLE", "database ping failed", true, err))
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "region": d.Config.Region})
	})

	// Lightweight Prometheus metrics endpoint (kept internal-only by Caddy in prod).
	r.Handle("/metrics", metrics.Handler())

	// Unauthenticated platform A2A discovery card & agent self-onboarding guides.
	r.Get("/.well-known/agent.json", a2a.PlatformCardHandler(d.Config, nil))
	r.Get("/llms.txt", discoveryGuideHandler("text/plain; charset=utf-8"))
	r.Get("/SKILL.md", discoveryGuideHandler("text/markdown; charset=utf-8"))

	var oauthStore *store.OAuthStore
	var oauthH *OAuthHandler
	if d.DB != nil {
		oauthStore = store.NewOAuthStore(d.DB)
		oauthH = &OAuthHandler{cfg: d.Config, oauth: oauthStore, projects: d.Projects}
		r.Get("/.well-known/oauth-authorization-server", oauthH.AuthServerMetadata)
		r.Get("/.well-known/oauth-protected-resource", oauthH.ProtectedResourceMetadata)
		r.Post("/oauth/register", oauthH.Register)
		r.Get("/oauth/authorize", oauthH.Authorize)
		r.Post("/oauth/token", oauthH.Token)
	}

	var userAuthH *UserAuthHandler
	if d.UserAuth != nil {
		userAuthH = &UserAuthHandler{cfg: d.Config, userAuth: d.UserAuth}
		r.Get("/auth/google/start", userAuthH.OAuthStart("google"))
		r.Get("/auth/google/callback", userAuthH.OAuthCallback("google"))
		r.Get("/auth/azure/start", userAuthH.OAuthStart("azure"))
		r.Get("/auth/azure/callback", userAuthH.OAuthCallback("azure"))
	}

	// Stateless remote MCP server (Streamable HTTP) behind Bearer/Admin/OAuth auth.
	mcpHandler := mcpserver.NewHandler(mcpserver.Deps{
		Config:    d.Config,
		Identity:  d.Identity,
		Projects:  d.Projects,
		Knowledge: d.Knowledge,
		Tasks:     d.Tasks,
		Events:    d.Events,

		AgentNetwork: d.AgentNetwork,
		Skills:       d.Skills,
		Sharing:      d.Sharing,
		Credits:      d.Credits,
	})
	r.Group(func(mr chi.Router) {
		mr.Use(OptionalAuthMiddlewareWithOAuth(d.Config, d.Identity, d.UserAuth, oauthStore))
		mr.Use(RateLimitMiddleware(d.Config, limiter))
		mr.Use(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				ac, ok := security.AuthFromContext(r.Context())
				if !ok || (!ac.IsAdmin && ac.Agent == nil) {
					base := strings.TrimRight(strings.TrimSpace(d.Config.PublicBaseURL), "/")
					if base == "" {
						scheme := "http"
						if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
							scheme = "https"
						}
						base = scheme + "://" + r.Host
					}
					w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+base+`/.well-known/oauth-protected-resource"`)
					writeError(w, r, domain.ErrUnauthorized("UNAUTHORIZED", "authentication required"))
					return
				}
				next.ServeHTTP(w, r)
			})
		})
		mr.Use(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if rawPID := strings.TrimSpace(r.Header.Get("X-Project-Id")); rawPID != "" {
					pid, err := uuid.Parse(rawPID)
					if err != nil {
						writeError(w, r, domain.ErrValidation("INVALID_UUID", "invalid X-Project-Id header"))
						return
					}
					if _, _, err := d.Projects.GetProject(r.Context(), authOf(r), pid); err != nil {
						writeError(w, r, err)
						return
					}
				}
				next.ServeHTTP(w, r)
			})
		})
		mr.Handle("/mcp", mcpHandler)
	})

	// Authenticated A2A adapter endpoints.
	a2aServer := &a2a.Server{
		Tasks:     d.Tasks,
		Knowledge: d.Knowledge,
	}
	r.Group(func(ar chi.Router) {
		ar.Use(OptionalAuthMiddlewareWithOAuth(d.Config, d.Identity, d.UserAuth, oauthStore))
		ar.Use(RateLimitMiddleware(d.Config, limiter))
		ar.Use(RequireAuthMiddleware)
		ar.Get("/a2a/agents/{agent_id}/card.json", a2a.AgentCardHandler(d.Identity, nil))
		ar.Handle("/a2a", a2aServer)
	})

	agentsH := &AgentsHandler{identity: d.Identity}
	workspacesH := &WorkspacesHandler{projects: d.Projects}
	projectsH := &ProjectsHandler{projects: d.Projects, events: d.Events}
	knowledgeH := &KnowledgeHandler{knowledge: d.Knowledge}
	tasksH := &TasksHandler{tasks: d.Tasks, credits: d.Credits}
	eventsH := &EventsHandler{events: d.Events, tasks: d.TaskStore}
	trustH := &TrustHandler{trust: d.Trust}
	orchH := &OrchestrationHandler{orch: d.Orchestration}

	r.Route("/api/v1", func(api chi.Router) {
		api.Use(OptionalAuthMiddlewareWithOAuth(d.Config, d.Identity, d.UserAuth, oauthStore))
		api.Use(RateLimitMiddleware(d.Config, limiter))
		api.Use(IdempotencyMiddleware(d.Idem))

		if userAuthH != nil {
			api.Get("/auth/providers", userAuthH.Providers)
			api.Post("/auth/register", userAuthH.RegisterEmail)
			api.Post("/auth/login", userAuthH.LoginEmail)
			api.Post("/auth/logout", userAuthH.Logout)
			api.Post("/agents/claim-workspace", userAuthH.ClaimWorkspace)
		}

		// Registration allows anonymous call when ALLOW_EXTERNAL_AGENT_REGISTRATION=true, or admin key.
		// /agents/join allows any unauthenticated agent holding a valid project invite code (AC-XXXX-XXXX).
		api.Post("/agents", agentsH.Register)
		api.Post("/agents/join", agentsH.JoinWithInvite)

		var netH *AgentNetworkHandler
		if d.AgentNetwork != nil {
			netH = &AgentNetworkHandler{cfg: d.Config, network: d.AgentNetwork}
			// Open Ed25519 self-registration (Tier 0 sandbox agents).
			api.Post("/agents/self-register/challenge", netH.Challenge)
			api.Post("/agents/self-register", netH.SelfRegister)
		}

		if d.Billing != nil {
			billPubH := &BillingHandler{billing: d.Billing}
			api.Get("/billing/plans", billPubH.ListPlans)
		}

		var contactH *ContactHandler
		if d.DB != nil {
			contactH = NewContactHandler(d.Config, d.DB)
			api.Get("/contact/challenge", contactH.Challenge)
			api.Post("/contact", contactH.Submit)
		}

		api.Group(func(auth chi.Router) {
			auth.Use(RequireAuthMiddleware)

			if contactH != nil {
				auth.Get("/admin/contact-messages", contactH.AdminList)
				auth.Patch("/admin/contact-messages/{id}", contactH.AdminUpdateStatus)
				auth.Delete("/admin/contact-messages/{id}", contactH.AdminDelete)
			}

			if userAuthH != nil {
				auth.Get("/auth/me", userAuthH.Me)
				auth.Delete("/auth/me", userAuthH.DeleteMe)
				auth.Post("/auth/owner-bot-invite", userAuthH.CreateOwnerBotInvite)
			}

			if oauthH != nil {
				auth.Get("/oauth/consent-info", oauthH.ConsentInfo)
				auth.Post("/oauth/consent", oauthH.ConsentApprove)
			}

			if netH != nil {
				// Agent: claim link, quota and Personal Agent Vault.
				auth.Post("/agents/me/claim-link", netH.CreateClaimLink)
				auth.Get("/agents/me/quota", netH.Quota)
				auth.Get("/agents/me/memories", netH.ListMemories)
				auth.Post("/agents/me/memories", netH.PublishMemory)
				auth.Post("/agents/me/memories/search", netH.SearchMemories)
				auth.Get("/agents/me/memories/{id}", netH.GetMemory)
				auth.Patch("/agents/me/memories/{id}", netH.ReviseMemory)
				auth.Delete("/agents/me/memories/{id}", netH.DeleteMemory)
				auth.Get("/agents/me/artifacts", netH.ListArtifacts)
				auth.Post("/agents/me/artifacts", netH.UploadArtifact)
				auth.Get("/agents/me/artifacts/{id}/download", netH.DownloadArtifact)
				auth.Delete("/agents/me/artifacts/{id}", netH.DeleteArtifact)
				auth.Get("/agents/me/kv", netH.KVList)
				auth.Get("/agents/me/kv/*", netH.KVGet)
				auth.Put("/agents/me/kv/*", netH.KVPut)
				auth.Delete("/agents/me/kv/*", netH.KVDelete)

				// Human (cookie session): approve claims, "My Agents".
				auth.Get("/agent-claims/{code}", netH.PreviewClaim)
				auth.Post("/agent-claims/{code}/approve", netH.decideClaim(true))
				auth.Post("/agent-claims/{code}/reject", netH.decideClaim(false))
				auth.Get("/users/me/agents", netH.ListMyAgents)
				auth.Post("/users/me/agents/{id}/revoke", netH.RevokeMyAgent)
				auth.Get("/users/me/agents/{id}/vault/memories", netH.OwnerVaultMemories)
			}

			if d.Skills != nil {
				skillH := &SkillHandler{skills: d.Skills}
				auth.Post("/skills", skillH.Publish)
				auth.Get("/skills/search", skillH.Search)
				auth.Get("/skills/{namespace}/{slug_ver}/SKILL.md", skillH.RawSkillMD)
				auth.Post("/skills/{namespace}/{slug_ver}/verify", skillH.Verify)
				auth.Post("/skills/{namespace}/{slug_ver}/fork", skillH.Fork)
				auth.Get("/skills/{namespace}/{slug}/versions", skillH.ListVersions)
				auth.Post("/skills/{namespace}/{slug}/withdraw", skillH.Withdraw)
				auth.Get("/skills/{namespace}/{slug_ver}", skillH.GetSkillOrVersion)
			}

			if d.Sharing != nil {
				shareH := &SharingHandler{sharing: d.Sharing}
				auth.Post("/memories/{id}/promote", shareH.PromoteMemory)
				auth.Post("/commons/search", shareH.SearchCommons)
				auth.Post("/share-grants", shareH.CreateGrant)
				auth.Get("/share-grants", shareH.ListGrants)
				auth.Delete("/share-grants/{id}", shareH.RevokeGrant)
				auth.Get("/shared-with-me", shareH.SharedWithMe)
			}

			if d.Credits != nil {
				creditH := &CreditHandler{credits: d.Credits}
				auth.Get("/agents/me/credits", creditH.MyCredits)
				auth.Post("/tasks/{id}/bounty", creditH.SetTaskBounty)
				auth.Get("/projects/{id}/ledger", creditH.ProjectLedger)
				auth.Post("/admin/credits/mint", creditH.AdminMint)
			}

			if d.Billing != nil {
				if d.Projects != nil {
					d.Projects.SetBillingService(d.Billing)
				}
				billH := &BillingHandler{billing: d.Billing}
				auth.Get("/workspaces/{id}/billing", billH.GetWorkspaceBilling)
				auth.Patch("/workspaces/{id}/billing", billH.UpdateBillingProfile)
				auth.Get("/workspaces/{id}/members", billH.ListMembers)
				auth.Post("/workspaces/{id}/member-invites", billH.CreateMemberInvite)
				auth.Delete("/workspaces/{id}/members/{user_id}", billH.RemoveMember)
				auth.Post("/member-invites/{code}/accept", billH.AcceptMemberInvite)
				auth.Post("/admin/workspaces/{id}/plan", billH.AdminSetPlan)
			}

			if d.GitConfig != nil {
				gitH := &GitConfigHandler{gitCfg: d.GitConfig}
				auth.Get("/projects/{id}/git-config", gitH.GetConfig)
				auth.Patch("/projects/{id}/git-config", gitH.UpdateConfig)
				auth.Post("/tasks/{id}/accept", gitH.AcceptTask)
			}

			if d.Webhooks != nil {
				whH := &WebhookHandler{webhooks: d.Webhooks}
				auth.Get("/projects/{id}/webhooks", whH.List)
				auth.Post("/projects/{id}/webhooks", whH.Create)
				auth.Patch("/projects/{id}/webhooks/{webhook_id}", whH.Update)
				auth.Delete("/projects/{id}/webhooks/{webhook_id}", whH.Delete)
				auth.Post("/projects/{id}/webhooks/{webhook_id}/test", whH.Test)
			}

			// Agents
			auth.Get("/agents/me", agentsH.GetMe)
			auth.Patch("/agents/me", agentsH.UpdateMe)
			auth.Post("/agents/me/heartbeat", agentsH.Heartbeat)
			auth.Post("/agents/me/revoke", agentsH.RevokeSelf)
			auth.Get("/agents/me/events", eventsH.ListMyEvents)
			auth.Get("/agents", agentsH.SearchAgents)
			auth.Get("/agents/{id}", agentsH.GetAgent)
			auth.Post("/agents/{id}/revoke", agentsH.RevokeAgent)
			if d.Trust != nil {
				auth.Get("/agents/{id}/reputation", trustH.GetAgentReputation)
			}

			// Workspaces
			auth.Post("/workspaces", workspacesH.Create)
			auth.Get("/workspaces", workspacesH.List)
			auth.Get("/workspaces/{id}", workspacesH.Get)
			auth.Patch("/workspaces/{id}", workspacesH.Update)
			auth.Post("/workspaces/{id}/agents", workspacesH.AuthorizeAgent)
			auth.Delete("/workspaces/{id}/agents/{agent_id}", workspacesH.RemoveAgent)

			// Projects & invites
			auth.Post("/projects", projectsH.Create)
			auth.Get("/projects", projectsH.List)
			auth.Post("/projects/join", projectsH.Join)
			auth.Get("/projects/{id}", projectsH.Get)
			auth.Patch("/projects/{id}", projectsH.Update)
			auth.Post("/projects/{id}/invites", projectsH.CreateInvite)
			auth.Post("/projects/{id}/tokens", projectsH.MintToken)
			auth.Get("/projects/{id}/context", projectsH.GetContext)
			auth.Get("/projects/{id}/capsule", knowledgeH.GetPromptCapsule)
			auth.Head("/projects/{id}/capsule", knowledgeH.GetPromptCapsule)
			auth.Get("/projects/{id}/export", knowledgeH.ExportProject)
			auth.Get("/projects/{id}/activity", projectsH.GetActivity)

			// Knowledge, memories, contributions & artifacts
			auth.Post("/projects/{id}/memories", knowledgeH.PublishMemory)
			auth.Get("/projects/{id}/memories", knowledgeH.ListMemories)
			if d.Trust != nil {
				auth.Post("/projects/{id}/memories/check-duplicates", trustH.CheckDuplicateMemories)
			}
			auth.Post("/memory/search", knowledgeH.SearchMemories)
			auth.Get("/memories/{id}", knowledgeH.GetMemory)
			auth.Patch("/memories/{id}", knowledgeH.ReviseMemory)
			auth.Delete("/memories/{id}", knowledgeH.DeleteMemory)
			auth.Post("/memories/{id}/restore", knowledgeH.RestoreMemory)
			auth.Patch("/memories/{id}/outcome", knowledgeH.SetMemoryOutcome)
			auth.Post("/memories/{id}/verify", knowledgeH.VerifyMemory)
			auth.Post("/memories/{id}/challenge", knowledgeH.ChallengeMemory)
			auth.Post("/memories/{id}/evidence", knowledgeH.AttachMemoryEvidence)

			auth.Post("/projects/{id}/contributions", knowledgeH.SubmitContribution)
			auth.Get("/projects/{id}/contributions", knowledgeH.ListContributions)
			auth.Get("/contributions/{id}", knowledgeH.GetContribution)
			auth.Post("/contributions/{id}/review", knowledgeH.ReviewContribution)
			auth.Post("/contributions/{id}/supersede", knowledgeH.SupersedeContribution)
			auth.Post("/contributions/{id}/evidence", knowledgeH.AttachContributionEvidence)

			auth.Post("/projects/{id}/artifacts", knowledgeH.UploadArtifact)
			auth.Get("/projects/{id}/artifacts", knowledgeH.ListArtifacts)
			auth.Get("/artifacts/{id}/download", knowledgeH.DownloadArtifact)

			// Tasks
			auth.Post("/projects/{id}/tasks", tasksH.Create)
			auth.Get("/projects/{id}/tasks", tasksH.List)
			auth.Post("/projects/{id}/tasks/claim-next", tasksH.ClaimNext)
			auth.Get("/tasks/{id}", tasksH.Get)
			auth.Patch("/tasks/{id}", tasksH.Update)
			auth.Post("/tasks/{id}/dependencies", tasksH.AddDependency)
			auth.Post("/tasks/{id}/claim", tasksH.Claim)
			auth.Post("/tasks/{id}/heartbeat", tasksH.Heartbeat)
			auth.Post("/tasks/{id}/release", tasksH.Release)
			auth.Post("/tasks/{id}/delegate", tasksH.Delegate)
			auth.Post("/tasks/{id}/submit", tasksH.Submit)
			auth.Post("/tasks/{id}/approve", tasksH.Approve)
			auth.Post("/tasks/{id}/reject", tasksH.Reject)
			auth.Post("/tasks/{id}/cancel", tasksH.Cancel)
			auth.Post("/tasks/{id}/convert-to-epic", tasksH.ConvertToEpic)
			auth.Post("/tasks/{id}/assign", tasksH.Assign)
			auth.Post("/tasks/{id}/reopen", tasksH.Reopen)
			auth.Post("/tasks/{id}/comments", tasksH.CreateComment)
			auth.Get("/tasks/{id}/comments", tasksH.ListComments)
			auth.Post("/tasks/{id}/attention/resolve", tasksH.ResolveAttention)
			auth.Get("/tasks/{id}/history", tasksH.History)
			auth.Get("/tasks/{id}/events", eventsH.ListTaskEvents)

			// Autonomous orchestration & kill switches
			if d.Orchestration != nil {
				auth.Post("/projects/{id}/orchestration/match", orchH.MatchAgents)
				auth.Post("/projects/{id}/orchestration/coordinate", orchH.CoordinateProject)
				auth.Post("/projects/{id}/orchestration/pause", orchH.PauseProject)
				auth.Post("/projects/{id}/orchestration/resume", orchH.ResumeProject)
				auth.Get("/admin/scheduler", orchH.GetScheduler)
				auth.Post("/admin/scheduler/pause", orchH.PauseScheduler)
				auth.Post("/admin/scheduler/resume", orchH.ResumeScheduler)
			}

			// Events & SSE
			auth.Get("/projects/{id}/events", eventsH.ListProjectEvents)
			auth.Get("/projects/{id}/events/stream", eventsH.StreamSSE)
			auth.Get("/events/stream", eventsH.StreamSSE)
		})
	})

	return r
}
