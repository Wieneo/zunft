// Package config loads runtime configuration from ZUNFT_* environment variables. Every
// variable can also be read from a file: ZUNFT_X_FILE=/path sets ZUNFT_X to the file's
// content (for Docker and Kubernetes secrets).
package config

import (
	"cmp"
	"errors"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/caarlos0/env/v11"
)

type Config struct {
	// Listen address of the HTTP server (`serve` and `dev`).
	Addr string `env:"ADDR" envDefault:":8070"`
	// Listen address for what runs and Mem0 talk to, never routed through the ingress: the
	// model proxy, MCP for runs and the runner API (server), the git and module proxy (worker).
	InternalAddr string `env:"INTERNAL_ADDR" envDefault:":8071"`
	// Listen address for Prometheus metrics and Go's profiler, for operators. Runs can't
	// reach it.
	OpsAddr string `env:"OPS_ADDR" envDefault:":9070"`
	// Public base URL, used for the OIDC redirect and links.
	BaseURL     string `env:"BASE_URL" envDefault:"http://localhost:8070"`
	DatabaseURL string `env:"DATABASE_URL" envDefault:"postgres://zunft:zunft@localhost:5442/zunft?sslmode=disable"`

	// Secure flag for the session cookie. Defaults to true when BaseURL is https.
	CookieSecure *bool         `env:"COOKIE_SECURE"`
	SessionTTL   time.Duration `env:"SESSION_TTL" envDefault:"168h"`
	SessionIdle  time.Duration `env:"SESSION_IDLE_TIMEOUT" envDefault:"24h"`

	// Single sign-on. Zunft has no local passwords: in development Keycloak runs in Compose.
	OIDCIssuer       string   `env:"OIDC_ISSUER"`
	OIDCClientID     string   `env:"OIDC_CLIENT_ID"`
	OIDCClientSecret string   `env:"OIDC_CLIENT_SECRET"`
	OIDCScopes       []string `env:"OIDC_SCOPES" envDefault:"openid,profile,email"`
	OIDCGroupsClaim  string   `env:"OIDC_GROUPS_CLAIM" envDefault:"groups"`

	// Zunft's Mem0 service (mem0/ in this repo), the memory engine, and the token Zunft
	// sends to it.
	Mem0URL   string `env:"MEM0_URL" envDefault:"http://localhost:8072"`
	Mem0Token string `env:"MEM0_TOKEN"`
	// Confirmed shared memory expires after this long unless someone confirms it again.
	MemoryExpiry time.Duration `env:"MEMORY_EXPIRY" envDefault:"4320h"`
	// The engine score a search hit needs to be relevant: hits below it are dropped, so a
	// query that matches nothing doesn't suggest unrelated facts (D132). Calibrated with
	// internal/memory/mem0_live_test.go against the real engine.
	MemoryMinScore float64 `env:"MEMORY_MIN_SCORE" envDefault:"0.4"`

	// The model: an OpenAI-compatible endpoint such as a LiteLLM gateway (base URL ending
	// in /v1), or "fake" for the scripted fake model. Empty: no model; the proxy refuses calls.
	LLMURL            string `env:"LLM_URL"`
	LLMAPIKey         string `env:"LLM_API_KEY"`
	LLMModel          string `env:"LLM_MODEL"`
	LLMEmbeddingModel string `env:"LLM_EMBEDDING_MODEL"`
	// Embeddings go to a second endpoint when the provider of LLM_URL serves no embedding
	// model: an OpenAI-compatible base URL, with its own key when it differs from Zunft's.
	// Empty: embeddings use LLM_URL too (and LLM_API_KEY).
	LLMEmbeddingURL string `env:"LLM_EMBEDDING_URL"`
	LLMEmbeddingKey string `env:"LLM_EMBEDDING_API_KEY"`
	// The token Mem0 uses to call the model proxy (MEM0_LLM_API_KEY on Mem0's side).
	LLMMem0Token string `env:"LLM_MEM0_TOKEN"`
	// Scripted replies for the fake model (JSON, see internal/llm/fake.go). Optional.
	LLMFakeScript string `env:"LLM_FAKE_SCRIPT"`

	// Model calls at once: the adaptive limit starts at LLMStartConcurrent and never goes
	// above the hard cap, which is higher at night (Night, in TimeZone).
	LLMStartConcurrent    int    `env:"LLM_START_CONCURRENT" envDefault:"2"`
	LLMMaxConcurrent      int    `env:"LLM_MAX_CONCURRENT" envDefault:"4"`
	LLMMaxConcurrentNight int    `env:"LLM_MAX_CONCURRENT_NIGHT" envDefault:"8"`
	Night                 string `env:"NIGHT" envDefault:"22:00-06:00"`
	// IANA time zone for working hours and night, e.g. Europe/Berlin. Empty: the system's.
	TimeZone string `env:"TIMEZONE"`
	// A call counts as slow, and halves the limit, when its first token takes longer than
	// LLMTargetTTFT or its output comes slower than LLMTargetTokensPerSecond.
	LLMTargetTTFT            time.Duration `env:"LLM_TARGET_TTFT" envDefault:"10s"`
	LLMTargetTokensPerSecond float64       `env:"LLM_TARGET_TOKENS_PER_SECOND" envDefault:"15"`

	// Agent runs: where they execute (kubernetes: a Job per run in its own namespace; docker: a
	// container per run without internet; process: the runner on this machine, only for working
	// on the runner; none: runs are off), their token budget and time limits. The harness is
	// OpenCode.
	RunBackend     string        `env:"RUN_BACKEND" envDefault:"docker"`
	RunTokenBudget int           `env:"RUN_TOKEN_BUDGET" envDefault:"2000000"`
	RunQATimeout   time.Duration `env:"RUN_QA_TIMEOUT" envDefault:"60m"`
	// QA reviews each of Zunft's own checked change sets before it waits for the ack (D102).
	QABeforeAck bool `env:"QA_BEFORE_ACK" envDefault:"true"`
	// The Architect's time limit (D103).
	RunArchitectTimeout time.Duration `env:"RUN_ARCHITECT_TIMEOUT" envDefault:"45m"`
	RunEngineerTimeout  time.Duration `env:"RUN_ENGINEER_TIMEOUT" envDefault:"90m"`
	// How many runs one worker runs at once.
	RunWorkers int `env:"RUN_WORKERS" envDefault:"4"`
	// The agents whose runs may start, comma-separated (qa, engineer, indexer, auditor,
	// compactor); empty: all. The others' sweeps start nothing and asking for one is refused.
	RunRoles []string `env:"RUN_ROLES" envSeparator:","`
	// Failed runs (D86): how long after one ended Zunft starts it again on its own, and how many
	// times in a row before it waits for a new commit or a person. 0 retries: never on its own.
	RunRetryAfter time.Duration `env:"RUN_RETRY_AFTER" envDefault:"1h"`
	RunRetries    int           `env:"RUN_RETRIES" envDefault:"3"`
	// Large reviews (work-organizer.md): the most diff in tokens one run reviews (0: a quarter of
	// RunContextWindow), the most parts, how many parts run at once, and the tokens all of a
	// review's runs may use together.
	ReviewPartTokens  int `env:"REVIEW_PART_TOKENS" envDefault:"0"`
	ReviewMaxParts    int `env:"REVIEW_MAX_PARTS" envDefault:"10"`
	ReviewParallel    int `env:"REVIEW_PARALLEL" envDefault:"3"`
	ReviewTokenBudget int `env:"REVIEW_TOKEN_BUDGET" envDefault:"10000000"`
	// OpenCodeReview (D134): run alibaba/open-code-review in native mode beside QA's review of a
	// pull request, and merge its findings into QA's review before it is posted. Needs the ocr
	// CLI and config/ocr in the run image.
	ReviewOCR bool `env:"REVIEW_OCR" envDefault:"false"`
	// Repository summaries (D77): how many Indexer runs at once, how often a repository whose
	// default branch moves is summarised again, and each run's token budget and time limit.
	SummaryParallel    int           `env:"SUMMARY_PARALLEL" envDefault:"2"`
	SummaryRefresh     time.Duration `env:"SUMMARY_REFRESH" envDefault:"24h"`
	SummaryTokenBudget int           `env:"SUMMARY_TOKEN_BUDGET" envDefault:"0"` // 0: RunTokenBudget
	SummaryTimeout     time.Duration `env:"SUMMARY_TIMEOUT" envDefault:"30m"`
	// Audits (D81): Auditor runs that find what's wrong in each repository.
	AuditParallel    int           `env:"AUDIT_PARALLEL" envDefault:"1"`
	AuditRefresh     time.Duration `env:"AUDIT_REFRESH" envDefault:"168h"`
	AuditTokenBudget int           `env:"AUDIT_TOKEN_BUDGET" envDefault:"0"` // 0: RunTokenBudget
	AuditTimeout     time.Duration `env:"AUDIT_TIMEOUT" envDefault:"45m"`
	// The Compactor (D90): runs that check open findings against the repositories related to
	// theirs, how many at once, and each run's token budget and time limit.
	CompactorParallel    int           `env:"COMPACTOR_PARALLEL" envDefault:"1"`
	CompactorTokenBudget int           `env:"COMPACTOR_TOKEN_BUDGET" envDefault:"0"` // 0: RunTokenBudget
	CompactorTimeout     time.Duration `env:"COMPACTOR_TIMEOUT" envDefault:"45m"`
	// Automatic fixes (D95): how many Engineer runs on open findings nobody took on may run at
	// once. They start only when the model has room (nothing waits, a slot is free); 0: none.
	FixParallel int `env:"FIX_PARALLEL" envDefault:"1"`
	// The largest git bundle an Engineer run may upload, in MB.
	ChangeSetMaxMB int64 `env:"CHANGE_SET_MAX_MB" envDefault:"10"`
	// Author and committer of the commits runs make; in production, the GitHub App's bot.
	GitAuthorName  string `env:"GIT_AUTHOR_NAME" envDefault:"Zunft"`
	GitAuthorEmail string `env:"GIT_AUTHOR_EMAIL" envDefault:"zunft@localhost"`
	// How runs reach Zunft's internal ports: the server's (model proxy, MCP, runner API) and
	// the worker's (git proxy). Empty RunGitURL: the same as RunURL.
	RunURL string `env:"RUN_URL" envDefault:"http://localhost:8071"`
	// The server's internal address as the worker reaches it: the worker's own model calls (reading
	// finished Jira issues) go through the server's model proxy.
	ServerURL string `env:"SERVER_URL" envDefault:"http://localhost:8071"`
	RunGitURL string `env:"RUN_GIT_URL"`
	// This worker's own internal address as sandboxes reach it: fetch sandboxes send their result
	// there, and runs download it from there (D99). In Kubernetes, the pod's address. Empty:
	// RunGitURL, right where there's one worker.
	RunWorkerURL string `env:"RUN_WORKER_URL"`
	// What the runner tells the harness about the model.
	RunContextWindow   int    `env:"RUN_CONTEXT_WINDOW" envDefault:"120000"`
	RunReasoningEffort string `env:"RUN_REASONING_EFFORT"`
	// ChatReasoningEffort goes with the chat's model calls (D117); empty sends none, so the model
	// thinks as it does by default, and the person sees its thinking.
	ChatReasoningEffort string `env:"CHAT_REASONING_EFFORT"`
	// ChatLookupRounds is how many times in one answer the model may call Zunft's tools before it
	// has to answer with what it found (D116).
	ChatLookupRounds int `env:"CHAT_LOOKUP_ROUNDS" envDefault:"25"`
	// The opencode binary, for the process backend.
	RunOpenCode string `env:"RUN_OPENCODE" envDefault:"opencode"`
	// The Docker backend: the run image, the network without internet that runs join (with
	// the gateway to Zunft's internal port on it), and each run's limits.
	RunImage         string  `env:"RUN_IMAGE" envDefault:"zunft-runner:dev"`
	RunDockerNetwork string  `env:"RUN_DOCKER_NETWORK" envDefault:"zunft-runs"`
	RunMemoryMB      int64   `env:"RUN_MEMORY_MB" envDefault:"4096"`
	RunCPUs          float64 `env:"RUN_CPUS" envDefault:"2"`
	// The Kubernetes backend: the namespace runs' Jobs go in, the service account their pods use
	// (without API access), their disk, an optional runtime class (e.g. gvisor) and image pull
	// secrets. Image, memory and CPUs as above.
	RunNamespace        string   `env:"RUN_NAMESPACE" envDefault:"zunft-runs"`
	RunServiceAccount   string   `env:"RUN_SERVICE_ACCOUNT"`
	RunStorageGB        int      `env:"RUN_STORAGE_GB" envDefault:"10"`
	RunRuntimeClass     string   `env:"RUN_RUNTIME_CLASS"`
	RunImagePullSecrets []string `env:"RUN_IMAGE_PULL_SECRETS"`
	// A public address runs must not reach: the runner checks its sandbox's isolation with it
	// before it starts (Kubernetes and Docker). Empty skips the check.
	RunIsolationProbe string `env:"RUN_ISOLATION_PROBE" envDefault:"1.1.1.1:443"`
	// Local paths as repository remotes, and http servers for git and Jira, for development only.
	AllowLocalRepos bool `env:"ALLOW_LOCAL_REPOS"`
	// A fake Jira Data Center on the internal port (/fake-jira), with a made-up project, for
	// trying Jira in development (zunft dev only).
	FakeJira bool `env:"FAKE_JIRA"`
	// The GitHub App (D33, step 5b): its ID and private key (PEM, or a file holding it), and the
	// GitHub it lives on. Without an ID, Zunft works without the App: no pull requests, fetching
	// with the sources' tokens.
	GitHubAppID      int64  `env:"GITHUB_APP_ID"`
	GitHubAppKey     string `env:"GITHUB_APP_KEY"`
	GitHubAppKeyFile string `env:"GITHUB_APP_KEY_FILE"`
	GitHubURL        string `env:"GITHUB_URL" envDefault:"https://github.com"`
	// Who opens the pull request for a change Zunft pushed (D124). person: Zunft pushes the branch
	// and a person opens the pull request from a form Zunft fills in, so they are its author and
	// can't be its only reviewer; app: the App opens a draft pull request as its bot, which anyone
	// who may approve can then approve alone.
	GitHubPullAuthor string `env:"GITHUB_PULL_AUTHOR" envDefault:"person"`
	// The secret GitHub signs its webhooks with (D36), server only. Empty: webhooks are refused.
	GitHubWebhookSecret string `env:"GITHUB_WEBHOOK_SECRET"`
	// A fake GitHub on the internal port (/fake-github), with the App installed on a sample
	// repository, for trying the integration in development (zunft dev only). It replaces the
	// App's settings above.
	FakeGitHub bool `env:"FAKE_GITHUB"`
	// Agents' web tools (D66). They're on only with Presidio: every outbound query passes the
	// personal-data check. SearXNG is the web search, in our own network; Sourcegraph the code
	// search. Outbound requests go through the egress proxy if set, else Zunft connects itself
	// to public addresses only.
	PresidioURL    string   `env:"PRESIDIO_URL"`
	SearXNGURL     string   `env:"SEARXNG_URL"`
	BraveAPIKey    string   `env:"BRAVE_API_KEY"` // set: search_web uses Brave instead of SearXNG
	SourcegraphURL string   `env:"SOURCEGRAPH_URL" envDefault:"https://sourcegraph.com"`
	EgressProxy    string   `env:"EGRESS_PROXY"`
	WebBudget      int      `env:"WEB_BUDGET" envDefault:"30"`
	WebDocHosts    []string `env:"WEB_DOC_HOSTS" envDefault:"github.com,raw.githubusercontent.com,docs.github.com,pkg.go.dev,go.dev,docs.python.org,pypi.org,kubernetes.io,gardener.cloud,external-secrets.io,cert-manager.io,helm.sh,docs.docker.com,prometheus.io,grafana.com,opentelemetry.io,developer.mozilla.org,stackoverflow.com,en.wikipedia.org"`
	// Dependencies for runs (D99): a fetch sandbox runs the command a run asked for, with the
	// internet but none of the code. How long one may take, the most it may write, how much a
	// worker keeps of the results (the least recently used go first; default directory: deps next
	// to the repo cache), how many run at once on a worker, settings every command gets (NAME=value
	// lines, e.g. HTTPS_PROXY, GOPRIVATE or an internal package index; the packages' install scripts can read
	// them), and for Docker the network with internet fetch sandboxes join.
	FetchTimeout       time.Duration `env:"FETCH_TIMEOUT" envDefault:"30m"`
	FetchMaxMB         int64         `env:"FETCH_MAX_MB" envDefault:"4096"`
	FetchCacheGB       int64         `env:"FETCH_CACHE_GB" envDefault:"20"`
	FetchCache         string        `env:"FETCH_CACHE"`
	FetchParallel      int           `env:"FETCH_PARALLEL" envDefault:"2"`
	FetchEnv           string        `env:"FETCH_ENV"`
	FetchDockerNetwork string        `env:"FETCH_DOCKER_NETWORK" envDefault:"bridge"`
	// The commands that need no engineer's approval in any repository when the dependency files
	// they read are unchanged from the base commit (D120), one per line. Unset: the defaults
	// (DefaultDependencyCommands); "none": every command needs an engineer once per repository.
	DependencyCommands string `env:"DEPENDENCY_COMMANDS"`
	// How many consults the team may approve in 24 hours: many harmless questions can add up
	// to a picture of our plans (egress.md, aggregation risk).
	ConsultDailyLimit int `env:"CONSULT_DAILY_LIMIT" envDefault:"20"`
	// The repo cache: the worker's clone of each repository, fetched every RepoSyncInterval.
	// Default: zunft/repos in the user's cache directory.
	RepoCache        string        `env:"REPO_CACHE"`
	RepoSyncInterval time.Duration `env:"REPO_SYNC_INTERVAL" envDefault:"10m"`
	// The key that encrypts secrets Zunft keeps in its database, such as git sources' tokens:
	// 32 random bytes, base64 (openssl rand -base64 32). Without it, sources need no token or
	// can't be added.
	SecretKey string `env:"SECRET_KEY"`

	LogLevel string `env:"LOG_LEVEL" envDefault:"info"`
	// LogFormat: "json" for whatever collects the logs, "text" for reading them in a terminal.
	LogFormat string `env:"LOG_FORMAT" envDefault:"json"`

	// Apply database migrations on start. Off: run `zunft migrate` separately (e.g. as a
	// Kubernetes job); `serve` then waits up to MigrateWait for the database to be up to date.
	MigrateOnStart bool          `env:"MIGRATE_ON_START" envDefault:"true"`
	MigrateWait    time.Duration `env:"MIGRATE_WAIT" envDefault:"10m"`
	// On SIGTERM: report not ready and keep serving for this long before shutting down, so
	// load balancers stop sending requests first (e.g. 5s behind a Kubernetes Service).
	ShutdownDelay time.Duration `env:"SHUTDOWN_DELAY" envDefault:"0s"`
}

const prefix = "ZUNFT_"

func Load() (Config, error) {
	environ, err := withFiles(os.Environ())
	if err != nil {
		return Config{}, err
	}
	cfg, err := env.ParseAsWithOptions[Config](env.Options{Prefix: prefix, Environment: environ})
	if err != nil {
		return cfg, err
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	if cfg.LLMURL != "" && cfg.LLMURL != "fake" {
		if u, err := url.Parse(cfg.LLMURL); err != nil || u.Scheme == "" || u.Host == "" {
			return cfg, fmt.Errorf("invalid ZUNFT_LLM_URL %q: expected something like https://litellm.example.com/v1, or fake", cfg.LLMURL)
		}
		if cfg.LLMModel == "" {
			return cfg, errors.New("ZUNFT_LLM_MODEL is required with ZUNFT_LLM_URL")
		}
	}
	cfg.LLMURL = strings.TrimRight(cfg.LLMURL, "/")
	cfg.LLMEmbeddingURL = strings.TrimRight(cfg.LLMEmbeddingURL, "/")
	if cfg.LLMEmbeddingURL != "" {
		if u, err := url.Parse(cfg.LLMEmbeddingURL); err != nil || u.Scheme == "" || u.Host == "" {
			return cfg, fmt.Errorf("invalid ZUNFT_LLM_EMBEDDING_URL %q: expected something like https://litellm.example.com/v1", cfg.LLMEmbeddingURL)
		}
		if cfg.LLMEmbeddingModel == "" {
			return cfg, errors.New("ZUNFT_LLM_EMBEDDING_MODEL is required with ZUNFT_LLM_EMBEDDING_URL")
		}
	}
	if cfg.LLMStartConcurrent < 1 || cfg.LLMMaxConcurrent < 1 || cfg.LLMMaxConcurrentNight < 1 {
		return cfg, errors.New("ZUNFT_LLM_START_CONCURRENT, ZUNFT_LLM_MAX_CONCURRENT and ZUNFT_LLM_MAX_CONCURRENT_NIGHT must be at least 1")
	}
	if _, _, err := ParseWindow(cfg.Night); err != nil {
		return cfg, fmt.Errorf("invalid ZUNFT_NIGHT %q: %w", cfg.Night, err)
	}
	if _, err := cfg.Location(); err != nil {
		return cfg, fmt.Errorf("invalid ZUNFT_TIMEZONE %q: %w", cfg.TimeZone, err)
	}
	if !slices.Contains([]string{"kubernetes", "docker", "process", "none"}, cfg.RunBackend) {
		return cfg, fmt.Errorf("invalid ZUNFT_RUN_BACKEND %q: expected kubernetes, docker, process or none", cfg.RunBackend)
	}
	// The runs' limits have their defaults here and nowhere else: the agents take what they are
	// given. A run without working time would be stopped as it starts, so none may be 0.
	for name, limit := range map[string]time.Duration{
		"ZUNFT_RUN_QA_TIMEOUT": cfg.RunQATimeout, "ZUNFT_RUN_ENGINEER_TIMEOUT": cfg.RunEngineerTimeout, "ZUNFT_RUN_ARCHITECT_TIMEOUT": cfg.RunArchitectTimeout,
		"ZUNFT_SUMMARY_TIMEOUT": cfg.SummaryTimeout, "ZUNFT_AUDIT_TIMEOUT": cfg.AuditTimeout, "ZUNFT_COMPACTOR_TIMEOUT": cfg.CompactorTimeout,
	} {
		if limit <= 0 {
			return cfg, fmt.Errorf("%s must be more than 0, e.g. 45m", name)
		}
	}
	if cfg.RunTokenBudget < 1 || cfg.ReviewTokenBudget < 1 || cfg.ReviewMaxParts < 1 || cfg.ReviewParallel < 1 {
		return cfg, errors.New("ZUNFT_RUN_TOKEN_BUDGET, ZUNFT_REVIEW_TOKEN_BUDGET, ZUNFT_REVIEW_MAX_PARTS and ZUNFT_REVIEW_PARALLEL must be at least 1")
	}
	cfg.RunURL = strings.TrimRight(cfg.RunURL, "/")
	cfg.ServerURL = strings.TrimRight(cfg.ServerURL, "/")
	cfg.RunGitURL = strings.TrimRight(cmp.Or(cfg.RunGitURL, cfg.RunURL), "/")
	cfg.RunWorkerURL = strings.TrimRight(cmp.Or(cfg.RunWorkerURL, cfg.RunGitURL), "/")
	if _, err := cfg.FetchEnvList(); err != nil {
		return cfg, err
	}
	if u, err := url.Parse(cfg.Mem0URL); err != nil || u.Scheme == "" || u.Host == "" {
		return cfg, fmt.Errorf("invalid ZUNFT_MEM0_URL %q: expected something like http://zunft-mem0:8000", cfg.Mem0URL)
	}
	if cfg.MemoryMinScore < 0 || cfg.MemoryMinScore > 1 {
		return cfg, errors.New("ZUNFT_MEMORY_MIN_SCORE must be between 0 and 1")
	}
	if u, err := url.Parse(cfg.BaseURL); err != nil || u.Scheme == "" || u.Host == "" {
		return cfg, fmt.Errorf("invalid ZUNFT_BASE_URL %q: expected something like https://zunft.example.com", cfg.BaseURL)
	}
	// The App's ID without its key is fine: the server shows Settings with the ID, only the
	// worker needs the key (githubApp, D33). A key without an ID is ignored.
	if cfg.GitHubPullAuthor != "person" && cfg.GitHubPullAuthor != "app" {
		return cfg, fmt.Errorf("invalid ZUNFT_GITHUB_PULL_AUTHOR %q: expected person or app", cfg.GitHubPullAuthor)
	}
	if cfg.CookieSecure == nil {
		secure := strings.HasPrefix(cfg.BaseURL, "https://")
		cfg.CookieSecure = &secure
	}
	return cfg, nil
}

// RequireOIDC reports an error when single sign-on isn't configured. Only the web server
// needs it; migrations and the worker run without.
func (c Config) RequireOIDC() error {
	if c.OIDCIssuer == "" || c.OIDCClientID == "" {
		return errors.New("single sign-on is not configured: set ZUNFT_OIDC_ISSUER and ZUNFT_OIDC_CLIENT_ID (in development: `make dev-services` starts Keycloak)")
	}
	return nil
}

// TimeZoneName is the IANA name of the time zone for working hours and night, e.g.
// Europe/Berlin: ZUNFT_TIMEZONE, else the system's (from TZ or /etc/localtime), else "".
func (c Config) TimeZoneName() string {
	if c.TimeZone != "" {
		return c.TimeZone
	}
	if tz := os.Getenv("TZ"); tz != "" {
		if _, err := time.LoadLocation(tz); err == nil {
			return tz
		}
	}
	if target, err := os.Readlink("/etc/localtime"); err == nil {
		if _, name, ok := strings.Cut(target, "zoneinfo/"); ok {
			if _, err := time.LoadLocation(name); err == nil {
				return name
			}
		}
	}
	return ""
}

// Location is the time zone for working hours and night.
func (c Config) Location() (*time.Location, error) {
	if c.TimeZone == "" {
		return time.Local, nil
	}
	return time.LoadLocation(c.TimeZone)
}

// ParseWindow parses a daily time window such as "22:00-06:00" into minutes after midnight.
// The window may wrap past midnight.
func ParseWindow(s string) (from, to int, err error) {
	a, b, ok := strings.Cut(s, "-")
	if !ok {
		return 0, 0, errors.New("expected HH:MM-HH:MM")
	}
	if from, err = minutes(a); err != nil {
		return 0, 0, err
	}
	if to, err = minutes(b); err != nil {
		return 0, 0, err
	}
	return from, to, nil
}

func minutes(s string) (int, error) {
	t, err := time.Parse("15:04", strings.TrimSpace(s))
	if err != nil {
		return 0, fmt.Errorf("expected HH:MM, got %q", s)
	}
	return t.Hour()*60 + t.Minute(), nil
}

// RequireMem0 reports an error when the memory engine's token is missing. Server and worker
// need it; migrations run without.
func (c Config) RequireMem0() error {
	if c.Mem0Token == "" {
		return errors.New("the memory engine is not configured: set ZUNFT_MEM0_TOKEN (in development: `make dev-services` starts Mem0)")
	}
	return nil
}

// withFiles returns the environment with ZUNFT_X set from ZUNFT_X_FILE (trailing line
// breaks removed). Setting both is an error, so it is clear which one is used.
func withFiles(environ []string) (map[string]string, error) {
	out := make(map[string]string, len(environ))
	for _, kv := range environ {
		if k, v, ok := strings.Cut(kv, "="); ok {
			out[k] = v
		}
	}
	for k, path := range out {
		name, ok := strings.CutSuffix(k, "_FILE")
		if !ok || !strings.HasPrefix(k, prefix) || path == "" {
			continue
		}
		if _, set := out[name]; set {
			return nil, fmt.Errorf("both %s and %s are set; use one", name, k)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", k, err)
		}
		out[name] = strings.TrimRight(string(b), "\r\n")
	}
	return out, nil
}

// DefaultDependencyCommands are the commands that install what a repository's dependency files
// name, for the toolchains the runner image has (Go, Node, Python), in the words agents mostly
// ask for them. Each takes nothing from the agent but the files, so with unchanged files nothing
// leaves that isn't merged code. pip installs into the agent's home there, or into a virtual
// environment in the checkout.
var DefaultDependencyCommands = []string{
	"go mod download",
	"npm ci",
	"npm install",
	"pip install -r requirements.txt",
	"python3 -m venv .venv && .venv/bin/pip install -r requirements.txt",
}

// DependencyCommandList returns the commands that need no engineer's approval in any repository:
// ZUNFT_DEPENDENCY_COMMANDS' lines without blank ones and those starting with #, the defaults
// when it isn't set, and none for "none".
func (c Config) DependencyCommandList() []string {
	switch strings.TrimSpace(c.DependencyCommands) {
	case "":
		return slices.Clone(DefaultDependencyCommands)
	case "none":
		return nil
	}
	var out []string
	for line := range strings.SplitSeq(c.DependencyCommands, "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "#") && !slices.Contains(out, line) {
			out = append(out, line)
		}
	}
	return out
}

// FetchEnvList returns ZUNFT_FETCH_ENV's settings as NAME=value, one per line; blank lines and
// lines starting with # are left out.
func (c Config) FetchEnvList() ([]string, error) {
	var out []string
	for line := range strings.SplitSeq(c.FetchEnv, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, _, ok := strings.Cut(line, "=")
		if !ok || !envName.MatchString(name) {
			return nil, fmt.Errorf("invalid ZUNFT_FETCH_ENV line %q: expected NAME=value", line)
		}
		out = append(out, line)
	}
	return out, nil
}

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
