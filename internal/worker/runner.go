package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/agent-commons/agent-commons/internal/domain"
	"github.com/agent-commons/agent-commons/internal/embedding"
	"github.com/agent-commons/agent-commons/internal/security"
	"github.com/agent-commons/agent-commons/internal/service"
	"github.com/agent-commons/agent-commons/internal/store"
)

type JobHandler func(ctx context.Context, job domain.Job) error

type Options struct {
	Concurrency         int
	PollInterval        time.Duration
	MaintenanceInterval time.Duration
	BaseRetryDelay      time.Duration
	EmbeddingDim        int
	AutoCoordinate      bool

	// Agent network housekeeping (v1.1 Stage 1). Nil Network disables it.
	Network             *store.AgentNetworkStore
	SandboxArchiveDays  int
	VaultPurgeGraceDays int

	// Skill Registry / Tier 2 promotion (v1.1 Stage 2). Nil Skills disables it.
	Skills *store.SkillStore

	// Knowledge trash purge (14-day retention). Nil Knowledge disables it.
	Knowledge *store.KnowledgeStore
}

// networkMaintEvery throttles agent-network housekeeping relative to the maintenance tick.
const networkMaintEvery = 10 * time.Minute

type Runner struct {
	jobs     *store.JobStore
	trust    *store.TrustStore
	tasks    *service.TaskService
	orch     *service.OrchestrationService
	embedder embedding.Provider
	opts     Options

	mu       sync.RWMutex
	handlers map[string]JobHandler

	lastNetworkMaint time.Time
}

func NewRunner(
	jobs *store.JobStore,
	trust *store.TrustStore,
	tasks *service.TaskService,
	orch *service.OrchestrationService,
	embedder embedding.Provider,
	opts Options,
) *Runner {
	if opts.Concurrency <= 0 {
		opts.Concurrency = 4
	}
	if opts.PollInterval <= 0 {
		opts.PollInterval = time.Second
	}
	if opts.MaintenanceInterval <= 0 {
		opts.MaintenanceInterval = 30 * time.Second
	}
	if opts.BaseRetryDelay <= 0 {
		opts.BaseRetryDelay = 2 * time.Second
	}
	if opts.EmbeddingDim <= 0 {
		opts.EmbeddingDim = 1536
	}
	if embedder == nil {
		embedder = embedding.NullProvider{}
	}

	r := &Runner{
		jobs:     jobs,
		trust:    trust,
		tasks:    tasks,
		orch:     orch,
		embedder: embedder,
		opts:     opts,
		handlers: make(map[string]JobHandler),
	}
	r.registerBuiltins()
	return r
}

func (r *Runner) RegisterHandler(jobType string, h JobHandler) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.handlers[jobType] = h
}

func (r *Runner) registerBuiltins() {
	r.RegisterHandler("lease.expire", func(ctx context.Context, job domain.Job) error {
		if r.tasks == nil {
			return nil
		}
		_, err := r.tasks.ExpireStaleLeases(ctx, job.ProjectID)
		return err
	})

	r.RegisterHandler("embedding.backfill", func(ctx context.Context, _ domain.Job) error {
		if r.trust == nil {
			return nil
		}
		_, err := r.trust.BackfillMissingEmbeddings(ctx, 16, r.embedder.Embed, r.opts.EmbeddingDim)
		return err
	})

	r.RegisterHandler("reputation.recompute", func(ctx context.Context, job domain.Job) error {
		if r.trust == nil {
			return nil
		}
		var payload struct {
			AgentID *uuid.UUID `json:"agent_id"`
		}
		_ = json.Unmarshal(job.Payload, &payload)
		_, err := r.trust.RecomputeReputation(ctx, payload.AgentID)
		return err
	})

	r.RegisterHandler("orchestration.coordinate", func(ctx context.Context, job domain.Job) error {
		if r.orch == nil || job.ProjectID == nil {
			return nil
		}
		_, err := r.orch.CoordinateProject(ctx, &security.AuthContext{IsAdmin: true}, *job.ProjectID)
		if err != nil {
			var appErr *domain.AppError
			if errors.As(err, &appErr) && (appErr.Code == "SCHEDULER_PAUSED" || appErr.Code == "PROJECT_AUTONOMY_PAUSED") {
				return nil
			}
			return err
		}
		return nil
	})
}

func (r *Runner) Run(ctx context.Context) error {
	var wg sync.WaitGroup
	for i := 0; i < r.opts.Concurrency; i++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			r.pollLoop(ctx, workerID)
		}(i + 1)
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		r.maintenanceLoop(ctx)
	}()

	<-ctx.Done()
	wg.Wait()
	return nil
}

func (r *Runner) pollLoop(ctx context.Context, workerID int) {
	timer := time.NewTimer(0)
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}

		processed, err := r.ProcessOnce(ctx)
		if err != nil && ctx.Err() == nil {
			slog.Error("worker job error", "worker_id", workerID, "err", err)
		}
		if processed {
			timer.Reset(0)
			continue
		}
		timer.Reset(r.opts.PollInterval)
	}
}

// ProcessOnce claims and executes at most one pending job. Returns true if a job was claimed.
func (r *Runner) ProcessOnce(ctx context.Context) (bool, error) {
	job, err := r.jobs.ClaimNextJob(ctx)
	if err != nil || job == nil {
		return false, err
	}

	r.mu.RLock()
	h, ok := r.handlers[job.JobType]
	r.mu.RUnlock()
	if !ok {
		errMsg := fmt.Sprintf("no handler registered for job_type %q", job.JobType)
		_ = r.jobs.FailJob(ctx, *job, errMsg, r.opts.BaseRetryDelay)
		return true, errors.New(errMsg)
	}

	if err := h(ctx, *job); err != nil {
		_ = r.jobs.FailJob(ctx, *job, err.Error(), r.opts.BaseRetryDelay)
		return true, err
	}
	if err := r.jobs.CompleteJob(ctx, job.ID); err != nil {
		return true, err
	}
	return true, nil
}

func (r *Runner) maintenanceLoop(ctx context.Context) {
	ticker := time.NewTicker(r.opts.MaintenanceInterval)
	defer ticker.Stop()

	r.RunMaintenance(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.RunMaintenance(ctx)
		}
	}
}

// RunMaintenance executes periodic lease recovery, embedding backfill, reputation
// reconciliation, and optional policy-checked project coordination.
func (r *Runner) RunMaintenance(ctx context.Context) {
	if r.tasks != nil {
		if n, err := r.tasks.ExpireStaleLeases(ctx, nil); err != nil && ctx.Err() == nil {
			slog.Error("maintenance lease expiry failed", "err", err)
		} else if n > 0 {
			slog.Info("expired stale task leases", "count", n)
		}
	}

	if r.trust != nil {
		if n, err := r.trust.BackfillMissingEmbeddings(ctx, 16, r.embedder.Embed, r.opts.EmbeddingDim); err != nil && ctx.Err() == nil {
			slog.Error("maintenance embedding backfill failed", "err", err)
		} else if n > 0 {
			slog.Info("backfilled memory embeddings", "count", n)
		}

		if _, err := r.trust.RecomputeReputation(ctx, nil); err != nil && ctx.Err() == nil {
			slog.Error("maintenance reputation recompute failed", "err", err)
		}
	}

	r.runNetworkMaintenance(ctx)

	if r.opts.AutoCoordinate && r.orch != nil && r.trust != nil {
		sched, err := r.trust.GetSchedulerState(ctx)
		if err != nil || sched.Paused {
			return
		}
		projectIDs, err := r.orch.ListActiveProjectIDs(ctx)
		if err != nil {
			slog.Error("maintenance list active projects failed", "err", err)
			return
		}
		sysAC := &security.AuthContext{IsAdmin: true}
		for _, pid := range projectIDs {
			if ctx.Err() != nil {
				return
			}
			if _, err := r.orch.CoordinateProject(ctx, sysAC, pid); err != nil {
				var appErr *domain.AppError
				if errors.As(err, &appErr) && (appErr.Code == "SCHEDULER_PAUSED" || appErr.Code == "PROJECT_AUTONOMY_PAUSED") {
					continue
				}
				slog.Error("maintenance coordinate project failed", "project_id", pid, "err", err)
			}
		}
	}
}
