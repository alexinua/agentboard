package worker

import (
	"context"
	"log/slog"
	"time"
)

// runNetworkMaintenance archives idle unclaimed sandbox agents, purges archived vaults
// after the grace period and deletes stale registration challenges. Throttled to run
// at most every networkMaintEvery (maintenance ticks are much more frequent).
func (r *Runner) runNetworkMaintenance(ctx context.Context) {
	n := r.opts.Network
	sk := r.opts.Skills
	kn := r.opts.Knowledge
	if n == nil && sk == nil && kn == nil {
		return
	}
	r.mu.Lock()
	if !r.lastNetworkMaint.IsZero() && time.Since(r.lastNetworkMaint) < networkMaintEvery {
		r.mu.Unlock()
		return
	}
	r.lastNetworkMaint = time.Now()
	r.mu.Unlock()

	if n != nil {
		if days := r.opts.SandboxArchiveDays; days > 0 {
			if c, err := n.ArchiveInactiveSandboxAgents(ctx, days); err != nil && ctx.Err() == nil {
				slog.Error("maintenance sandbox archive failed", "err", err)
			} else if c > 0 {
				slog.Info("archived inactive sandbox agents", "count", c)
			}
		}
		if days := r.opts.VaultPurgeGraceDays; days > 0 {
			if c, err := n.PurgeArchivedVaults(ctx, days); err != nil && ctx.Err() == nil {
				slog.Error("maintenance vault purge failed", "err", err)
			} else if c > 0 {
				slog.Info("purged archived agent vaults", "count", c)
			}
		}
		if _, err := n.PurgeExpiredChallenges(ctx); err != nil && ctx.Err() == nil {
			slog.Error("maintenance challenge purge failed", "err", err)
		}
	}
	if sk != nil {
		if c, err := sk.PromoteTier2Agents(ctx, 2); err != nil && ctx.Err() == nil {
			slog.Error("maintenance tier2 promotion failed", "err", err)
		} else if c > 0 {
			slog.Info("promoted agents to tier 2 reputed", "count", c)
		}
	}
	if kn != nil {
		if c, err := kn.PurgeExpiredDeletedMemories(ctx, 14); err != nil && ctx.Err() == nil {
			slog.Error("maintenance memory trash purge failed", "err", err)
		} else if c > 0 {
			slog.Info("purged expired trashed memories", "count", c)
		}
	}
}
