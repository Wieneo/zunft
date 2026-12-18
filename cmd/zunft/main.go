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
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"golang.org/x/sync/errgroup"

	"zunft/internal/agents"
	"zunft/internal/api"
	"zunft/internal/architect"
	"zunft/internal/audit"
	"zunft/internal/auth"
	"zunft/internal/briefing"
	"zunft/internal/cases"
	"zunft/internal/catalog"
	"zunft/internal/chat"
	"zunft/internal/codeprint"
	"zunft/internal/coderead"
	"zunft/internal/compactor"
	"zunft/internal/config"
	"zunft/internal/consult"
	"zunft/internal/core"
	"zunft/internal/db"
	"zunft/internal/egress"
	"zunft/internal/engineer"
	"zunft/internal/fetch"
	"zunft/internal/findings"
	"zunft/internal/fixer"
	"zunft/internal/gitauth"
	"zunft/internal/githubapp"
	"zunft/internal/githubapp/githubtest"
	"zunft/internal/gitproxy"
	"zunft/internal/indexer"
	"zunft/internal/jira"
	"zunft/internal/jira/jiratest"
	"zunft/internal/live"
	"zunft/internal/llm"
	"zunft/internal/mcpserver"
	"zunft/internal/memory"
	"zunft/internal/outbox"
	"zunft/internal/pulls"
	"zunft/internal/relations"
	"zunft/internal/repocache"
	"zunft/internal/runner"
	"zunft/internal/runs"
	"zunft/internal/sandbox"
	"zunft/internal/secretbox"
	"zunft/internal/sources"
	"zunft/internal/web"
	"zunft/internal/webui"
	"zunft/internal/worker"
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
	c := core.New(pool, log)
	if err := cfg.RequireMem0(); err != nil {
		return err
	}
	engine := memory.NewMem0Engine(cfg.Mem0URL, cfg.Mem0Token)
	mem := memory.New(pool, engine, cfg.MemoryExpiry, cfg.MemoryMinScore, log)

	reg := prometheus.NewRegistry()
	reg.MustRegister(collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))

	// Inserting jobs only; the worker has its own client that works them.
	queue, err := river.NewClient(riverpgxv5.New(pool), &river.Config{})
	if err != nil {
		return err
	}
	ag := agents.New(pool, runs.Config{
		Backend: cfg.RunBackend, Harness: "opencode", TokenBudget: cfg.RunTokenBudget, QATimeout: cfg.RunQATimeout, QABeforeAck: cfg.QABeforeAck, ArchitectTimeout: cfg.RunArchitectTimeout,
		EngineerTimeout: cfg.RunEngineerTimeout, MaxChangeSetBytes: cfg.ChangeSetMaxMB << 20,
		GitAuthorName: cfg.GitAuthorName, GitAuthorEmail: cfg.GitAuthorEmail,
		AllowLocalRepos: cfg.AllowLocalRepos, Model: cfg.LLMModel, ContextWindow: cfg.RunContextWindow,
		ReasoningEffort:  cfg.RunReasoningEffort,
		ReviewPartTokens: cfg.ReviewPartTokens, ReviewMaxParts: cfg.ReviewMaxParts, ReviewParallel: cfg.ReviewParallel,
		ReviewOCR:         cfg.ReviewOCR,
		ReviewTokenBudget: cfg.ReviewTokenBudget, SummaryTokenBudget: cfg.SummaryTokenBudget, SummaryTimeout: cfg.SummaryTimeout,
		SummaryParallel:  cfg.SummaryParallel,
		AuditTokenBudget: cfg.AuditTokenBudget, AuditTimeout: cfg.AuditTimeout, AuditParallel: cfg.AuditParallel,
		CompactorTokenBudget: cfg.CompactorTokenBudget, CompactorTimeout: cfg.CompactorTimeout, CompactorParallel: cfg.CompactorParallel,
		Roles: cfg.RunRoles,
	}, worker.RunQueue{Client: queue}, log)
	runSvc := ag.Runs
	if cfg.RunBackend != "none" {
		ag.Dependencies.Enable(worker.RunQueue{Client: queue}) // D99
	}
	ag.Dependencies.ApproveEverywhere(cfg.DependencyCommandList()) // D120
	box, err := secretbox.New(cfg.SecretKey)
	if err != nil {
		return err
	}
	if cmd == "dev" && cfg.FakeGitHub && cfg.GitHubWebhookSecret == "" {
		// The fake GitHub signs its webhooks with a secret made up for this run.
		cfg.GitHubWebhookSecret = uuid.NewString()
	}
	app, fakeGitHub, err := githubApp(cfg, cmd)
	if err != nil {
		return err
	}
	// The GitHub App (D33): its ID and server for Settings and the source listings, and the App
	// itself where this process holds its key. Where the App is installed on a source's
	// organisation, Zunft lists through it and the source needs no token (D128); the server has
	// only the ID and shows what the worker listed.
	appID, appURL := cfg.GitHubAppID, cfg.GitHubURL
	if app != nil {
		appID, appURL = app.AppID(), app.Server()
	}
	if app == nil && cfg.GitHubAppID != 0 {
		log.Warn("the GitHub App is configured without its key in this process: no App tokens, sources list with their tokens")
	}
	srcSvc := sources.New(pool, sources.Config{
		Box: box, Queue: worker.RunQueue{Client: queue}, AllowHTTP: cfg.AllowLocalRepos,
		AppID: appID, AppURL: appURL, App: app,
	}, log)
	// Fetching: the App's read-only token where it's installed, else the source's token.
	gitAuth := app.Lookup(func(ctx context.Context, id uuid.UUID) (string, error) {
		r, err := runSvc.Repo(ctx, id)
		return r.Remote, err
	}, gitauth.Lookup(srcSvc.Credential))
	jiraSvc := jira.New(pool, jira.Config{Box: box, Queue: worker.RunQueue{Client: queue}, AllowHTTP: cfg.AllowLocalRepos}, log)
	runSvc.WithJira(jiraSvc)
	cache, err := repoCache(cfg, gitAuth)
	if err != nil {
		return err
	}
	cat := catalog.New(pool)
	links := relations.New(pool, cat, runSvc)
	ag.Audit.WithNeighbours(links.Briefing)
	runSvc.WithReads(links.Reads)
	ag.Indexer.WithKnown(links.Known)
	findingStore := findings.New(pool)
	planner := &compactor.Planner{Compactor: ag.Compactor, Relations: links, Findings: findingStore, Retry: runs.Retry{After: cfg.RunRetryAfter, Times: cfg.RunRetries}, Log: log}
	outboxSvc := outbox.New(pool, ag, worker.RunQueue{Client: queue}, &outbox.GitPusher{Lookup: gitAuth, Cache: cache, GitHub: app}, log)
	casesSvc := cases.New(pool, ag, outboxSvc, findingStore, log)
	if app != nil {
		outboxSvc.WithGitHub(app, cfg.BaseURL, cfg.GitHubPullAuthor == "app")
		// The Engineer drafts each change's pull request title and description from the
		// repository's pull request template, read-only, at run time (D124). Where the App isn't
		// installed on the repository, or it has no template, the run proposes without one.
		ag.Engineer.WithPullTemplates(func(ctx context.Context, r runs.Repo) (string, error) {
			gh, ok := app.Covers(r.Remote)
			if !ok {
				return "", nil
			}
			return app.PullTemplate(ctx, gh)
		})
	}
	pullsSvc := pulls.New(pool, ag, log).WithCache(cache)
	if app != nil {
		// The App's webhook events: checks looked at soon, and a pull request that ends
		// withdrawing the pending posts of its review (D131).
		pullsSvc.WithGitHub(app, worker.RunQueue{Client: queue}, outboxSvc)
	}

	g, ctx := errgroup.WithContext(ctx)
	names := egress.NewStore(pool)
	prints := codeprint.NewStore(pool)
	metrics := llm.NewMetrics(reg)
	store := llm.NewStore(pool, metrics, log)
	// Dependencies for runs (D99), on workers: what fetch sandboxes get, and where the worker
	// keeps their results.
	fetchDeps, fetchEnv, err := dependencies(cfg, cmd)
	if err != nil {
		return err
	}
	// Cluster-internal endpoints: in the server, the model proxy and what runs talk to; in the
	// worker, the git proxy and the fetch sandboxes' and runs' side of dependencies.
	internal := map[string]http.Handler{}
	var consults *consult.Service
	var briefings *briefing.Builder
	var modelEndpoint http.Handler
	var threads *chat.Threads
	chatStore := chat.NewStore(pool)
	// The repositories' code for the chat's tools (D116), read from the worker's clones: here in
	// zunft dev, over the worker's internal port from a server.
	localCode := &coderead.Local{Cache: cache, Repo: func(ctx context.Context, id uuid.UUID) (repocache.Repo, error) {
		r, err := runSvc.Repo(ctx, id)
		return repocache.Repo{ID: r.ID, Remote: r.Remote, DefaultBranch: r.DefaultBranch}, err
	}}
	if cmd == "serve" || cmd == "dev" {
		// The model proxy runs in every server replica; they share one gate in Postgres (D61).
		gate, p, err := modelProxy(cfg, pool, store, metrics, runSvc, log)
		if err != nil {
			return err
		}
		g.Go(func() error { gate.Run(ctx); return nil })
		if cmd == "dev" {
			go checkModels(ctx, cfg, log)
		}
		internal["/llm/"] = http.StripPrefix("/llm", p)
		internal["/run/v1/"] = runSvc.RunnerAPI(ag.Engineer.ChangeRoutes, ag.Dependencies.DependencyRoutes, ag.QA.RunnerRoutes)
		checker := egressChecker(cfg, names, prints, p)
		consults = consult.New(pool, checker, cfg.ConsultDailyLimit)
		tools, err := webTools(cfg, checker, log)
		if err != nil {
			return err
		}
		internal["/run/mcp"] = mcpserver.RunHandler(ag, mem, tools, &mcpserver.Sources{Catalog: cat, Repos: runSvc, Summaries: ag.Indexer, Jira: jiraSvc, Cases: casesSvc}, version, log)

		// The chat (D116): Zunft's tools in reach of the model, for people's harnesses at /v1/.
		briefings = &briefing.Builder{Runs: runSvc, Indexer: ag.Indexer, Engineer: ag.Engineer, Catalog: cat, Findings: findingStore, Memory: mem, Jira: jiraSvc, BaseURL: cfg.BaseURL}
		var code coderead.Reader = localCode
		if cmd == "serve" {
			code = &coderead.Remote{Base: cfg.RunGitURL, Token: coderead.Token(cfg.SecretKey), Client: &http.Client{Timeout: time.Minute}}
		}
		engine := &chat.Engine{Model: p, Log: log, LookupRounds: cfg.ChatLookupRounds}
		knowledge := &chat.Knowledge{
			Memory: mem, Repos: runSvc, Summaries: ag.Indexer, Catalog: cat, Jira: jiraSvc, Briefings: briefings,
			Code: code, Cases: chatStore, BaseURL: cfg.BaseURL,
		}
		modelEndpoint = (&chat.Endpoint{Core: c, Proxy: p, Engine: engine, Knowledge: knowledge, Store: chatStore, Log: log}).Handler()
		// The same loop for the chat in the UI (D117), with no tools but Zunft's.
		threads = &chat.Threads{
			Store: chatStore, Engine: engine, Knowledge: knowledge,
			ContextWindow: cfg.RunContextWindow, ReasoningEffort: cfg.ChatReasoningEffort, Log: log,
		}
	}
	if cmd == "dev" && cfg.FakeJira {
		// A Jira Data Center with a made-up project, to try Jira without one (jiratest).
		internal["/fake-jira/"] = http.StripPrefix("/fake-jira", jiratest.New("", jiratest.Sample()))
		log.Info("fake Jira: project PAY at http://localhost" + cfg.InternalAddr + "/fake-jira, any token")
	}
	if fakeGitHub != nil {
		internal["/fake-github/"] = http.StripPrefix("/fake-github", fakeGitHub)
		log.Info("fake GitHub: organisation example-org at " + fakeGitHub.BaseURL + ", the App installed everywhere")
	}
	if cmd == "work" || cmd == "dev" {
		internal["/git/"] = gitproxy.New(runSvc, gitAuth, log)
		internal["/code/"] = coderead.Handler(localCode, coderead.Token(cfg.SecretKey), log)
		if fetchDeps != nil {
			fs := &fetch.Server{
				Runs: runSvc, Dependencies: ag.Dependencies, Store: fetchDeps.Store, Holder: fetchDeps.Holder, URL: fetchDeps.URL, Env: fetchEnv,
				MaxBytes: cfg.FetchMaxMB << 20, Timeout: cfg.FetchTimeout, Log: log,
			}
			h := fs.Handler()
			internal["/fetch/"], internal["/deps/"] = h, h
		}
	}
	g.Go(func() error { return serveInternal(ctx, cfg.InternalAddr, internal, log) })
	g.Go(func() error { return serveOps(ctx, cfg.OpsAddr, reg, log) })
	if cmd == "serve" || cmd == "dev" {
		svc := api.Services{
			Core: c, Memory: mem, Capacity: llm.NewReports(pool, proxySettings(cfg)), Set: ag, Names: names, Outbox: outboxSvc, Catalog: cat, Relations: links, Planner: planner, Findings: findingStore, Consults: consults, Sources: srcSvc, Jira: jiraSvc, Cases: casesSvc, Chat: chatStore, Threads: threads, Briefings: briefings, ModelEndpoint: modelEndpoint, Version: version, ContextWindow: cfg.RunContextWindow,
			RepoSync:      worker.RunQueue{Client: queue}.EnqueueRepoSync,
			StartFixes:    worker.RunQueue{Client: queue}.EnqueueFixSweep,
			Log:           log,
			GitHubWebhook: &pulls.Receiver{Pool: pool, Secret: cfg.GitHubWebhookSecret, Queue: worker.RunQueue{Client: queue}, Log: log},
		}
		g.Go(func() error { return serve(ctx, cfg, pool, svc, log) })
	}
	if cmd == "work" || cmd == "dev" {
		// Finished Jira issues are read by the internal model through the server's proxy, with
		// the worker's token (derived from ZUNFT_SECRET_KEY).
		var learner *jira.Learner
		if token := llm.WorkerToken(cfg.SecretKey); token != "" {
			learner = &jira.Learner{Jira: jiraSvc, Memory: mem, Complete: llm.HTTPComplete(cfg.ServerURL, token), ReasoningEffort: cfg.RunReasoningEffort}
		}
		backend, err := runBackend(cfg)
		if err != nil {
			return err
		}
		retry := runs.Retry{After: cfg.RunRetryAfter, Times: cfg.RunRetries}
		g.Go(func() error {
			return worker.Run(ctx, pool, worker.Deps{
				Core: c, Memory: mem, LLM: store, Chat: chatStore, Set: ag, Cases: casesSvc, Fetch: fetchDeps, GitAuth: gitAuth, Sources: srcSvc, Jira: jiraSvc, JiraLearner: learner, Outbox: outboxSvc,
				Cache: cache, RepoSyncInterval: cfg.RepoSyncInterval,
				AfterSync: afterSync(runSvc, ag.Engineer, links, prints, cache, log),
				Backend:   backend, RunURL: cfg.RunURL, RunGitURL: cfg.RunGitURL, RunWorkers: cfg.RunWorkers,
				Retry:           retry,
				Summaries:       indexer.SummaryLimits{Refresh: cfg.SummaryRefresh, Retry: retry},
				Audits:          audit.AuditLimits{Refresh: cfg.AuditRefresh, Retry: retry},
				ApplyAudit:      (&audit.Recorder{Audits: ag.Audit, Runs: runSvc, Findings: findingStore, Cache: cache, Log: log}).Record,
				ApplyCatalog:    (&indexer.CatalogRecorder{Summaries: ag.Indexer, Runs: runSvc, Catalog: cat, Links: links, Cache: cache, Log: log}).Record,
				ApplyDesign:     (&architect.Recorder{Designs: ag.Architect, Cache: cache, Log: log}).Record,
				Planner:         planner,
				ApplyCompaction: (&compactor.Recorder{Compactor: ag.Compactor, Runs: runSvc, Findings: findingStore, Cache: cache, Log: log}).Record,
				Pulls:           pullsSvc,
				Fixer: &fixer.Service{
					Architect: ag.Architect, Engineer: ag.Engineer, Relations: links, Idle: llm.NewReports(pool, proxySettings(cfg)).Idle,
					Parallel: cfg.FixParallel, CompactorOn: runSvc.RoleOn(runs.RoleCompactor), Log: log,
				},
				Version: version, Log: log,
			})
		})
	}
	return g.Wait()
}

// afterSync runs after the worker fetched a repository, when the default branch moved since the
// last pass: it keeps the guideline files for briefings and the code fingerprint for the egress
// check. (The catalog and the findings come from agents, D81.) Each head is done once per Zunft
// version, by the worker that fetched it first.
func afterSync(runSvc *runs.Service, eng *engineer.Service, links *relations.Service, prints *codeprint.Store, cache *repocache.Cache, log *slog.Logger) worker.AfterSync {
	// Whether what a pushed commit brings is on its repository's default branch, as the repo cache
	// has it: the commit itself, or its changes after a squash or a rebase.
	onDefault := func(ctx context.Context, l engineer.Landing) bool {
		return repocache.Landed(ctx, cache.Path(l.RepoID), l.DefaultBranch, l.Commit)
	}
	return func(ctx context.Context, r runs.Repo, head string) {
		// After every fetch, whether the default branch moved or not: the changes pushed here as
		// branches that someone merged since (D111). Their tasks waited for that.
		if n, err := eng.SeeMerges(ctx, r.ID, onDefault); err != nil {
			log.Warn("pushed changes: look for merges", "repo", r.Name, "err", err)
		} else if n > 0 {
			log.Info("pushed changes: merged", "repo", r.Name, "changes", n)
		}
		key := head + " " + version
		if mine, err := runSvc.ClaimAnalysis(ctx, r.ID, key); err != nil || !mine {
			return
		}
		done := false
		defer func() {
			if !done { // try again after the next fetch
				_ = runSvc.ResetAnalysis(context.WithoutCancel(ctx), r.ID, key)
			}
		}()
		// The guideline files, for briefings.
		var docs []runs.Doc
		for _, p := range runs.DocFiles {
			if b, err := repocache.ReadFile(ctx, cache.Path(r.ID), head, p, runs.DocLimit); err == nil {
				docs = append(docs, runs.Doc{Path: p, Content: strings.ToValidUTF8(string(b), "")})
			}
		}
		if err := runSvc.StoreDocs(ctx, r.ID, head, docs); err != nil {
			log.Warn("repo docs: store", "repo", r.Name, "err", err)
		}
		// The Go module it is and those it requires: repositories that use others as libraries
		// (D87). Without a go.mod, neither.
		gomod, _ := repocache.ReadFile(ctx, cache.Path(r.ID), head, "go.mod", 1<<20)
		if err := links.RecordGoModule(ctx, r.ID, gomod); err != nil {
			log.Warn("go module: store", "repo", r.Name, "err", err)
		}
		// The Python packages it is and those it requires (D89): pyproject.toml, setup.cfg,
		// setup.py and requirements files, at most 50.
		py := map[string][]byte{}
		if paths, err := repocache.Files(ctx, cache.Path(r.ID), head); err == nil {
			for _, p := range paths {
				if len(py) == 50 {
					break
				}
				if relations.PythonFile(p) {
					if b, err := repocache.ReadFile(ctx, cache.Path(r.ID), head, p, 256<<10); err == nil {
						py[p] = b
					}
				}
			}
		}
		if err := links.RecordPython(ctx, r.ID, py); err != nil {
			log.Warn("python packages: store", "repo", r.Name, "err", err)
		}
		// The fingerprint for the code check of outbound text.
		if built, err := prints.Commit(ctx, r.ID); err == nil && built != head {
			start := time.Now()
			hs, err := codeprint.Build(ctx, cache.Path(r.ID), head)
			if err == nil {
				err = prints.Save(ctx, r.ID, head, hs)
			}
			if err != nil {
				log.Warn("code print: build", "repo", r.Name, "err", err)
			} else {
				log.Info("code print: built", "repo", r.Name, "shingles", len(hs), "took", time.Since(start).Round(time.Millisecond))
			}
		}
		done = true
	}
}

// githubApp is the GitHub App, nil without one. For zunft dev with ZUNFT_FAKE_GITHUB, it's the
// App of a fake GitHub, which is returned too, to be served on the internal port.
func githubApp(cfg config.Config, cmd string) (*githubapp.App, *githubtest.Server, error) {
	if cmd == "dev" && cfg.FakeGitHub {
		base, err := os.UserCacheDir()
		if err != nil {
			return nil, nil, err
		}
		fake, err := githubtest.New(filepath.Join(base, "zunft", "fake-github"))
		if err != nil {
			return nil, nil, err
		}
		fake.BaseURL = "http://localhost" + cfg.InternalAddr + "/fake-github"
		fake.Webhook, fake.Secret = "http://localhost"+cfg.Addr+"/webhooks/github", cfg.GitHubWebhookSecret
		if err := fake.Sample(); err != nil {
			return nil, nil, fmt.Errorf("the fake GitHub's sample repository: %w", err)
		}
		app, err := githubapp.New(githubapp.Config{AppID: fake.AppID, Key: fake.KeyPEM(), Server: fake.BaseURL})
		return app, fake, err
	}
	if cfg.GitHubAppID == 0 {
		return nil, nil, nil
	}
	key := []byte(cfg.GitHubAppKey)
	if cfg.GitHubAppKeyFile != "" {
		var err error
		if key, err = os.ReadFile(cfg.GitHubAppKeyFile); err != nil {
			return nil, nil, fmt.Errorf("ZUNFT_GITHUB_APP_KEY_FILE: %w", err)
		}
	}
	if len(key) == 0 {
		// The server has the App's ID (Settings shows it) but not its key: it can't speak for the
		// App, and the sources list with their tokens. The worker logs this in run().
		return nil, nil, nil
	}
	app, err := githubapp.New(githubapp.Config{AppID: cfg.GitHubAppID, Key: key, Server: cfg.GitHubURL})
	return app, nil, err
}

// repoCache is the worker's clone of each repository, in ZUNFT_REPO_CACHE or the user's cache
// directory. Work that needs a current clone fetches when the last fetch is over a minute old.
func repoCache(cfg config.Config, auth gitauth.Lookup) (*repocache.Cache, error) {
	dir := cfg.RepoCache
	if dir == "" {
		base, err := os.UserCacheDir()
		if err != nil {
			return nil, fmt.Errorf("ZUNFT_REPO_CACHE isn't set, and there's no cache directory: %w", err)
		}
		dir = filepath.Join(base, "zunft", "repos")
	}
	return repocache.New(dir, auth, time.Minute), nil
}

// egressChecker holds the automatic checks for everything that leaves the company: agents' web
// tools and consults. Without Presidio its personal-data check refuses everything.
func egressChecker(cfg config.Config, names *egress.Store, prints *codeprint.Store, proxy *llm.Proxy) *egress.Checker {
	judge := egress.NewJudge(func(ctx context.Context, req []byte) ([]byte, error) {
		return proxy.Complete(ctx, llm.Caller{Kind: "service", Name: "egress-judge", Priority: llm.PriorityReview}, req)
	}, cfg.RunReasoningEffort)
	c := &egress.Checker{Names: names, Code: prints, Judge: judge}
	if cfg.PresidioURL != "" {
		c.PII = &egress.Presidio{URL: cfg.PresidioURL}
	}
	return c
}

// webTools builds the agents' web tools (D66), or none without Presidio.
func webTools(cfg config.Config, checker *egress.Checker, log *slog.Logger) (*mcpserver.WebTools, error) {
	if cfg.PresidioURL == "" {
		log.Warn("agents' web tools are off: set ZUNFT_PRESIDIO_URL; every outbound query passes the personal-data check")
		return nil, nil
	}
	client, err := web.NewClient(web.ClientConfig{Proxy: cfg.EgressProxy})
	if err != nil {
		return nil, err
	}
	// Sourcegraph streams a search for a long time on broad queries. The http client's overall
	// timeout must outlast the search's own context (the context is the real limit and yields a
	// clean timeout error), so this client is slower than the one fetch and web search share.
	sgClient, err := web.NewClient(web.ClientConfig{Proxy: cfg.EgressProxy, Timeout: 90 * time.Second})
	if err != nil {
		return nil, err
	}
	t := &mcpserver.WebTools{
		Checker:  checker,
		Client:   client,
		DocHosts: cfg.WebDocHosts,
		Budget:   cfg.WebBudget,
	}
	switch {
	case cfg.BraveAPIKey != "":
		t.Search = &web.Brave{Key: cfg.BraveAPIKey, Client: client}
	case cfg.SearXNGURL != "":
		t.Search = &web.SearXNG{URL: cfg.SearXNGURL}
	}
	if cfg.SourcegraphURL != "" {
		t.Code = &web.Sourcegraph{URL: cfg.SourcegraphURL, Client: sgClient}
	}
	return t, nil
}

// runBackend is where the worker starts runs.
func runBackend(cfg config.Config) (sandbox.Backend, error) {
	switch cfg.RunBackend {
	case "none":
		return nil, nil // agent runs are off
	case "process":
		exe, err := os.Executable()
		if err != nil {
			return nil, err
		}
		return sandbox.Process{Exe: exe, OpenCode: cfg.RunOpenCode}, nil
	case "kubernetes":
		return sandbox.NewKubernetes(sandbox.KubernetesConfig{
			Namespace: cfg.RunNamespace, Image: cfg.RunImage, ServiceAccount: cfg.RunServiceAccount,
			RuntimeClass: cfg.RunRuntimeClass, ImagePullSecrets: cfg.RunImagePullSecrets,
			CPU: strconv.FormatFloat(cfg.RunCPUs, 'f', -1, 64), Memory: fmt.Sprintf("%dMi", cfg.RunMemoryMB),
			Storage: fmt.Sprintf("%dGi", cfg.RunStorageGB), Probe: cfg.RunIsolationProbe,
		})
	}
	d, err := sandbox.NewDocker(cfg.RunImage, cfg.RunDockerNetwork, cfg.RunMemoryMB<<20, cfg.RunCPUs)
	if d != nil {
		d.Probe = cfg.RunIsolationProbe
		d.FetchNetwork = cfg.FetchDockerNetwork
	}
	return d, err
}

// dependencies configures dependency requests on a worker (D99): where it keeps fetch results,
// its name and address for them, and the settings every fetch's command gets. None on a server,
// or without runs.
func dependencies(cfg config.Config, cmd string) (*worker.FetchDeps, []string, error) {
	if (cmd != "work" && cmd != "dev") || cfg.RunBackend == "none" {
		return nil, nil, nil
	}
	env, err := cfg.FetchEnvList()
	if err != nil {
		return nil, nil, err
	}
	dir := cfg.FetchCache
	if dir == "" {
		repos := cfg.RepoCache
		if repos == "" {
			base, err := os.UserCacheDir()
			if err != nil {
				return nil, nil, fmt.Errorf("ZUNFT_FETCH_CACHE isn't set, and there's no cache directory: %w", err)
			}
			repos = filepath.Join(base, "zunft", "repos")
		}
		dir = filepath.Join(filepath.Dir(repos), "deps")
	}
	holder, err := os.Hostname()
	if err != nil {
		return nil, nil, err
	}
	return &worker.FetchDeps{
		Store:  &fetch.Store{Dir: dir, MaxBytes: cfg.FetchCacheGB << 30},
		Holder: holder, URL: cfg.RunWorkerURL, Image: cfg.RunImage,
		Timeout: cfg.FetchTimeout, Parallel: cfg.FetchParallel,
	}, env, nil
}

// modelAuth recognises Zunft's services and active runs.
func modelAuth(cfg config.Config, runSvc *runs.Service) llm.Authenticate {
	services := llm.ServiceTokens(cfg.LLMMem0Token, llm.WorkerToken(cfg.SecretKey))
	return func(ctx context.Context, token string) (llm.Caller, bool) {
		if c, ok := services(ctx, token); ok {
			return c, true
		}
		run, err := runSvc.ActiveRunForToken(ctx, token)
		if err != nil {
			return llm.Caller{}, false
		}
		return llm.Caller{Kind: "run", Name: run.Role, RunID: run.ID, Priority: rolePriorities[run.Role]}, true
	}
}

// rolePriorities orders each role's model calls: reviews people wait for first, sweeps of whole
// repositories last. A test checks that every role has one.
var rolePriorities = map[string]llm.Priority{
	runs.RoleQA:        llm.PriorityReview,
	runs.RoleEngineer:  llm.PriorityEngineer,
	runs.RoleArchitect: llm.PriorityEngineer,
	runs.RoleCompactor: llm.PriorityEngineer,
	runs.RoleIndexer:   llm.PrioritySweep,
	runs.RoleAuditor:   llm.PrioritySweep,
}

// modelProxy builds the model proxy: this replica's part of the shared gate, with its
// hard-cap schedule, and the HTTP handler.
func modelProxy(cfg config.Config, pool *pgxpool.Pool, store *llm.Store, metrics *llm.Metrics, runSvc *runs.Service, log *slog.Logger) (*llm.SharedGate, *llm.Proxy, error) {
	from, to, err := config.ParseWindow(cfg.Night)
	if err != nil {
		return nil, nil, err
	}
	loc, err := cfg.Location()
	if err != nil {
		return nil, nil, err
	}
	host, _ := os.Hostname()
	schedule := llm.DailySchedule{Day: cfg.LLMMaxConcurrent, Night: cfg.LLMMaxConcurrentNight, From: from, To: to, Loc: loc}
	gate := llm.NewSharedGate(pool, fmt.Sprintf("%s-%d", host, os.Getpid()), cfg.LLMStartConcurrent, schedule, metrics, log)
	proxy, err := llm.NewProxy(llm.ProxyConfig{
		Upstream: cfg.LLMURL, APIKey: cfg.LLMAPIKey, Model: cfg.LLMModel, EmbeddingModel: cfg.LLMEmbeddingModel,
		EmbeddingUpstream: cfg.LLMEmbeddingURL, EmbeddingAPIKey: cfg.LLMEmbeddingKey,
		FakeScript: cfg.LLMFakeScript, TargetTTFT: cfg.LLMTargetTTFT, TargetRate: cfg.LLMTargetTokensPerSecond,
	}, gate, modelAuth(cfg, runSvc), store, log)
	if err != nil {
		return nil, nil, err
	}
	proxy.WithRuns(runSvc)
	if cfg.LLMURL == "" {
		log.Warn("no model configured (ZUNFT_LLM_URL): the model proxy refuses calls, so memory can't be added")
	}
	return gate, proxy, nil
}

// checkModels tells a developer at the start when the model endpoint can't be reached or
// lacks a model, rather than through runs that fail. Only in zunft dev: in a cluster, a
// gateway may serve models it doesn't list.
func checkModels(ctx context.Context, cfg config.Config, log *slog.Logger) {
	if cfg.LLMURL == "" || cfg.LLMURL == "fake" {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	host := llm.UpstreamHost(cfg.LLMURL)
	var missing []string
	chatWants := []string{cfg.LLMModel}
	if cfg.LLMEmbeddingURL == "" {
		chatWants = append(chatWants, cfg.LLMEmbeddingModel)
	}
	missing, err := llm.MissingModels(ctx, cfg.LLMURL, cfg.LLMAPIKey, chatWants...)
	if cfg.LLMEmbeddingURL != "" {
		// The embedding model lives on its own endpoint; the chat one wouldn't list it (and
		// ZUNFT_LLM_EMBEDDING_MODEL may be a model the chat provider doesn't serve at all).
		embKey := cfg.LLMEmbeddingKey
		if embKey == "" {
			embKey = cfg.LLMAPIKey
		}
		m, err2 := llm.MissingModels(ctx, cfg.LLMEmbeddingURL, embKey, cfg.LLMEmbeddingModel)
		if err == nil && err2 != nil {
			err = err2
		} else if err2 == nil {
			missing = append(missing, m...)
		}
	}
	switch {
	case errors.Is(err, context.Canceled):
	case err != nil:
		log.Warn("a model endpoint doesn't answer: check ZUNFT_LLM_URL, ZUNFT_LLM_EMBEDDING_URL, the API keys and that it's reachable from here", "host", host, "err", err)
	case len(missing) > 0:
		log.Warn("a model endpoint doesn't list these models: pull them there, or fix ZUNFT_LLM_MODEL or ZUNFT_LLM_EMBEDDING_MODEL", "host", host, "missing", strings.Join(missing, ", "))
	default:
		log.Info("model endpoint ready", "host", host, "model", cfg.LLMModel, "embedding", cfg.LLMEmbeddingModel)
	}
}

func proxySettings(cfg config.Config) llm.Settings {
	model := cfg.LLMModel
	if cfg.LLMURL == "fake" && model == "" {
		model = "fake"
	}
	return llm.Settings{
		Upstream: llm.UpstreamHost(cfg.LLMURL), Model: model, EmbeddingModel: cfg.LLMEmbeddingModel,
		StartLimit: cfg.LLMStartConcurrent, HardCapDay: cfg.LLMMaxConcurrent, HardCapNight: cfg.LLMMaxConcurrentNight,
		Night: cfg.Night, TimeZone: cfg.TimeZoneName(),
		TargetTTFTSeconds: cfg.LLMTargetTTFT.Seconds(), TargetTokensPerSecond: cfg.LLMTargetTokensPerSecond,
	}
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
