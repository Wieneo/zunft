package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"golang.org/x/sync/errgroup"

	"zunft/internal/agents"
	"zunft/internal/api"
	"zunft/internal/architect"
	"zunft/internal/audit"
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
	"zunft/internal/llm"
	"zunft/internal/mcpserver"
	"zunft/internal/memory"
	"zunft/internal/outbox"
	"zunft/internal/pulls"
	"zunft/internal/qa"
	"zunft/internal/relations"
	"zunft/internal/repocache"
	"zunft/internal/runs"
	"zunft/internal/sandbox"
	"zunft/internal/secretbox"
	"zunft/internal/sources"
	"zunft/internal/web"
	"zunft/internal/worker"
)

// zunft is what a Zunft process is made of: every service, put together once (build) before the
// process serves, works, or both.
type zunft struct {
	cmd  string
	cfg  config.Config
	log  *slog.Logger
	pool *pgxpool.Pool
	reg  *prometheus.Registry
	// jobs inserts background jobs; the worker has its own client that works them.
	jobs worker.RunQueue

	core     *core.Core
	mem      *memory.Service
	ag       agents.Set
	sources  *sources.Service
	jira     *jira.Service
	cat      *catalog.Catalog
	links    *relations.Service
	findings *findings.Store
	planner  *compactor.Planner
	outbox   *outbox.Service
	cases    *cases.Service
	pulls    *pulls.Service
	// The fake GitHub of zunft dev, nil elsewhere.
	fakeGitHub *githubtest.Server
	gitAuth    gitauth.Lookup
	cache      *repocache.Cache
	names      *egress.Store
	prints     *codeprint.Store
	metrics    *llm.Metrics
	store      *llm.Store
	chatStore  *chat.Store
	localCode  *coderead.Local
	// Dependencies for runs (D99), on workers: what fetch sandboxes get, and where the worker
	// keeps their results.
	fetchDeps *worker.FetchDeps
	fetchEnv  []string
}

// agentsConfig is the settings of the runs core and of each agent, from the configuration.
func agentsConfig(cfg config.Config) agents.Config {
	return agents.Config{
		Runs: runs.Config{
			Backend: cfg.RunBackend, Harness: "opencode", TokenBudget: cfg.RunTokenBudget,
			GitAuthorName: cfg.GitAuthorName, GitAuthorEmail: cfg.GitAuthorEmail, AllowLocalRepos: cfg.AllowLocalRepos,
			Model: cfg.LLMModel, ContextWindow: cfg.RunContextWindow, ReasoningEffort: cfg.RunReasoningEffort, Roles: cfg.RunRoles,
		},
		Indexer:   indexer.Config{TokenBudget: cfg.SummaryTokenBudget, Timeout: cfg.SummaryTimeout, Parallel: cfg.SummaryParallel},
		Audit:     audit.Config{TokenBudget: cfg.AuditTokenBudget, Timeout: cfg.AuditTimeout, Parallel: cfg.AuditParallel},
		Compactor: compactor.Config{TokenBudget: cfg.CompactorTokenBudget, Timeout: cfg.CompactorTimeout, Parallel: cfg.CompactorParallel},
		Architect: architect.Config{Timeout: cfg.RunArchitectTimeout},
		Engineer:  engineer.Config{Timeout: cfg.RunEngineerTimeout, QABeforeAck: cfg.QABeforeAck, MaxChangeSetBytes: cfg.ChangeSetMaxMB << 20},
		QA: qa.Config{
			Timeout: cfg.RunQATimeout, OpenCodeReview: cfg.ReviewOCR,
			PartTokens: cfg.ReviewPartTokens, MaxParts: cfg.ReviewMaxParts, Parallel: cfg.ReviewParallel, SplitTokenBudget: cfg.ReviewTokenBudget,
		},
	}
}

// build puts the services together, each on the ones it needs. Nothing runs yet.
func build(cmd string, cfg config.Config, pool *pgxpool.Pool, log *slog.Logger) (*zunft, error) {
	c := core.New(pool, log)
	if err := cfg.RequireMem0(); err != nil {
		return nil, err
	}
	engine := memory.NewMem0Engine(cfg.Mem0URL, cfg.Mem0Token)
	mem := memory.New(pool, engine, cfg.MemoryExpiry, cfg.MemoryMinScore, log)

	reg := prometheus.NewRegistry()
	reg.MustRegister(collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))

	// Inserting jobs only; the worker has its own client that works them.
	queue, err := river.NewClient(riverpgxv5.New(pool), &river.Config{})
	if err != nil {
		return nil, err
	}
	jobs := worker.RunQueue{Client: queue}
	ag := agents.New(pool, agentsConfig(cfg), jobs, log)
	runSvc := ag.Runs
	if cfg.RunBackend != "none" {
		ag.Dependencies.Enable(jobs) // D99
	}
	ag.Dependencies.ApproveEverywhere(cfg.DependencyCommandList()) // D120
	box, err := secretbox.New(cfg.SecretKey)
	if err != nil {
		return nil, err
	}
	if cmd == "dev" && cfg.FakeGitHub && cfg.GitHubWebhookSecret == "" {
		// The fake GitHub signs its webhooks with a secret made up for this run.
		cfg.GitHubWebhookSecret = uuid.NewString()
	}
	app, fakeGitHub, err := githubApp(cfg, cmd)
	if err != nil {
		return nil, err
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
		Box: box, Queue: jobs, AllowHTTP: cfg.AllowLocalRepos,
		AppID: appID, AppURL: appURL, App: app,
	}, log)
	// Fetching: the App's read-only token where it's installed, else the source's token.
	gitAuth := app.Lookup(func(ctx context.Context, id uuid.UUID) (string, error) {
		r, err := runSvc.Repo(ctx, id)
		return r.Remote, err
	}, gitauth.Lookup(srcSvc.Credential))
	jiraSvc := jira.New(pool, jira.Config{Box: box, Queue: jobs, AllowHTTP: cfg.AllowLocalRepos}, log)
	runSvc.WithJira(jiraSvc)
	cache, err := repoCache(cfg, gitAuth)
	if err != nil {
		return nil, err
	}
	cat := catalog.New(pool)
	links := relations.New(pool, cat, runSvc)
	ag.Audit.WithNeighbours(links.Briefing)
	runSvc.WithReads(links.Reads)
	// A run reads its case's sibling changes at their heads (D143, D144): a sibling change
	// isn't pushed before an ack, so its head is served to the run as a bundle.
	runSvc.WithCaseChangeRefs(ag.Engineer.CaseChangeRefs)
	ag.Indexer.WithKnown(links.Known)
	findingStore := findings.New(pool)
	planner := &compactor.Planner{Compactor: ag.Compactor, Relations: links, Findings: findingStore, Retry: runs.Retry{After: cfg.RunRetryAfter, Times: cfg.RunRetries}, Log: log}
	outboxSvc := outbox.New(pool, ag, jobs, &outbox.GitPusher{Lookup: gitAuth, Cache: cache, GitHub: app}, log)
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
		pullsSvc.WithGitHub(app, jobs, outboxSvc)
	}

	names := egress.NewStore(pool)
	prints := codeprint.NewStore(pool)
	metrics := llm.NewMetrics(reg)
	store := llm.NewStore(pool, metrics, log)
	// Dependencies for runs (D99), on workers: what fetch sandboxes get, and where the worker
	// keeps their results.
	fetchDeps, fetchEnv, err := dependencies(cfg, cmd)
	if err != nil {
		return nil, err
	}
	chatStore := chat.NewStore(pool)
	// The repositories' code for the chat's tools (D116), read from the worker's clones: here in
	// zunft dev, over the worker's internal port from a server.
	localCode := &coderead.Local{Cache: cache, Repo: func(ctx context.Context, id uuid.UUID) (repocache.Repo, error) {
		r, err := runSvc.Repo(ctx, id)
		return repocache.Repo{ID: r.ID, Remote: r.Remote, DefaultBranch: r.DefaultBranch}, err
	}}
	return &zunft{
		cmd: cmd, cfg: cfg, log: log, pool: pool, reg: reg, jobs: jobs,
		core: c, mem: mem, ag: ag, sources: srcSvc, jira: jiraSvc, cat: cat, links: links, findings: findingStore, planner: planner,
		outbox: outboxSvc, cases: casesSvc, pulls: pullsSvc, fakeGitHub: fakeGitHub, gitAuth: gitAuth, cache: cache,
		names: names, prints: prints, metrics: metrics, store: store, chatStore: chatStore, localCode: localCode,
		fetchDeps: fetchDeps, fetchEnv: fetchEnv,
	}, nil
}

func (z *zunft) serves() bool { return z.cmd == "serve" || z.cmd == "dev" }
func (z *zunft) works() bool  { return z.cmd == "work" || z.cmd == "dev" }

// run serves, works, or both, as the command says, until ctx ends or one of them fails.
func (z *zunft) run(ctx context.Context) error {
	cfg, log := z.cfg, z.log
	g, ctx := errgroup.WithContext(ctx)
	// Cluster-internal endpoints: in the server, the model proxy and what runs talk to; in the
	// worker, the git proxy and the fetch sandboxes' and runs' side of dependencies.
	internal := map[string]http.Handler{}
	var f *front
	if z.serves() {
		var err error
		if f, err = z.front(ctx, g, internal); err != nil {
			return err
		}
	}
	if z.cmd == "dev" && cfg.FakeJira {
		// A Jira Data Center with a made-up project, to try Jira without one (jiratest).
		internal["/fake-jira/"] = http.StripPrefix("/fake-jira", jiratest.New("", jiratest.Sample()))
		log.Info("fake Jira: project PAY at http://localhost" + cfg.InternalAddr + "/fake-jira, any token")
	}
	if z.fakeGitHub != nil {
		internal["/fake-github/"] = http.StripPrefix("/fake-github", z.fakeGitHub)
		log.Info("fake GitHub: organisation example-org at " + z.fakeGitHub.BaseURL + ", the App installed everywhere")
	}
	if z.works() {
		z.workerEndpoints(internal)
	}
	g.Go(func() error { return serveInternal(ctx, cfg.InternalAddr, internal, log) })
	g.Go(func() error { return serveOps(ctx, cfg.OpsAddr, z.reg, log) })
	if z.serves() {
		svc := z.apiServices(f)
		g.Go(func() error { return serve(ctx, cfg, z.pool, svc, log) })
	}
	if z.works() {
		deps, err := z.workerDeps()
		if err != nil {
			return err
		}
		g.Go(func() error { return worker.Run(ctx, z.pool, deps) })
	}
	return g.Wait()
}

// front is what a server has on top of the services: what stands on the model proxy, which
// only servers run.
type front struct {
	consults      *consult.Service
	briefings     *briefing.Builder
	modelEndpoint http.Handler
	threads       *chat.Threads
}

// front starts the model proxy's gate, puts the server's internal endpoints in place (the model
// proxy, what runs talk to, the MCP server for runs), and builds the chat on them.
func (z *zunft) front(ctx context.Context, g *errgroup.Group, internal map[string]http.Handler) (*front, error) {
	cfg, log := z.cfg, z.log
	f := &front{}
	// The model proxy runs in every server replica; they share one gate in Postgres (D61).
	gate, p, err := modelProxy(cfg, z.pool, z.store, z.metrics, z.ag.Runs, log)
	if err != nil {
		return nil, err
	}
	g.Go(func() error { gate.Run(ctx); return nil })
	if z.cmd == "dev" {
		go checkModels(ctx, cfg, log)
	}
	internal["/llm/"] = http.StripPrefix("/llm", p)
	internal["/run/v1/"] = z.ag.Runs.RunnerAPI(z.ag.Engineer.ChangeRoutes, z.ag.Dependencies.DependencyRoutes, z.ag.QA.RunnerRoutes)
	checker := egressChecker(cfg, z.names, z.prints, p)
	f.consults = consult.New(z.pool, checker, cfg.ConsultDailyLimit)
	tools, err := webTools(cfg, checker, log)
	if err != nil {
		return nil, err
	}
	internal["/run/mcp"] = mcpserver.RunHandler(z.ag, z.mem, tools, &mcpserver.Sources{Catalog: z.cat, Repos: z.ag.Runs, Summaries: z.ag.Indexer, Jira: z.jira, Cases: z.cases}, version, log)

	// The chat (D116): Zunft's tools in reach of the model, for people's harnesses at /v1/.
	f.briefings = &briefing.Builder{Runs: z.ag.Runs, Indexer: z.ag.Indexer, Engineer: z.ag.Engineer, Catalog: z.cat, Findings: z.findings, Memory: z.mem, Jira: z.jira, BaseURL: cfg.BaseURL}
	var code coderead.Reader = z.localCode
	if z.cmd == "serve" {
		code = &coderead.Remote{Base: cfg.RunGitURL, Token: coderead.Token(cfg.SecretKey), Client: &http.Client{Timeout: time.Minute}}
	}
	engine := &chat.Engine{Model: p, Log: log, LookupRounds: cfg.ChatLookupRounds}
	knowledge := &chat.Knowledge{
		Memory: z.mem, Repos: z.ag.Runs, Summaries: z.ag.Indexer, Catalog: z.cat, Jira: z.jira, Briefings: f.briefings,
		Code: code, Cases: z.chatStore, BaseURL: cfg.BaseURL,
	}
	f.modelEndpoint = (&chat.Endpoint{Core: z.core, Proxy: p, Engine: engine, Knowledge: knowledge, Store: z.chatStore, Log: log}).Handler()
	// The same loop for the chat in the UI (D117), with no tools but Zunft's.
	f.threads = &chat.Threads{
		Store: z.chatStore, Engine: engine, Knowledge: knowledge,
		ContextWindow: cfg.RunContextWindow, ReasoningEffort: cfg.ChatReasoningEffort, Log: log,
	}
	return f, nil
}

// workerEndpoints puts the worker's internal endpoints in place: the git proxy, the code reads
// for the chat's tools, and the fetch sandboxes' and runs' side of dependencies.
func (z *zunft) workerEndpoints(internal map[string]http.Handler) {
	cfg, log := z.cfg, z.log
	internal["/git/"] = gitproxy.New(z.ag.Runs, z.gitAuth, log)
	internal["/code/"] = coderead.Handler(z.localCode, coderead.Token(cfg.SecretKey), log)
	if z.fetchDeps != nil {
		fs := &fetch.Server{
			Runs: z.ag.Runs, Dependencies: z.ag.Dependencies, Store: z.fetchDeps.Store, Holder: z.fetchDeps.Holder, URL: z.fetchDeps.URL, Env: z.fetchEnv,
			MaxBytes: cfg.FetchMaxMB << 20, Timeout: cfg.FetchTimeout, Log: log,
		}
		h := fs.Handler()
		internal["/fetch/"], internal["/deps/"] = h, h
	}
}

// apiServices is what the API's handlers call.
func (z *zunft) apiServices(f *front) api.Services {
	cfg, log := z.cfg, z.log
	return api.Services{
		Core: z.core, Memory: z.mem, Capacity: llm.NewReports(z.pool, proxySettings(cfg)), Set: z.ag, Names: z.names, Outbox: z.outbox, Catalog: z.cat, Relations: z.links, Planner: z.planner, Findings: z.findings, Consults: f.consults, Sources: z.sources, Jira: z.jira, Cases: z.cases, Chat: z.chatStore, Threads: f.threads, Briefings: f.briefings, ModelEndpoint: f.modelEndpoint, Version: version, ContextWindow: cfg.RunContextWindow,
		RepoSync:      z.jobs.EnqueueRepoSync,
		StartFixes:    z.jobs.EnqueueFixSweep,
		Log:           log,
		GitHubWebhook: &pulls.Receiver{Pool: z.pool, Secret: cfg.GitHubWebhookSecret, Queue: z.jobs, Log: log},
	}
}

// workerComplete is the worker's own model calls: through the server's proxy, with the worker's
// token (derived from ZUNFT_SECRET_KEY), like the Jira learner's. Nil: no token, no calls.
func workerComplete(cfg config.Config) func(ctx context.Context, request []byte) ([]byte, error) {
	if token := llm.WorkerToken(cfg.SecretKey); token != "" {
		return llm.HTTPComplete(cfg.ServerURL, token)
	}
	return nil
}

// workerDeps is what the worker's jobs call.
func (z *zunft) workerDeps() (worker.Deps, error) {
	cfg, log := z.cfg, z.log
	// Finished Jira issues are read by the internal model through the server's proxy, with
	// the worker's token (derived from ZUNFT_SECRET_KEY).
	var learner *jira.Learner
	if token := llm.WorkerToken(cfg.SecretKey); token != "" {
		learner = &jira.Learner{Jira: z.jira, Memory: z.mem, Complete: llm.HTTPComplete(cfg.ServerURL, token), ReasoningEffort: cfg.RunReasoningEffort}
	}
	backend, err := runBackend(cfg)
	if err != nil {
		return worker.Deps{}, err
	}
	retry := runs.Retry{After: cfg.RunRetryAfter, Times: cfg.RunRetries}
	return worker.Deps{
		Core: z.core, Memory: z.mem, LLM: z.store, Chat: z.chatStore, Set: z.ag, Cases: z.cases, Fetch: z.fetchDeps, GitAuth: z.gitAuth, Sources: z.sources, Jira: z.jira, JiraLearner: learner, Outbox: z.outbox,
		Cache: z.cache, RepoSyncInterval: cfg.RepoSyncInterval,
		AfterSync: (&worker.Synced{Runs: z.ag.Runs, Engineer: z.ag.Engineer, Links: z.links, Prints: z.prints, Cache: z.cache, Version: version, Log: log}).After,
		Backend:   backend, RunURL: cfg.RunURL, RunGitURL: cfg.RunGitURL, RunWorkers: cfg.RunWorkers,
		Retry: retry,
		// The worker's own model calls (the digest's closing paragraph, D142) go through the
		// same proxy as everyone's, with the worker's token; nil without it.
		Complete: workerComplete(cfg), ReasoningEffort: cfg.RunReasoningEffort,
		Summaries:       indexer.SummaryLimits{Refresh: cfg.SummaryRefresh, Retry: retry},
		Audits:          audit.AuditLimits{Refresh: cfg.AuditRefresh, Retry: retry},
		ApplyAudit:      (&audit.Recorder{Audits: z.ag.Audit, Runs: z.ag.Runs, Findings: z.findings, Cache: z.cache, Log: log}).Record,
		ApplyCatalog:    (&indexer.CatalogRecorder{Summaries: z.ag.Indexer, Runs: z.ag.Runs, Catalog: z.cat, Links: z.links, Cache: z.cache, Log: log}).Record,
		ApplyDesign:     (&architect.Recorder{Designs: z.ag.Architect, Cache: z.cache, Log: log}).Record,
		Planner:         z.planner,
		ApplyCompaction: (&compactor.Recorder{Compactor: z.ag.Compactor, Runs: z.ag.Runs, Findings: z.findings, Cache: z.cache, Log: log}).Record,
		Pulls:           z.pulls,
		Fixer: &fixer.Service{
			Architect: z.ag.Architect, Engineer: z.ag.Engineer, Relations: z.links, Idle: llm.NewReports(z.pool, proxySettings(cfg)).Idle,
			Parallel: cfg.FixParallel, CompactorOn: z.ag.Runs.RoleOn(runs.RoleCompactor), Log: log,
		},
		Version: version, Log: log,
	}, nil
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
