---
title: Configuration
description: Every ZUNFT_* setting, with its default and what it does.
---

Zunft is one binary. It reads its configuration from `ZUNFT_*` environment variables. Each variable can also come from a file: `ZUNFT_X_FILE=/path` sets `ZUNFT_X` to the file's content, for Docker and Kubernetes secrets. For development, `deploy/dev.env` sets everything ([Develop Zunft](../guides/development.md)). In the Helm chart, the common settings have values of their own, and any other goes under `env` ([Deploy](../guides/deploy.md#install)).

## Commands

| Command | What it runs |
|---|---|
| `zunft serve` | The web UI, API, MCP servers and the model proxy |
| `zunft work` | Background jobs: sources, agent runs, the git proxy, the outbox |
| `zunft dev` | Both in one process, for development |
| `zunft run` | Inside an agent run's sandbox: the runner |
| `zunft migrate` | Database migrations |
| `zunft openapi` | Prints the REST API's OpenAPI spec |
| `zunft version` | The version |

## Server

| Variable | Default | Meaning |
|---|---|---|
| `ZUNFT_ADDR` | `:8070` | Listen address of the web UI, API, MCP server and the model endpoint for people's harnesses (`/v1`, D116) |
| `ZUNFT_INTERNAL_ADDR` | `:8071` | The port runs and Mem0 reach, never routed through the ingress. Server: model proxy (`/llm/v1`), MCP for runs, runner API. Worker: git proxy, dependencies for runs and fetch sandboxes, code reads for the server (`/code/v1`) |
| `ZUNFT_OPS_ADDR` | `:9070` | Prometheus metrics (`/metrics`) and Go's profiler (`/debug/pprof/`). Runs can't reach it |
| `ZUNFT_BASE_URL` | `http://localhost:8070` | Public URL, for the SSO redirect and links |
| `ZUNFT_DATABASE_URL` | the dev database | PostgreSQL with pgvector |
| `ZUNFT_LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error` |
| `ZUNFT_LOG_FORMAT` | `json` | `json`, one object per line for whatever collects the logs, or `text` for reading them in a terminal (the dev setup) |
| `ZUNFT_MIGRATE_ON_START` | `true` | Apply migrations on start. Off: run `zunft migrate` separately (e.g. as a Kubernetes Job); the others wait for it |
| `ZUNFT_MIGRATE_WAIT` | `10m` | How long to wait for migrations when they don't run on start |
| `ZUNFT_SHUTDOWN_DELAY` | `0s` | On shutdown, keep serving this long while reporting not ready, e.g. `5s` behind a Kubernetes Service |

## Login

| Variable | Default | Meaning |
|---|---|---|
| `ZUNFT_OIDC_ISSUER` | | Your identity provider's OpenID Connect issuer URL |
| `ZUNFT_OIDC_CLIENT_ID`, `ZUNFT_OIDC_CLIENT_SECRET` | | Zunft's client at the identity provider |
| `ZUNFT_OIDC_SCOPES` | `openid,profile,email` | |
| `ZUNFT_OIDC_GROUPS_CLAIM` | `groups` | The token claim that lists a user's groups |
| `ZUNFT_COOKIE_SECURE` | `true` behind https | Secure flag of the session cookie |
| `ZUNFT_SESSION_TTL`, `ZUNFT_SESSION_IDLE_TIMEOUT` | `168h`, `24h` | Longest session, and logout after inactivity |

## Memory

| Variable | Default | Meaning |
|---|---|---|
| `ZUNFT_MEM0_URL` | `http://localhost:8072` | Zunft's Mem0 service ([`mem0/`](../../../../../mem0/README.md)) |
| `ZUNFT_MEM0_TOKEN` | | Token Zunft sends to Mem0 (`MEM0_SERVICE_TOKEN` there). Required |
| `ZUNFT_MEMORY_EXPIRY` | `4320h` (180 days) | Confirmed shared memory expires after this, unless someone confirms it again |
| `ZUNFT_MEMORY_MIN_SCORE` | `0.4` | The engine score a search hit needs to be relevant: hits below it are dropped, so a query that matches nothing doesn't suggest unrelated facts (D132). Calibrated with `internal/memory/mem0_live_test.go`; adjust it if a relevant query stops answering or unrelated facts sneak through |

## Model

All model calls from runs and Mem0 go through Zunft's model proxy in the server ([how it works](../concepts/model-proxy.md)). It holds the only model credentials. The limits below hold for all server replicas together.

| Variable | Default | Meaning |
|---|---|---|
| `ZUNFT_LLM_URL` | | OpenAI-compatible base URL ending in `/v1`: your model gateway (e.g. LiteLLM), or Ollama on a laptop. `fake` uses the scripted fake model. Empty: no model, and memory can't be added |
| `ZUNFT_LLM_API_KEY` | | Zunft's key for that endpoint |
| `ZUNFT_LLM_MODEL` | | The chat model; the proxy sets it on every call. Required with a URL |
| `ZUNFT_LLM_EMBEDDING_MODEL` | the chat model | The embedding model |
| `ZUNFT_LLM_EMBEDDING_URL` | `ZUNFT_LLM_URL` | OpenAI-compatible base URL for embeddings when the chat endpoint serves no embedding model; embeddings then use `ZUNFT_LLM_EMBEDDING_API_KEY` |
| `ZUNFT_LLM_EMBEDDING_API_KEY` | Zunft's LLM key | The second endpoint's key, when its embedding endpoint differs from the chat one |
| `ZUNFT_LLM_MEM0_TOKEN` | | Token Mem0 uses to call the proxy (`MEM0_LLM_API_KEY` there) |
| `ZUNFT_LLM_FAKE_SCRIPT` | | JSON file with scripted replies for the fake model, and tool calls to make before a reply (see `internal/llm/fake.go`) |
| `ZUNFT_LLM_START_CONCURRENT` | `2` | Model calls at once when the gate is first set up; the limit then adapts, and is kept across restarts |
| `ZUNFT_LLM_MAX_CONCURRENT` | `4` | Hard cap during working hours, so engineers' own tools keep room |
| `ZUNFT_LLM_MAX_CONCURRENT_NIGHT` | `8` | Hard cap at night |
| `ZUNFT_NIGHT` | `22:00-06:00` | The night window |
| `ZUNFT_TIMEZONE` | the system's | IANA time zone for the night window, e.g. `Europe/Berlin`. Set it in containers, which usually run in UTC |
| `ZUNFT_LLM_TARGET_TTFT` | `10s` | A call whose first token takes longer counts as slow and halves the limit |
| `ZUNFT_LLM_TARGET_TOKENS_PER_SECOND` | `15` | A call whose output comes slower counts as slow |

The capacity page shows these settings and what the proxy measured.

## Agent runs

Zunft doesn't start with a time limit of 0, or with 0 for `ZUNFT_RUN_TOKEN_BUDGET`, `ZUNFT_REVIEW_TOKEN_BUDGET`, `ZUNFT_REVIEW_MAX_PARTS` or `ZUNFT_REVIEW_PARALLEL`: leave a variable out to get its default.

| Variable | Default | Meaning |
|---|---|---|
| `ZUNFT_RUN_BACKEND` | `docker` | Where runs execute. `kubernetes`: a Job per run in `ZUNFT_RUN_NAMESPACE` ([Agent runs in Kubernetes](../guides/runs-in-kubernetes.md)). `docker`: a container per run on a network without internet. `process`: `zunft run` on the worker's machine, without a sandbox, for working on the runner. `none`: runs are off |
| `ZUNFT_RUN_IMAGE` | `zunft-runner:dev` | The run image (`make runner-image`) |
| `ZUNFT_RUN_DOCKER_NETWORK` | `zunft-runs` | Docker network for runs, created with `--internal`; its only way out is the gateway to Zunft's internal port |
| `ZUNFT_RUN_MEMORY_MB`, `ZUNFT_RUN_CPUS` | `4096`, `2` | Limits of a run's container or pod |
| `ZUNFT_RUN_NAMESPACE` | `zunft-runs` | Kubernetes: the namespace of runs' Jobs |
| `ZUNFT_RUN_SERVICE_ACCOUNT` | | Kubernetes: the run pods' service account, without API access; empty for the namespace's default |
| `ZUNFT_RUN_STORAGE_GB` | `10` | Kubernetes: a run pod's ephemeral storage (the clone, build caches) |
| `ZUNFT_RUN_RUNTIME_CLASS` | | Kubernetes: a runtime class for a stronger sandbox, e.g. `gvisor` |
| `ZUNFT_RUN_IMAGE_PULL_SECRETS` | | Kubernetes: image pull secrets in the runs' namespace, comma-separated |
| `ZUNFT_RUN_ISOLATION_PROBE` | `1.1.1.1:443` | A public address runs must not reach: the runner checks its sandbox with it before it starts and refuses to run if the internet is reachable (Kubernetes and Docker). Empty skips the check |
| `ZUNFT_RUN_TOKEN_BUDGET` | `2000000` | Chart: `runs.tokenBudgets.run`. Model tokens per run: each call's answer, and the part of its prompt that's new. Harnesses resend the whole conversation on every call; the history sent before doesn't count again (D85) |
| `ZUNFT_RUN_QA_TIMEOUT` | `60m` | Chart: `runs.timeLimits.qa`. Time limit of a QA run. Every time limit counts from the run's start; time its model calls wait for a slot is added, up to three times the limit (D84) |
| `ZUNFT_RUN_ENGINEER_TIMEOUT` | `90m` | Chart: `runs.timeLimits.engineer`. Time limit of an Engineer run |
| `ZUNFT_RUN_ARCHITECT_TIMEOUT` | `45m` | Chart: `runs.timeLimits.architect`. Time limit of an Architect run (D103) |
| `ZUNFT_QA_BEFORE_ACK` | `true` | Chart: `runs.qaBeforeAck`. QA reviews each change of Zunft's own after its checks pass and before it waits for an engineer's ack; when QA asks for changes, a new Engineer run revises it, at most twice. Off: checked changes wait for the ack at once (D102) |
| `ZUNFT_RUN_RETRY_AFTER`, `ZUNFT_RUN_RETRIES` | `1h`, `3` | Chart: `runs.retry.after`, `runs.retry.times`. How long after a failed run ended Zunft starts it again on its own, and how many times in a row: audits and summaries per commit, reviews and Engineer tickets per request. Then a new commit or a person starts it again; cancelled runs aren't retried. `0` retries: never on its own (D86) |
| `ZUNFT_RUN_WORKERS` | `4` | How many runs one worker runs at once (runs have their own queue) |
| `ZUNFT_RUN_ROLES` | | The agents whose runs may start, comma-separated (`qa`, `engineer`, `architect`, `indexer`, `auditor`, `compactor`); empty: all. The others' sweeps start nothing, and asking for one is refused with the reason, e.g. to try one agent on a laptop |
| `ZUNFT_REVIEW_PART_TOKENS` | `0` | The most diff, in tokens, one QA run reviews; a larger change is reviewed in parts. `0`: a quarter of `ZUNFT_RUN_CONTEXT_WINDOW` ([large reviews](../concepts/large-reviews.md)) |
| `ZUNFT_REVIEW_MAX_PARTS` | `10` | The most parts a review may have; larger changes are refused |
| `ZUNFT_REVIEW_PARALLEL` | `3` | How many parts of one review run at once |
| `ZUNFT_REVIEW_TOKEN_BUDGET` | `10000000` | Chart: `runs.tokenBudgets.review`. Model tokens all runs of a review in parts may use together |
| `ZUNFT_REVIEW_OCR` | `false` | Run [Open Code Review](../concepts/large-reviews.md) (alibaba/open-code-review, natively, on Zunft's own model) beside QA's review and merge its findings into the one review. Needs the `ocr` CLI and `config/ocr` in the run image |
| `ZUNFT_RUN_OCR` | `ocr` | The open-code-review binary an OCR-pass run executes (`ZUNFT_RUN_HARNESS`-style override for the pass) |
| `ZUNFT_RUN_OCR_RULE` | `/etc/zunft-ocr/rule.json` | The review-rules file the OCR pass passes to `ocr review --rule` |
| `ZUNFT_RUN_OCR_BACKGROUND` | `/etc/zunft-ocr/background.md` | The organisation-background file the OCR pass composes the review background from |
| `ZUNFT_AUDIT_PARALLEL` | `1` | How many Auditor runs audit repositories at once (D81), *Audit now* included |
| `ZUNFT_AUDIT_REFRESH` | `168h` | A repository whose default branch moved is audited again at most this often |
| `ZUNFT_AUDIT_TOKEN_BUDGET`, `ZUNFT_AUDIT_TIMEOUT` | `0`, `45m` | Chart: `runs.tokenBudgets.auditor`, `runs.timeLimits.auditor`. An Auditor run's token budget (`0`: the same as `ZUNFT_RUN_TOKEN_BUDGET`) and time limit |
| `ZUNFT_FIX_PARALLEL` | `1` | Automatic fixes (D95): how many Engineer runs on open findings nobody took on run at once. They start only when the model has room (no call waits, a slot is free); `0` turns them off |
| `ZUNFT_COMPACTOR_PARALLEL` | `1` | How many Compactor runs check findings against related repositories at once (D90), *Check findings* included |
| `ZUNFT_COMPACTOR_TOKEN_BUDGET`, `ZUNFT_COMPACTOR_TIMEOUT` | `0`, `45m` | Chart: `runs.tokenBudgets.compactor`, `runs.timeLimits.compactor`. A Compactor run's token budget (`0`: the same as `ZUNFT_RUN_TOKEN_BUDGET`) and time limit |
| `ZUNFT_SUMMARY_PARALLEL` | `2` | How many Indexer runs summarise repositories at once (D77), *Summarise now* included |
| `ZUNFT_SUMMARY_REFRESH` | `24h` | A repository whose default branch moved is summarised again at most this often; so is one whose summary has references the Indexer couldn't match, once the catalog has gained a repository or service (D93) |
| `ZUNFT_SUMMARY_TOKEN_BUDGET`, `ZUNFT_SUMMARY_TIMEOUT` | `0`, `30m` | Chart: `runs.tokenBudgets.indexer`, `runs.timeLimits.indexer`. An Indexer run's token budget (`0`: the same as `ZUNFT_RUN_TOKEN_BUDGET`) and time limit. Reading a large repository needs about as much as a review |
| `ZUNFT_CHANGE_SET_MAX_MB` | `10` | The largest git bundle an Engineer run may upload |
| `ZUNFT_GIT_AUTHOR_NAME`, `ZUNFT_GIT_AUTHOR_EMAIL` | `Zunft`, `zunft@localhost` | Author and committer of the commits runs make; in production, the GitHub App's bot |
| `ZUNFT_RUN_URL` | `http://localhost:8071` | How runs reach the server's internal port: model proxy, MCP for runs, runner API |
| `ZUNFT_RUN_GIT_URL` | `ZUNFT_RUN_URL` | How runs reach the worker's internal port: the git proxy. A server reaches the worker there too, to read the repositories' code for the model's tools (D116) |
| `ZUNFT_RUN_CONTEXT_WINDOW` | `120000` | Chart: `runs.contextWindow`. The model's context window, as the runner tells the harness. *Your tokens* puts it into the harness configuration it shows |
| `ZUNFT_RUN_REASONING_EFFORT` | | Passed to the model on every call of a run, e.g. `none` for small local models |
| `ZUNFT_CHAT_REASONING_EFFORT` | | Passed to the model with every call of the [chat](../concepts/chat.md) in the UI, e.g. `low`. Empty sends nothing, so the model thinks as it does by default and people see its thinking |
| `ZUNFT_CHAT_LOOKUP_ROUNDS` | `25` | How many times in one answer the model may call Zunft's tools before it has to answer with what it found; a call past that is denied with the redirect to answer, the round after carries an explicit instruction to do so, and a call after that has the answer closed |
| `ZUNFT_RUN_OPENCODE` | `opencode` | The opencode binary, for the process backend |
| `ZUNFT_ALLOW_LOCAL_REPOS` | `false` | Allow absolute paths to local repositories as remotes, and http addresses for git servers and Jira. Development only |
| `ZUNFT_SERVER_URL` | `http://localhost:8071` | The server's internal address as the worker reaches it: the worker's own model calls (reading finished Jira issues) go through the server's model proxy. The Helm chart sets it |
| `ZUNFT_FAKE_JIRA` | `false` | `zunft dev` only: serve a fake Jira Data Center with a made-up project `PAY` at `/fake-jira` on the internal port |
| `ZUNFT_FAKE_GITHUB` | `false` | `zunft dev` only: serve a fake GitHub at `/fake-github` on the internal port, with the App installed on a sample repository `example-org/payments-api`; it replaces the App's settings below. Its pages open pull requests as a person (also the one for a change Zunft pushed), approve them and fail their checks |
| `ZUNFT_PRESIDIO_URL` | | Presidio analyzer. The agents' web tools are on only with it: every outbound query passes the personal-data check |
| `ZUNFT_BRAVE_API_KEY` | | Brave Search API key; set, `search_web` uses Brave (D70) |
| `ZUNFT_SEARXNG_URL` | | A self-hosted SearXNG, for `search_web` without a Brave key |
| `ZUNFT_SOURCEGRAPH_URL` | `https://sourcegraph.com` | Code search behind `search_code`; empty turns the tool off |
| `ZUNFT_EGRESS_PROXY` | | Egress proxy for the web tools' requests, e.g. smokescreen. Empty: Zunft connects itself, to public addresses only |
| `ZUNFT_WEB_BUDGET` | `30` | Web tool calls per run, refused ones included |
| `ZUNFT_CONSULT_DAILY_LIMIT` | `20` | Consults the team may approve in 24 hours (D73). Consults need `ZUNFT_PRESIDIO_URL` too: without it, every question is blocked |
| `ZUNFT_WEB_DOC_HOSTS` | `github.com,pkg.go.dev,kubernetes.io,…` | Documentation hosts where agents may build addresses themselves, after the checks |
| `ZUNFT_FETCH_TIMEOUT` | `30m` | How long a fetch sandbox's command may run (D99) |
| `ZUNFT_FETCH_MAX_MB` | `4096` | The most one fetch may write |
| `ZUNFT_FETCH_CACHE_GB`, `ZUNFT_FETCH_CACHE` | `20`, `deps` next to the repo cache | How much each worker keeps of fetch results, and where; the least recently used go first |
| `ZUNFT_FETCH_PARALLEL` | `2` | Fetch sandboxes per worker at once |
| `ZUNFT_FETCH_ENV` | | `NAME=value` lines every fetch's command gets, e.g. `HTTPS_PROXY`, `GOPRIVATE` or an internal package index with its token. The packages' install scripts can read them |
| `ZUNFT_DEPENDENCY_COMMANDS` | `go mod download`, `npm ci`, `npm install`, `pip install -r requirements.txt`, `python3 -m venv .venv && .venv/bin/pip install -r requirements.txt` | Commands that need no engineer's approval in any repository when the dependency files they read are unchanged from the base commit (D120), one per line; `none` for no such commands. Agents are told them. They run with internet without anyone looking first: list only commands that take nothing from the agent but the dependency files, for tools your runner image has. In the chart: `runs.fetch.commands` |
| `ZUNFT_FETCH_DOCKER_NETWORK` | `bridge` | Docker backend: the network with internet fetch sandboxes join, besides the runs' network |
| `ZUNFT_RUN_WORKER_URL` | `ZUNFT_RUN_GIT_URL` | This worker's own internal address as sandboxes reach it: fetch results are kept and downloaded there. In Kubernetes, the pod's address (the chart sets it) |
| `ZUNFT_REPO_CACHE` | `zunft/repos` in the user's cache directory | The repo cache: the worker's clone of each repository |
| `ZUNFT_REPO_SYNC_INTERVAL` | `10m` | How often the worker fetches every repository into the cache |
| `ZUNFT_GITHUB_APP_ID` | | The GitHub App (D33). Server and worker know the ID; only the worker has the key. Where the App is installed, Zunft fetches with its read-only tokens, after an ack pushes with a token that can write, and lists that organisation's repositories through the App instead of a token (D128). Empty: no App |
| `ZUNFT_GITHUB_APP_KEY`, `ZUNFT_GITHUB_APP_KEY_FILE` | | The App's private key (PEM), or a file holding it; required on the worker. Only the worker gets it |
| `ZUNFT_GITHUB_WEBHOOK_SECRET` | | The secret GitHub signs the App's webhooks with, server only; they arrive at `/webhooks/github` (D36). Empty: webhooks are refused |
| `ZUNFT_GITHUB_URL` | `https://github.com` | The GitHub the App lives on; another address is a GitHub Enterprise server (API at `/api/v3`) |
| `ZUNFT_GITHUB_PULL_AUTHOR` | `person` | Who opens the pull request for a change Zunft pushed (D124), worker only. `person`: the case asks an engineer to open it, from GitHub's form filled in, so they are its author and your review rules ask someone else to review it. `app`: the App opens a draft as its bot, which one person who may approve can then approve alone |
| `ZUNFT_SECRET_KEY` | | Encrypts secrets Zunft keeps in its database, such as git servers' tokens: 32 random bytes, base64 (`openssl rand -base64 32`). The Helm chart generates one and keeps it. Without it, git servers can only be added without a token, and a server can't read code from the worker (their token for it is derived from this key). Losing it means entering the tokens again |

## Repository credentials

Zunft authenticates to a repository's remote with that repository's own credential, resolved per
repository: a repository from a git server uses the server's token; a repository added by hand
carries its own https token, entered when it is added and stored encrypted in the database (only a
hint of it is shown later), or none for a public one. There is no global git token. The outbox
pushes acked change sets' `zunft/` branches with the same per-repository credential, so the token of
a repository Zunft pushes into needs write access to that repository.
