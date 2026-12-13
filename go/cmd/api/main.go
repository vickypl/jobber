package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"jobber/internal/api"
	"jobber/internal/config"
	"jobber/internal/discovery"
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
	if err := api.ValidateLocalhostBind(cfg.Env.BindAddr); err != nil {
		slog.Error("security bind check failed", "error", err)
		os.Exit(1)
	}

	repo, err := store.Open(cfg)
	if err != nil {
		slog.Error("open store failed", "error", err)
		os.Exit(1)
	}
	defer repo.Close()

	ctx := context.Background()
	profSvc := profile.NewService(repo)
	if _, err := profSvc.SyncFromConfig(ctx, cfg); err != nil {
		slog.Error("sync profile failed", "error", err)
		os.Exit(1)
	}

	pol := policy.NewEngine(cfg, repo)
	qaEng := qa.NewEngine(repo, pol)
	discSvc := discovery.NewService(repo)
	notif := notify.New(cfg)
	orch := workflow.NewOrchestrator(cfg, repo, pol, qaEng, notif)

	if recovered, err := orch.RecoverInterrupted(ctx); err == nil && recovered > 0 {
		slog.Warn("recovered interrupted submissions without resubmitting", "count", recovered)
	}

	srv := api.NewServer(cfg, repo, profSvc, discSvc, pol, qaEng, orch)
	httpSrv := &http.Server{
		Addr:              cfg.Env.BindAddr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		slog.Info("Jobber API & Dashboard listening on localhost",
			"url", "http://"+cfg.Env.BindAddr,
			"store_driver", cfg.Env.StoreDriver,
			"mode", cfg.Rules.Automation.Mode,
			"dry_run", cfg.Rules.Automation.DryRun,
		)
		if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			slog.Error("server error", "error", err)
			os.Exit(1)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shutdownCtx)
}
