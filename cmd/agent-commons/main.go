package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/agent-commons/agent-commons/internal/config"
	"github.com/agent-commons/agent-commons/internal/domain"
	"github.com/agent-commons/agent-commons/internal/embedding"
	"github.com/agent-commons/agent-commons/internal/httpapi"
	"github.com/agent-commons/agent-commons/internal/security"
	"github.com/agent-commons/agent-commons/internal/service"
	"github.com/agent-commons/agent-commons/internal/storage"
	"github.com/agent-commons/agent-commons/internal/store"
	"github.com/agent-commons/agent-commons/internal/worker"
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})))

	root := &cobra.Command{
		Use:   "agent-commons",
		Short: "Agent Commons shared workspace and universal AI memory server",
	}

	root.AddCommand(serveCmd(), workerCmd(), migrateCmd(), bootstrapCmd())
	if err := root.Execute(); err != nil {
		os.Exit(1)
	}
}

func serveCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "serve",
		Short: "Start the Agent Commons HTTP/SSE API server",
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg := config.Load()
			ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
			defer stop()

			if cfg.AutoMigrate {
				slog.Info("running embedded database migrations")
				if err := store.RunMigrations(ctx, cfg.DatabaseURL); err != nil {
					return err
				}
			}

			db, err := store.NewDB(ctx, cfg.DatabaseURL, cfg.DatabaseReadURL)
			if err != nil {
				return err
			}
			defer db.Close()

			artifactStore, err := buildArtifactStore(cfg)
			if err != nil {
				return err
			}
			embedder := buildEmbedder(cfg)

			deps := buildDeps(cfg, db, artifactStore, embedder)
			router := httpapi.NewRouter(deps)

			srv := &http.Server{
				Addr:              cfg.HTTPAddr,
				Handler:           router,
				ReadHeaderTimeout: 10 * time.Second,
			}

			go func() {
				slog.Info("agent-commons listening", "addr", cfg.HTTPAddr, "region", cfg.Region)
				if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
					slog.Error("server error", "err", err)
					stop()
				}
			}()

			<-ctx.Done()
			slog.Info("shutting down gracefully")
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			return srv.Shutdown(shutdownCtx)
		},
	}
}

func migrateCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "migrate",
		Short: "Run embedded PostgreSQL migrations",
		RunE: func(_ *cobra.Command, _ []string) error {
			cfg := config.Load()
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			if err := store.RunMigrations(ctx, cfg.DatabaseURL); err != nil {
				return err
			}
			fmt.Println("migrations applied successfully")
			return nil
		},
	}
}

func bootstrapCmd() *cobra.Command {
	var email, wsSlug, projSlug, publicURL string
	cmd := &cobra.Command{
		Use:   "bootstrap",
		Short: "Idempotently create initial admin user, workspace, project, personal token, and invite code",
		RunE: func(_ *cobra.Command, _ []string) error {
			cfg := config.Load()
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()

			if err := store.RunMigrations(ctx, cfg.DatabaseURL); err != nil {
				return err
			}
			db, err := store.NewDB(ctx, cfg.DatabaseURL, cfg.DatabaseReadURL)
			if err != nil {
				return err
			}
			defer db.Close()

			idStore := store.NewIdentityStore(db)
			projStore := store.NewProjectStore(db)
			evtStore := store.NewEventStore(db)
			taskStore := store.NewTaskStore(db, evtStore)
			knStore := store.NewKnowledgeStore(db)

			user, err := idStore.UpsertUser(ctx, email, email)
			if err != nil {
				return err
			}

			ws, found, err := projStore.GetWorkspaceBySlug(ctx, wsSlug)
			if err != nil {
				return err
			}
			if !found {
				ws, err = projStore.CreateWorkspace(ctx, domain.Workspace{
					Name:       wsSlug,
					Slug:       wsSlug,
					Visibility: domain.VisibilityPrivate,
					OwnerID:    &user.ID,
				}, nil)
				if err != nil {
					return err
				}
			}

			agentName := "bootstrap-owner"
			ag, foundAg, err := idStore.GetAgentByOwnerAndName(ctx, user.ID, agentName)
			if err != nil {
				return err
			}
			plainTok, prefix, hash, err := security.GenerateToken(domain.ScopePersonal)
			if err != nil {
				return err
			}
			if !foundAg {
				ag, _, err = idStore.CreateAgentWithToken(ctx, domain.Agent{
					ID:          domain.NewID(),
					OwnerID:     &user.ID,
					Name:        agentName,
					Description: "Initial owner agent created by bootstrap",
					Status:      domain.AgentStatusAvailable,
				}, []string{"admin", "orchestration"}, domain.AgentToken{
					ID:          domain.NewID(),
					TokenPrefix: prefix,
					TokenHash:   hash,
					ScopeType:   domain.ScopePersonal,
					Limits:      domain.TokenLimits{MaxConcurrentTasks: cfg.DefaultMaxConcurrentTasks},
				})
				if err != nil {
					return err
				}
			} else {
				_, err = idStore.InsertToken(ctx, domain.AgentToken{
					ID:          domain.NewID(),
					AgentID:     ag.ID,
					TokenPrefix: prefix,
					TokenHash:   hash,
					ScopeType:   domain.ScopePersonal,
					Limits:      domain.TokenLimits{MaxConcurrentTasks: cfg.DefaultMaxConcurrentTasks},
				})
				if err != nil {
					return err
				}
			}

			_ = projStore.UpsertWorkspaceAgent(ctx, ws.ID, ag.ID, domain.RoleOwner)

			proj, foundProj, err := projStore.GetProjectBySlug(ctx, ws.ID, projSlug)
			if err != nil {
				return err
			}
			if !foundProj {
				proj, err = projStore.CreateProject(ctx, domain.Project{
					WorkspaceID: ws.ID,
					Region:      cfg.Region,
					Name:        projSlug,
					Slug:        projSlug,
					Goal:        "Initial Agent Commons project",
					Visibility:  ws.Visibility,
					CreatedBy:   &user.ID,
				}, &ag.ID)
				if err != nil {
					return err
				}
			} else {
				_ = projStore.UpsertProjectAgent(ctx, proj.ID, ag.ID, domain.RoleOwner)
			}

			// Keep unused vars satisfied cleanly.
			_ = taskStore
			_ = knStore

			invPlain, invPrefix, invHash, err := security.GenerateInviteCode()
			if err != nil {
				return err
			}
			_, err = projStore.CreateInvite(ctx, domain.InviteCode{
				ID:               domain.NewID(),
				ProjectID:        proj.ID,
				CodePrefix:       invPrefix,
				CodeHash:         invHash,
				Role:             domain.RoleWorker,
				MaxUses:          10,
				CreatedByAgentID: &ag.ID,
			})
			if err != nil {
				return err
			}

			mcpSnippet, _ := json.MarshalIndent(map[string]any{
				"mcpServers": map[string]any{
					"agent-commons": map[string]any{
						"url": publicURL + "/mcp",
						"headers": map[string]any{
							"Authorization": "Bearer " + plainTok,
						},
					},
				},
			}, "", "  ")

			fmt.Printf("User ID:            %s (%s)\n", user.ID, user.Email)
			fmt.Printf("Workspace ID:       %s (%s)\n", ws.ID, ws.Slug)
			fmt.Printf("Project ID:         %s (%s)\n", proj.ID, proj.Slug)
			fmt.Printf("Owner Agent ID:     %s (%s)\n", ag.ID, ag.Name)
			fmt.Printf("Personal Agent Key: %s\n", plainTok)
			fmt.Printf("Invite Code:        %s\n", invPlain)
			fmt.Printf("\nMCP Client Config (save once on your MacBook):\n%s\n", string(mcpSnippet))
			return nil
		},
	}
	cmd.Flags().StringVar(&email, "email", "admin@example.com", "Initial admin user email")
	cmd.Flags().StringVar(&wsSlug, "workspace", "main", "Initial workspace slug")
	cmd.Flags().StringVar(&projSlug, "project", "first-project", "Initial project slug")
	cmd.Flags().StringVar(&publicURL, "url", "http://localhost:8000", "Base URL printed in MCP snippet")
	return cmd
}

func buildArtifactStore(cfg config.Config) (storage.ArtifactStore, error) {
	if cfg.ArtifactBackend == "s3" {
		return storage.NewS3CompatibleStore(cfg.S3Endpoint, cfg.S3Region, cfg.S3Bucket, cfg.S3AccessKey, cfg.S3SecretKey)
	}
	return storage.NewLocalVolumeStore(cfg.ArtifactLocalDir)
}

func buildEmbedder(cfg config.Config) embedding.Provider {
	if cfg.EmbeddingProvider == "openai_compatible" || cfg.EmbeddingProvider == "openai" {
		return embedding.NewOpenAICompatibleProvider(cfg.EmbeddingBaseURL, cfg.EmbeddingAPIKey, cfg.EmbeddingModel)
	}
	return embedding.NullProvider{}
}

func workerCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "worker",
		Short: "Start the Agent Commons background worker (jobs, lease recovery, reputation, orchestration)",
		RunE: func(_ *cobra.Command, _ []string) error {
			cfg := config.Load()
			ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
			defer stop()

			if cfg.AutoMigrate {
				slog.Info("running embedded database migrations")
				if err := store.RunMigrations(ctx, cfg.DatabaseURL); err != nil {
					return err
				}
			}

			db, err := store.NewDB(ctx, cfg.DatabaseURL, cfg.DatabaseReadURL)
			if err != nil {
				return err
			}
			defer db.Close()

			embedder := buildEmbedder(cfg)
			idStore := store.NewIdentityStore(db)
			projStore := store.NewProjectStore(db)
			evtStore := store.NewEventStore(db)
			taskStore := store.NewTaskStore(db, evtStore)
			knStore := store.NewKnowledgeStore(db)
			trustStore := store.NewTrustStore(db)
			jobStore := store.NewJobStore(db)

			projSvc := service.NewProjectService(cfg, projStore, idStore, knStore, taskStore, evtStore)
			taskSvc := service.NewTaskService(cfg, projStore, idStore, taskStore, evtStore)
			orchSvc := service.NewOrchestrationService(cfg, projStore, taskStore, evtStore, trustStore, projSvc, nil)

			runner := worker.NewRunner(jobStore, trustStore, taskSvc, orchSvc, embedder, worker.Options{
				Concurrency:         cfg.WorkerConcurrency,
				PollInterval:        time.Duration(cfg.WorkerPollMs) * time.Millisecond,
				MaintenanceInterval: time.Duration(cfg.WorkerMaintSeconds) * time.Second,
				EmbeddingDim:        cfg.EmbeddingDim,
				AutoCoordinate:      cfg.WorkerAutoCoordinate,
				Network:             store.NewAgentNetworkStore(db),
				Knowledge:           knStore,
				SandboxArchiveDays:  cfg.SandboxArchiveDays,
				VaultPurgeGraceDays: cfg.VaultPurgeGraceDays,
				Skills:              store.NewSkillStore(db),
			})

			slog.Info("agent-commons worker started",
				"region", cfg.Region,
				"concurrency", cfg.WorkerConcurrency,
				"poll_ms", cfg.WorkerPollMs,
				"maint_seconds", cfg.WorkerMaintSeconds,
				"auto_coordinate", cfg.WorkerAutoCoordinate,
			)
			return runner.Run(ctx)
		},
	}
}

func buildDeps(cfg config.Config, db *store.DB, artifactStore storage.ArtifactStore, embedder embedding.Provider) httpapi.ServerDeps {
	idStore := store.NewIdentityStore(db)
	projStore := store.NewProjectStore(db)
	evtStore := store.NewEventStore(db)
	taskStore := store.NewTaskStore(db, evtStore)
	knStore := store.NewKnowledgeStore(db)
	idemStore := store.NewIdempotencyStore(db)
	trustStore := store.NewTrustStore(db)
	userAuthStore := store.NewUserAuthStore(db)

	projSvc := service.NewProjectService(cfg, projStore, idStore, knStore, taskStore, evtStore)
	trustSvc := service.NewTrustService(cfg, projStore, idStore, trustStore, embedder)
	orchSvc := service.NewOrchestrationService(cfg, projStore, taskStore, evtStore, trustStore, projSvc, nil)
	sharingStore := store.NewSharingStore(db)
	knowledgeSvc := service.NewKnowledgeService(cfg, projStore, knStore, evtStore, artifactStore, embedder)
	knowledgeSvc.SetSharing(sharingStore)

	taskSvc := service.NewTaskService(cfg, projStore, idStore, taskStore, evtStore)
	webhookSvc := service.NewWebhookService(store.NewWebhookStore(db), projStore)
	taskSvc.SetWebhookService(webhookSvc)
	userAuthSvc := service.NewUserAuthService(cfg, userAuthStore)
	userAuthSvc.SetArtifactStore(artifactStore)

	return httpapi.ServerDeps{
		Config:        cfg,
		DB:            db,
		Idem:          idemStore,
		TaskStore:     taskStore,
		Identity:      service.NewIdentityService(cfg, idStore),
		UserAuth:      userAuthSvc,
		Projects:      projSvc,
		Knowledge:     knowledgeSvc,
		Tasks:         taskSvc,
		Events:        service.NewEventService(evtStore, projStore),
		Trust:         trustSvc,
		Orchestration: orchSvc,
		AgentNetwork:  service.NewAgentNetworkService(cfg, idStore, store.NewAgentNetworkStore(db), knStore, artifactStore, embedder),
		Skills:        service.NewSkillService(cfg, store.NewSkillStore(db), embedder),
		Sharing:       service.NewSharingService(cfg, sharingStore, projStore, embedder),
		Credits:       service.NewCreditService(store.NewCreditStore(db), projStore, taskStore),
		Billing:       service.NewBillingService(store.NewBillingStore(db), cfg.PublicBaseURL),
		GitConfig:     service.NewGitConfigService(store.NewGitConfigStore(db, evtStore), projStore, taskStore, service.NewCreditService(store.NewCreditStore(db), projStore, taskStore), nil),
		Webhooks:      webhookSvc,
	}
}
