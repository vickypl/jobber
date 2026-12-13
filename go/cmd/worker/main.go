package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"jobber/internal/config"
	"jobber/internal/discovery"
	"jobber/internal/mail"
	"jobber/internal/notify"
	"jobber/internal/policy"
	"jobber/internal/profile"
	"jobber/internal/qa"
	"jobber/internal/store"
	"jobber/internal/workflow"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		slog.Error("load config failed", "error", err)
		os.Exit(1)
	}
	repo, err := store.Open(cfg)
	if err != nil {
		slog.Error("open store failed", "error", err)
		os.Exit(1)
	}
	defer repo.Close()

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	profSvc := profile.NewService(repo)
	cand, err := profSvc.SyncFromConfig(ctx, cfg)
	if err != nil {
		slog.Error("sync profile failed", "error", err)
		os.Exit(1)
	}

	pol := policy.NewEngine(cfg, repo)
	qaEng := qa.NewEngine(repo, pol)
	discSvc := discovery.NewService(repo)
	notif := notify.New(cfg)
	orch := workflow.NewOrchestrator(cfg, repo, pol, qaEng, notif)
	verifyCoord := mail.NewVerificationCoordinator()

	// 1. Crash recovery (Section 14: never resubmit after submit_intent)
	if rec, err := orch.RecoverInterrupted(ctx); err == nil && rec > 0 {
		slog.Warn("recovered interrupted workflows", "count", rec)
	}

	// 2. Clean sensitive screenshots & traces older than 30 days (Section 13)
	purged := purgeExpiredArtifacts(cfg.Env.ArtifactsDir, cfg.Env.RetentionDays)
	if purged > 0 {
		slog.Info("purged expired artifacts (>30d)", "count", purged)
	}

	// 3. Initial discovery pass
	slog.Info("Jobber Go Worker started", "poll_interval_hours", cfg.Rules.Automation.PollIntervalHours)
	runDiscoveryPass(ctx, discSvc, cfg, cand.ID)
	escalateStaleUnconfirmed(ctx, repo, notif)

	discTicker := time.NewTicker(time.Duration(cfg.Rules.Automation.PollIntervalHours) * time.Hour)
	defer discTicker.Stop()

	staleTicker := time.NewTicker(30 * time.Minute)
	defer staleTicker.Stop()

	for {
		mailTimer := time.NewTimer(verifyCoord.PollInterval())
		select {
		case <-ctx.Done():
			mailTimer.Stop()
			slog.Info("Jobber Go Worker shutting down cleanly")
			return
		case <-discTicker.C:
			mailTimer.Stop()
			if !pol.IsPaused() {
				runDiscoveryPass(ctx, discSvc, cfg, cand.ID)
			}
		case <-staleTicker.C:
			mailTimer.Stop()
			escalateStaleUnconfirmed(ctx, repo, notif)
			purgeExpiredArtifacts(cfg.Env.ArtifactsDir, cfg.Env.RetentionDays)
		case <-mailTimer.C:
			// Adaptive Gmail poll hook (7s when waiting on OTP, 15m idle per Section 10)
			if cfg.Env.GmailEnabled {
				slog.Debug("gmail poll tick", "interval", verifyCoord.PollInterval().String())
			}
		}
	}
}

func runDiscoveryPass(ctx context.Context, disc *discovery.Service, cfg *config.AppConfig, candidateID int64) {
	sum, err := disc.RunWatchlistSync(ctx, cfg, candidateID)
	if err != nil {
		slog.Error("discovery pass failed", "error", err)
		return
	}
	slog.Info("discovery pass completed",
		"sources", sum.FetchedSources,
		"new_or_updated", sum.NewOrUpdated,
		"shortlisted", sum.Shortlisted,
		"closed", sum.ClosedPostings,
	)
}

// escalateStaleUnconfirmed implements Section 9.3:
// "Otherwise the record is Unconfirmed; watch email for 48 hours, then ask you."
func escalateStaleUnconfirmed(ctx context.Context, repo store.Repository, notif *notify.Notifier) {
	apps, err := repo.ListApplications(ctx, store.ApplicationFilter{})
	if err != nil {
		return
	}
	cutoff := time.Now().UTC().Add(-48 * time.Hour)
	for _, a := range apps {
		if a.Status != store.StatusUnconfirmed {
			continue
		}
		refTime := a.CreatedAt
		if a.SubmitIntentAt != nil {
			refTime = *a.SubmitIntentAt
		}
		if refTime.Before(cutoff) {
			a.Status = store.StatusNeedsManual
			_ = repo.UpdateApplication(ctx, a)
			task, err := repo.CreateManualTask(ctx, store.ManualTask{
				ApplicationID: a.ID,
				Reason:        "unconfirmed_48h",
				Prompt:        "48 hours elapsed without confirmation email after submit attempt. Check candidate portal or email manually and confirm whether applied.",
			})
			if err == nil {
				notif.AlertManualTask(ctx, task)
			}
		}
	}
}

func purgeExpiredArtifacts(dir string, retentionDays int) int {
	if dir == "" || retentionDays <= 0 {
		return 0
	}
	cutoff := time.Now().AddDate(0, 0, -retentionDays)
	removed := 0
	_ = filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info == nil || info.IsDir() {
			return nil
		}
		if info.ModTime().Before(cutoff) {
			if os.Remove(path) == nil {
				removed++
			}
		}
		return nil
	})
	return removed
}
