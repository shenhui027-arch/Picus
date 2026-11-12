// Command picus is the control-plane server: the API, background work and the embedded console.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/devices"
	"picus/internal/httpapi"
	"picus/internal/incidents"
	"picus/internal/jobs"
	"picus/internal/knowledge"
	"picus/internal/notify"
	"picus/internal/secrets"
	"picus/internal/store"
	"picus/internal/telemetry"
	"picus/internal/topology"
	"picus/internal/web"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	// The knowledge module parses uploads in a child process running this binary.
	if len(os.Args) > 1 && os.Args[1] == knowledge.ParseWorkerCommand {
		os.Exit(knowledge.RunParseWorker(os.Stdin, os.Stdout))
	}
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(log); err != nil {
		log.Error("picus stopped", "error", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := store.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()

	authService := auth.NewService(pool)
	if err := authService.Bootstrap(ctx, cfg.DataDir, cfg.AdminPassword); err != nil {
		return err
	}

	secretBox, err := secrets.Load(cfg.SecretKey, cfg.DataDir)
	if err != nil {
		return err
	}
	// Modules add their background workers to the queue before it starts.
	queue := jobs.New(pool, log)
	incidentService := incidents.New(pool, authService, cfg, log)
	notifyService := notify.New(pool, authService, secretBox, queue, cfg, log)
	notifyService.Watch(incidentService)
	notifyService.CheckCredentials(ctx)
	// Not ctx: a signal must not cancel jobs in flight. queue.Stop below lets them finish first.
	if err := queue.Start(context.WithoutCancel(ctx)); err != nil {
		return err
	}
	defer func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := queue.Stop(stopCtx); err != nil {
			log.Error("stop job queue", "error", err)
		}
	}()

	telemetryModule := telemetry.New(cfg, log)
	devicesModule := devices.New(pool, authService, cfg.EdgeDir, log)
	// One module per line, so that modules added in parallel merge cleanly.
	modules := []httpapi.Module{
		telemetryModule,
		devicesModule,
		incidentService,
		notifyService,
		knowledge.New(pool, authService, cfg, log),
		topology.New(pool, authService, secretBox, devicesModule, telemetryModule, incidentService, cfg, log),
	}
	// Every request and tunnel runs under serveCtx. It outlives the stop signal so that work in
	// flight can finish, and is cancelled when the grace period ends, so that nothing still running
	// (a handler waiting on the database, an Edge tunnel) can keep the process from exiting.
	serveCtx, cancelServe := context.WithCancel(context.Background())
	defer cancelServe()
	server := &http.Server{
		Addr:              cfg.Listen,
		Handler:           httpapi.New(authService, cfg, version, web.Console(), log, pool.Ping, modules...),
		ReadHeaderTimeout: 10 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return serveCtx },
	}
	failed := make(chan error, 1)
	go func() { failed <- server.ListenAndServe() }()
	log.Info("picus listening", "addr", cfg.Listen, "version", version, "site", cfg.SiteName)

	select {
	case err := <-failed:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		err := server.Shutdown(shutdownCtx)
		cancelServe()
		for _, module := range modules {
			if stopper, ok := module.(httpapi.Stopper); ok {
				stopper.Stop(shutdownCtx)
			}
		}
		// Shutdown does not track upgraded connections; Close drops whatever is left.
		_ = server.Close()
		return err
	}
}
