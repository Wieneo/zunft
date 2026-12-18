// Command zunft runs the team's AI hub. One binary, several roles:
//
//	zunft serve      web UI, API and webhooks
//	zunft work       background jobs (River)
//	zunft dev        serve and work in one process, for development
//	zunft migrate    apply database migrations
//	zunft openapi    print the OpenAPI spec (JSON)
//	zunft version    print the version
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/pprof"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"zunft/internal/api"
	"zunft/internal/auth"
	"zunft/internal/config"
	"zunft/internal/db"
	"zunft/internal/live"
	"zunft/internal/mcpserver"
	"zunft/internal/runner"
	"zunft/internal/webui"
)

var version = "dev"

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	cmd := "serve"
	if len(args) > 0 {
		cmd = args[0]
	}
	switch cmd {
	case "openapi":
		return printOpenAPI()
	case "version":
		fmt.Println(version)
		return nil
	case "run":
		// Inside a run's sandbox: no configuration, no database, only the run's token.
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return runner.Run(ctx, runner.EnvFromOS(), newLogger("info", "text"))
	case "fetch":
		// Inside a fetch sandbox (D99): only the fetch's token.
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return runner.Fetch(ctx, runner.FetchEnvFromOS(), newLogger("info", "text"))
	case "serve", "work", "dev", "migrate":
	default:
		return fmt.Errorf("unknown command %q (serve, work, dev, migrate, run, fetch, openapi, version)", cmd)
	}

	cfg, err := config.Load()
	if err != nil {
		return err
	}
	log := newLogger(cfg.LogLevel, cfg.LogFormat)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := db.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	if cmd == "migrate" || cfg.MigrateOnStart {
		if err := db.Migrate(ctx, pool); err != nil {
			return fmt.Errorf("migrate: %w", err)
		}
		if cmd == "migrate" {
			log.Info("migrations applied")
			return nil
		}
	} else if err := waitForMigrations(ctx, pool, cfg.MigrateWait, log); err != nil {
		return err
	}
	z, err := build(cmd, cfg, pool, log)
	if err != nil {
		return err
	}
	return z.run(ctx)
}

// serveInternal serves the cluster-internal endpoints runs and Mem0 talk to: in the server
// the model proxy, MCP for runs and the runner API; in the worker the git and module proxy.
// The ingress never routes here.
func serveInternal(ctx context.Context, addr string, handlers map[string]http.Handler, log *slog.Logger) error {
	mux := http.NewServeMux()
	for pattern, h := range handlers {
		mux.Handle(pattern, h)
	}
	return listen(ctx, "internal", addr, mux, log)
}

// serveOps serves Prometheus metrics and Go's profiler, for operators only: runs can't
// reach this port.
func serveOps(ctx context.Context, addr string, reg *prometheus.Registry, log *slog.Logger) error {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) })
	mux.Handle("GET /metrics", promhttp.HandlerFor(reg, promhttp.HandlerOpts{}))
	mux.HandleFunc("/debug/pprof/", pprof.Index)
	mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
	return listen(ctx, "ops", addr, mux, log)
}

func listen(ctx context.Context, name, addr string, h http.Handler, log *slog.Logger) error {
	srv := &http.Server{Addr: addr, Handler: h, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()
	log.Info(name+" listener", "addr", addr)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func serve(ctx context.Context, cfg config.Config, pool *pgxpool.Pool, svc api.Services, log *slog.Logger) error {
	c, mem := svc.Core, svc.Memory
	sm := auth.NewSessionManager(pool, cfg)
	oidc, err := auth.NewOIDC(ctx, cfg, c, sm, log)
	if err != nil {
		return err
	}

	r := chi.NewRouter()
	r.Use(middleware.RequestID, middleware.Recoverer)
	r.Use(func(next http.Handler) http.Handler { return http.NewCrossOriginProtection().Handler(next) })
	var draining atomic.Bool // set on shutdown: no new requests, please
	r.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) })
	r.Get("/readyz", func(w http.ResponseWriter, r *http.Request) {
		if draining.Load() {
			http.Error(w, "shutting down", http.StatusServiceUnavailable)
			return
		}
		if err := pool.Ping(r.Context()); err != nil {
			http.Error(w, "database unavailable", http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte("ok"))
	})
	if svc.GitHubWebhook != nil {
		r.Handle("/webhooks/github", svc.GitHubWebhook)
	}
	// MCP and the model endpoint authenticate with personal tokens, not the session cookie.
	if svc.ModelEndpoint != nil {
		r.Handle("/v1/*", svc.ModelEndpoint)
	}
	r.Handle("/mcp", mcpserver.Handler(c, mem, &mcpserver.Sources{Catalog: svc.Catalog, Briefings: svc.Briefings, Consults: svc.Consults, Repos: svc.Runs, Summaries: svc.Indexer, Jira: svc.Jira, Cases: svc.Cases}, version, log))
	// Live updates: the browsers learn which tables changed (live.Hub, from Postgres notifications).
	hub := live.New(cfg.DatabaseURL, log)
	go hub.Run(ctx)
	r.Group(func(r chi.Router) {
		r.Use(sm.LoadAndSave, auth.Middleware(sm, c, log))
		r.Get("/api/events", hub.ServeHTTP)
		if svc.Threads != nil {
			// A question to the chat, answered as a stream of events (D117).
			r.Post("/api/chat/ask", svc.Threads.Ask)
		}
		oidc.Routes(r)
		svc.Sessions = sm
		api.Register(humachi.New(r, api.Config(version)), svc)
	})
	r.NotFound(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"title":"Not Found","status":404}`))
			return
		}
		webui.Handler().ServeHTTP(w, r)
	})

	srv := &http.Server{Addr: cfg.Addr, Handler: r, ReadHeaderTimeout: 10 * time.Second}
	srv.RegisterOnShutdown(hub.Close) // event streams never go idle: end them
	go func() {
		<-ctx.Done()
		if cfg.ShutdownDelay > 0 {
			// Keep serving while load balancers notice that we are no longer ready.
			draining.Store(true)
			log.Info("shutting down", "delay", cfg.ShutdownDelay)
			time.Sleep(cfg.ShutdownDelay)
		}
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()

	log.Info("zunft listening", "addr", cfg.Addr, "baseURL", cfg.BaseURL, "version", version)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// waitForMigrations waits until the database is up to date (migrations applied by a separate
// `zunft migrate`, e.g. a Kubernetes job), at most for wait.
func waitForMigrations(ctx context.Context, pool *pgxpool.Pool, wait time.Duration, log *slog.Logger) error {
	deadline := time.Now().Add(wait)
	for logged := false; ; logged = true {
		pending, err := db.Pending(ctx, pool)
		if err != nil {
			return fmt.Errorf("check migrations: %w", err)
		}
		if !pending {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("the database lacks migrations of this version; run `zunft migrate` (or set ZUNFT_MIGRATE_ON_START=true)")
		}
		if !logged {
			log.Info("waiting for database migrations (ZUNFT_MIGRATE_ON_START=false)", "wait", wait)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Second):
		}
	}
}

func printOpenAPI() error {
	r := chi.NewRouter()
	humaAPI := humachi.New(r, api.Config(version))
	api.Register(humaAPI, api.Services{Version: version})
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(humaAPI.OpenAPI())
}

// newLogger logs to stderr: as JSON for whatever collects the logs, or as text for a terminal
// and inside a sandbox, where the end of the output is shown with the run.
func newLogger(level, format string) *slog.Logger {
	var l slog.Level
	_ = l.UnmarshalText([]byte(level))
	opts := &slog.HandlerOptions{Level: l}
	if format == "text" {
		return slog.New(slog.NewTextHandler(os.Stderr, opts))
	}
	return slog.New(slog.NewJSONHandler(os.Stderr, opts))
}
