---
title: Architecture
description: How Zunft is built - processes, packages, integrations as adapters, the model proxy and git proxy internals, data, and how a new agent fits in.
---

How Zunft is built: processes, packages, integrations, flows and data. This page is for contributors and reviewers; [Concepts](../concepts/cases-and-work.md) explain the same from a user's side. The decisions behind this design are D42–D47 in [decisions](decisions.md); the libraries are in [tech stack](tech-stack.md).

## Principles

- **One Go binary with several roles:** `serve`, `work`, `run`, `dev`, `migrate`, `openapi`.
- **Integrations are optional adapters.** The core has its own work items, review requests and change sets. Jira and GitHub are sources and targets for them, not requirements. Zunft is useful with neither.
- **One runtime for every agent role:** OpenCode, run headless in a sandbox. Zunft supplies the tools over MCP and receives the results through them. There's no second agent framework.
- **Runs talk only to Zunft:** a run reaches only the Zunft server (API, MCP, model proxy) and the worker (git proxy). That's where limits, permissions and the audit log are enforced.
- **Everything runs on a laptop:** Docker Compose for the services, fakes for the integrations, Docker for sandboxes, and any OpenAI-compatible model or a scripted fake.

## Runtime view (production)

```
                      Ingress (one, secured by the team)
                      / (UI)   /api   /mcp   /webhooks/github
                                        │
          ┌── namespace zunft-system ───▼─────────────────────────┐
          │  zunft server (2+ replicas)                           │
          │  Web UI · REST API · MCP · webhooks · model proxy ────┼──► LiteLLM ──► chat and embedding models
          │       │                                               │
          │       ▼                                               │
          │  PostgreSQL + pgvector ◄──── zunft worker ────────────┼──► Jira, GitHub, Mimir, Loki, Kubernetes API
          │  (Zunft data, River,         (River jobs, git proxy,  │
          │   Mem0 vectors, model gate)   repo cache on a PVC)    │
          │                                   │                   │
          │  Mem0 server · Presidio           │ starts run Jobs   │
          └───────────────────────────────────┼───────────────────┘
                                              │
          ┌── namespace zunft-runs ───────────▼───────────────────┐
          │  run pod (Job): zunft runner + OpenCode              │
          │  no internet; reaches only Zunft (server, worker)     │
          │  gVisor runtime if the cluster has it                 │
          └───────────────────────────────────────────────────────┘

  Alertmanager ──► zunft server (webhook, inside the cluster)
```

Mimir, Loki, Alertmanager and the Kubernetes API as sources are planned ([the full design](design.md#planned-sources)).

| Process | Runs as | Does |
|---|---|---|
| `zunft serve` | Deployment, 2+ replicas, stateless | Web UI (embedded SPA), REST API, MCP server, the model endpoint for people's harnesses, the GitHub webhook receiver; on its internal port, the model proxy |
| `zunft work` | StatefulSet, 2+ replicas, a volume each | River job workers: ingestion, catalog discovery, orchestrator, work organizer, sandbox supervisor, outbox executor, egress checks, sweeps, repo summaries. Runs the read-only git proxy for runs and keeps a repo cache on its PVC, from which it reads code for the server's chat tools. |
| `zunft run` | One Kubernetes Job per run, in `zunft-runs` | Inside the run pod: fetches the briefing and the repo, configures and starts OpenCode, uploads the results |
| Mem0 service | Deployment | Memory engine: a small Python service around the pinned `mem0ai` library ([`mem0/`](../../../../../mem0/README.md)). Reachable only from Zunft, with a token; reaches only Postgres and the server's model proxy. |
| Presidio analyzer | Deployment | Personal-data detection for everything outbound (Python) |
| SearXNG | Deployment | The web search behind `search_web` (D70) |
| PostgreSQL + pgvector | The Postgres you already run, or an operator such as CloudNativePG | Zunft data, River queue, Mem0 vectors (in their own schema) |

Workers share nothing but Postgres. River spreads jobs over them and elects one to insert periodic jobs. Each worker keeps its own repo cache and fetches a repository when it first needs it; the git and module proxies forward to the remotes, so any worker serves any run. A running agent run is watched by one worker under a lease in Postgres (`runs.supervisor`, renewed every 30 s, lapsing after 90 s); a stopping worker hands its runs over at once, and a periodic job lets another worker adopt runs whose lease lapsed. The analysis after a fetch is claimed per head and Zunft version, so each head is analysed once.

## Packages

| Package | Responsibility |
|---|---|
| `cmd/zunft` | The one binary: `serve`, `work`, `dev`, `run`, `migrate`, `openapi`, `version`. `main.go` has the commands and the listeners; `wiring.go` puts every service together once (`build`) and says what a server and a worker run on them |
| `internal/config` | Configuration from `ZUNFT_*` variables |
| `internal/db` | goose migrations, sqlc queries (`dbq`) |
| `internal/api` | REST API with Huma (OpenAPI) |
| `internal/auth` | Sessions (scs) and SSO (OIDC) |
| `internal/webui` | The embedded SvelteKit build |
| `internal/live` | Live updates for the UI, from Postgres notifications |
| `internal/mcpserver` | MCP server: tools for laptops (personal tokens) and for runs (per role) |
| `internal/core` | Users, tokens, workers, the audit log |
| `internal/enum` | The values of the columns that say where work stands (a run's status, a change set's, an outbox item's, …), as types the generated queries and every package above them use. A test holds them against the database's CHECK constraints |
| `internal/pipeline` | Where a task stands on its way through its case, and what a case's tasks wait for together (D135): the stages and states, and plain rules over what is recorded. Nothing is read or stored here. The board (`internal/cases`) and the code that starts QA's reviews and proposes pushes ask the same rules |
| `internal/llm` | Model proxy, the shared gate and adaptive limiter, metering, the scripted fake model |
| `internal/chat` | The model with Zunft's tools in reach (D116): the loop that runs them between model calls, the tools, the model endpoint for harnesses, the rounds a harness doesn't hold, suggested cases |
| `internal/coderead` | Reads the repositories' code from the worker's clones for the chat's tools: a directory, a file, a search |
| `internal/runs` | What every agent run shares: repositories, the run lifecycle with its token, budget and transcript, the kinds of runs (`kinds.go`), the role prompts (`roles/`), briefings, and what a run may read; `runstest` has what tests of code built on runs share |
| `internal/indexer`, `internal/audit`, `internal/compactor`, `internal/architect`, `internal/engineer`, `internal/qa` | One package per agent (D107): its state, what its runs submit, the sweep that starts them, and checking what a run reported against the code. `engineer` also holds change sets and QA's review of one before the ack |
| `internal/dependencies` | Dependency requests of runs (D99): the requests, people's decisions, the fetches |
| `internal/agents` | Makes the runs core and each agent's service in the order they build on each other; `agentstest` is the setup their integration tests share |
| `internal/modeljson` | Reads the almost-right JSON models send as tool arguments |
| `internal/runner` | `zunft run`: inside the sandbox, the briefing, the clone, OpenCode's configuration, the upload |
| `internal/sandbox` | Run backends: Kubernetes Jobs, Docker, local process |
| `internal/organizer` | Plans large reviews in parts (the work organizer) |
| `internal/changeset` | Checks a change set's bundle before anyone sees it |
| `internal/outbox` | Writes after an ack: pushes, pull requests, reviews |
| `internal/pulls` | GitHub's webhooks, pull requests, their checks and approvals |
| `internal/githubapp` | The GitHub App's tokens and API calls; `githubtest` is a fake GitHub |
| `internal/gitproxy` | The read-only git proxy for runs |
| `internal/fetch` | Dependencies for runs (D99): what fetch sandboxes run, and the results the worker keeps |
| `internal/repocache`, `internal/gitauth`, `internal/gitx` | The worker's repo cache, credentials for remotes, git helpers |
| `internal/sources` | Git servers as sources: GitHub organisations, GitLab groups |
| `internal/jira` | Jira Data Center as a source; `jiratest` is a fake Jira |
| `internal/catalog`, `internal/relations` | The service catalog; how repositories relate |
| `internal/findings`, `internal/fixer` | Findings and the judgements on them; automatic fixes |
| `internal/briefing` | `get_briefing` for laptop tools |
| `internal/memory` | Memory service on top of Mem0: scopes, review, provenance; `memorytest` is an in-memory engine |
| `internal/egress`, `internal/codeprint`, `internal/consult` | The checks for everything outbound, code fingerprints, consults |
| `internal/web` | The web tools' requests: SearXNG or Brave, Sourcegraph, pages as Markdown |
| `internal/secretbox` | Encryption of the secrets Zunft keeps in its database |
| `internal/worker` | River job workers, and what follows a fetch of a repository (`synced.go`) |
| `internal/testdb` | A throwaway Postgres for integration tests |

## Integrations as adapters

The core speaks in its own terms. Each port has a production adapter and a way to run without the integration:

| Port | What the core needs | Production | Without the integration, and in dev |
|---|---|---|---|
| **Work items** | Tasks to plan and implement | Created in the UI; from Jira Data Center labels (planned) | Work items created in the Zunft UI; a fake Jira (`ZUNFT_FAKE_JIRA`) |
| **Code host** | Repos, review requests, posting reviews, pushing branches | GitHub.com (App, webhooks) | Any git remote, or a local repository in development; review requests created in the UI (repo, base, head); reviews stay in Zunft; change sets are downloaded or pushed to the repository's remote; a fake GitHub (`ZUNFT_FAKE_GITHUB`) |
| **Metrics and logs** | PromQL, LogQL | Mimir, Loki (planned) | Off |
| **Alerts** | Alert events | Alertmanager webhook (planned) | Off |
| **Cluster** | Workloads, rollouts | Kubernetes API (planned) | Off |
| **Model** | OpenAI-compatible chat and embeddings | LiteLLM | LiteLLM over VPN, a local model, or the scripted fake |
| **Sandbox** | Isolated workspaces | Kubernetes Jobs | Docker containers, or local processes |
| **Memory** | Add and search | Mem0 server | Mem0 in Compose; an in-memory fake in unit tests |
| **Identity** | SSO | Your OIDC provider | Keycloak in Compose |

Configuration switches each adapter on or off. When one is off, its triggers, tools and outbox targets don't appear.

## How a run works

[Agent runs](../concepts/runs.md) describes a run from the outside. Underneath:

1. The orchestrator creates a run (role, briefing, scope) and queues a River job in the same transaction. The worker picks it up and starts it with the configured backend.
2. When it starts, the run gets a **run token**: valid only while the run is running and before its deadline, and only on the internal ports. It is stored as a hash and handed to the sandbox, never to the job queue; in a cluster through a Secret that belongs to the run's Job, not in the Job's own text. Cancelling or ending the run makes it worthless at once.
3. `zunft run` fetches its briefing from the runner API (`/run/v1/briefing`), clones the repo through Zunft's **git proxy** (the token travels in a header, never in the clone's config), checks out the change (`zunft-base`, `zunft-head`) and writes the harness configuration outside the repo:
   - model: Zunft's model proxy as the only provider (OpenCode's built-in catalog and other providers are off), authenticated with the run token,
   - MCP: Zunft's MCP for runs (`/run/mcp`), exposing only the role's tools,
   - instructions: the role's prompt; the harness reads the repo's guidelines (`AGENTS.md`) itself,
   - the harness's own web tools: off (OpenCode's `webfetch` and `websearch` denied); Zunft's web tools come over MCP instead (D66),
   - an `opencode.json`/`opencode.jsonc` and a `.opencode/` directory in the repo are removed, so a repo can't bring its own providers, agents or MCP servers,
   - for read-only roles (QA), the file-editing tools are off too (the `edit` permission action, which covers write and patch); the shell stays, for tests and linters.
4. It starts OpenCode headless (`opencode run --auto`). The sandbox's environment holds only the run's settings, none of Zunft's secrets.
5. The agent works in the repo with the harness's own tools (read, edit, shell, language servers, sub-agents) and calls Zunft's MCP tools for context and for the web. Every model call and tool call goes into the run's transcript (`run_events`).
6. It finishes by calling a **submit tool** (`submit_review`, `submit_result`, …). The tool accepts common slips of models (a list sent as a JSON string, a line range instead of a line) and checks the rest; every problem goes back to the agent at once, to fix and submit again. A run submits once. If the agent stops without submitting, the runner reminds it up to twice, with the exact shape of a valid call. An agent that writes the tool's arguments as its answer instead of calling the tool has the call made for it (D115): when the answer is nothing but those arguments, as one JSON object, the runner calls the tool with them on Zunft's MCP server, where they are checked like any call. What the tool refuses goes into the next reminder. The reminder's own example isn't taken, and the transcript says that the runner made the call.
7. For code changes, `zunft run` packs the diff as a git bundle and uploads it as a change set. CI checks the branch once it's pushed.
8. Results land in Zunft as findings, drafts or outbox items, and the sandbox is removed. A run that outlives its deadline (e.g. its worker died) is ended by a job that checks every minute.
9. **What follows a run's end is a job of its own** (`run_ended`, D105): checking what the run reported against the code and recording it, moving on what waited for it (the split review, the change QA reviewed, the design), starting the next sweep. Whatever ends a run queues that job in the transaction that ends it: the worker when the sandbox is done, the server when someone cancels the run, the sweep that ends runs past their deadline. So it happens for every run, also when the worker that watched it dies right after, and River tries it again when a step fails. Every step leaves alone what it did already.

Backends: Kubernetes Jobs, Docker containers, and the process backend (`zunft run` as a child process of the worker, without a sandbox) for working on the runner. OpenCode names Zunft's MCP tools `zunft_<tool>`, and the briefing and the reminders use those names.

The tools each kind of run gets are in [MCP tools](../reference/mcp-tools.md); `resultTools` in `internal/mcpserver/runs.go` adds the ones it submits with.

## Model proxy

Every model call from a run, and from Mem0, goes through an OpenAI-compatible endpoint in the server: `/llm/v1` on its internal port, which the ingress never routes to. OpenCode treats it as an ordinary OpenAI-compatible provider: the runner sets its URL as the base URL and the run token as the API key. The proxy forwards each call to LiteLLM with Zunft's own key, which callers never see.

**One limit across all replicas.** Every server replica runs the proxy, so a run or Mem0 can use any of them. The replicas share one gate in Postgres, so the limit and the hard cap hold for Zunft as a whole (D61):

- Each chat call that waits for a slot or holds one is a row in `llm_slots`, with its priority.
- Slots are handed out under one advisory lock: whichever replica holds it gives free slots to the waiting rows with the highest priority, oldest first, on any replica.
- A waiting call moves up one priority class every 30 seconds (`AgingStep`), so a sweep call ranks with alerts after 2.5 minutes. Without it, low-priority calls could wait behind the others indefinitely, and OpenCode gives up on a call that gets no first token for 5 minutes: on 2026-12-08 that failed four Indexer runs in a row, retried for 20 minutes each. The runner also sets the provider's `headerTimeout` to 20 minutes, so a call waiting at the gate isn't given up while it waits. The waiting moves the run's deadline (D84), up to three times its time limit.
- The adaptive limit is one row (`llm_gate`). When a call finishes, its replica updates the limit under the same lock.
- Waiting replicas wake on a Postgres notification, or by polling once a second if one is missed.
- A replica refreshes its rows every few seconds. If it dies mid-call, its rows expire after a minute and the slots come free.

This costs a few database round trips per call: milliseconds, against calls that take seconds.

```
OpenCode in a run pod, or Mem0
   │  POST /llm/v1/chat/completions   (API key = run token or service token)
   ▼
Zunft model proxy (any server replica)
   1. Identify       token → caller and priority; for runs: is the run still active?
   2. Wait           priority queue, adaptive limit, hard cap
   3. Budget         does the run have tokens left?
   4. Normalise      set the model; ask for token usage in the stream; thinking under the server's name
   5. Forward  ────────────────────► LiteLLM (Zunft's key) ──► Qwen
   6. Stream back    to the caller as it arrives
   7. Record         tokens, wait, time to first token, duration, errors
                     → limiter, metrics, llm_calls; for runs also the transcript
```

| Step | What it does | Why it matters |
|---|---|---|
| Identify | Maps the token to a caller and a priority: Mem0's service token; the worker's token, derived from `ZUNFT_SECRET_KEY`, for its own calls such as reading finished Jira issues (lowest priority, as `service/indexer`); and run tokens, refusing calls from runs that have ended or been cancelled. | Cancelling a run in the UI stops its model use at once |
| Wait | Chat calls queue by priority (below). The adaptive limit decides how many run at once, never above the hard cap. Embeddings don't take a slot: they are short and run on their own model. | Zunft never takes more than its share of Qwen, and urgent work goes first |
| Budget | Counts each run's tokens from the usage figures and refuses further calls once the run's budget is used up | A looping agent can't burn the GPUs |
| Normalise | Sets the model name to the configured one, asks for token usage in streamed answers, and puts the thinking in earlier answers under the name the model's server streams it by, once an answer has shown it (D118). Everything else passes through unchanged. | Callers can't pick another model, Zunft always gets exact token counts, and a model working through tool calls reads the thinking that led to them: OpenCode sends it as `reasoning_content`, Ollama reads only `reasoning` |
| Forward and stream | Passes the answer through as it streams. If the caller hangs up, the call to LiteLLM is cancelled. | Harnesses behave exactly as they would against LiteLLM |
| Record | Records tokens and timings per call (`llm_calls`, kept 90 days) and feeds errors and slow calls back into the limiter. A caller that gives up while waiting for a slot is recorded too, as an error with its wait. Prompts and answers aren't kept there: Mem0's prompts contain people's personal memory. Run transcripts go into `run_events`. | The capacity page, metrics, and the input the adaptive limit needs |

**Priorities**, highest first (`internal/llm/limiter.go`, `rolePriorities` in `cmd/zunft/wiring.go`): alert investigation (planned), Mem0's fact extraction (an engineer's tool waits for it), QA runs and the egress judge, Architect, Engineer and Compactor runs, work organizer jobs (unused), and Indexer and Auditor runs with the worker's own calls.

**The adaptive limit** uses the AIMD algorithm from go-concurrency-limits; the priority queue around it is Zunft's own, since the library has none. It starts at `ZUNFT_LLM_START_CONCURRENT` (2) when the gate is first set up, and is kept across restarts. It adds one when a call was fast while every slot was busy, and halves when a call fails, is rate limited, or is slow: its first token takes longer than 10 s, or its output comes slower than 15 tokens per second. It never exceeds the hard cap (4 by day, 8 at night). When the cap drops in the morning, the limit drops with it.

**The scripted fake model** (`ZUNFT_LLM_URL=fake`) runs inside the proxy: chat answers from a script, Mem0's extraction input kept as one fact, and embeddings computed from words, so texts that share words are similar. Zunft then works without any model, for UI work and CI; it says nothing about answer quality.

**Why not let runs call LiteLLM directly?** LiteLLM can cap a key's parallel requests and spend, but it knows nothing about runs or priorities. It can't put an alert investigation ahead of a sweep, back off when Qwen slows down, stop a cancelled run, or link a call to a run's transcript. Doing this in Zunft also means runs and Mem0 hold no LiteLLM credentials, OpenCode needs no plugins, and runs need no network destination besides Zunft.

**What it isn't:** a second gateway. LiteLLM still does the model routing. Engineers' laptops may keep talking to LiteLLM directly, or use the model through Zunft's [model endpoint](#the-model-through-zunft), which calls this proxy. The proxy is a few hundred lines of Go: the standard reverse proxy, the limiter library, token counting and the call records.

## The model through Zunft

A person's harness can use the internal model through Zunft (D116): `/v1/chat/completions` and `/v1/models` on the server's public port, OpenAI-compatible, with a personal token as the API key. `internal/chat` answers each call:

| Step | What happens |
|---|---|
| Identify | The personal token names the person. Zunft's tools act as that person: their own memory counts, nobody else's |
| Decide | A call for the model `zunft` that brings tools of its own gets Zunft's tools. Any other call (the internal model by its own name, a session's title, a summary) goes to the model proxy as it is |
| Put back | Each answer in the conversation that carries Zunft's line is replaced by the model calls and tool results it stood for (`chat_rounds`), so the model reads the conversation it had |
| Offer | Zunft's tools are added to the harness's (a tool of the harness's with the same name wins), and a paragraph goes at the end of the system prompt: that the harness's own tools still do the work on the person's machine, what Zunft's are for, and the list of repositories Zunft knows. Everything else in the request reaches the model unchanged |
| Loop | The model answers. Its text and thinking stream to the harness as they come, and so do its calls of the harness's tools, piece by piece. Every other call is held back and answered by Zunft when the answer is complete: its own tools run, and a name the model got wrong gets the name it likely meant, or the list of tools there are when none is close; the server logs the wrong name. The results go into the conversation, and the model is called again: at most `ZUNFT_CHAT_LOOKUP_ROUNDS` (25) times a call. Past the last round the tools are gone: the first denied lookup tells the model to answer with what it found, what it could not check and the one question that would let it finish, the call after that carries an explicit instruction to do so, and one after that has its answer closed for it. A reply with nothing in it is asked for once more |
| Hand back | An answer that calls one of the harness's tools ends the call: the harness runs its tool and calls again. So does an answer without calls |
| Keep | If Zunft's tools ran, the model's answers (with its thinking) and the tools' results of this call are stored under the reference in the answer's line |

**The model's thinking goes back with its answers** (D118), under the name its server streams it by: `reasoning` for Ollama, `reasoning_content` for vLLM and LiteLLM. Zunft's own rounds keep it, and the model proxy renames the thinking a harness sends back under the other name, for every call, agent runs included. A model working through tool calls needs the thinking that led to them: gpt-oss without it writes calls as text and gets tool names wrong. Chat templates drop the thinking of answers before the last question, so it costs nothing once an answer is done.

**The tools** are Go functions with fixed arguments, in `internal/chat/tools.go`: the briefing, memory, repository summaries (listing them all without words), the service catalog, Jira (only while a project is connected), suggesting a case, and the repositories' code. `search_code` without a repository searches all of them, six at a time, a few lines from each. No shell runs, so there is no sandbox. A tool's refusal ("no file `nope.go` in this repository") reaches the model as the tool's result; a tool that breaks tells the model only that the lookup failed.

**Code** is read from the worker's clones (the repo cache) at the default branch, with `git ls-tree`, `git show` and `git grep` (`internal/coderead`). The clones are the worker's and the loop runs in the server, so the worker serves the three reads on its internal port (`/code/v1/`) and the server asks it at `ZUNFT_RUN_GIT_URL`, with a token both derive from `ZUNFT_SECRET_KEY`. `zunft dev` reads them in process.

**What the harness sees** is one answer of the model. While one of Zunft's tools runs, a line goes out in the model's thinking (`reasoning_content`). Before the next text or call, one line in the answer says what the tools did since the last text, with the reference:

```
> Zunft searched the team's memory for “retry”; read billing-api: internal/retry.go. (ref zk3vq7pxea2c)
```

The model never reads that line: it is taken out when the conversation comes back, whether the rounds are still kept or not.

**A suggested case** is a row in `case_suggestions` and a link (`/work?suggestion=<id>`). The UI reads the suggestion (the person's own only) and opens *New case* filled in; opening the case is the usual API call, made by the person.

**The gate** doesn't apply: a person's call takes no slot and doesn't move the limit (the caller's `Ungated`). The proxy records it like every call, as `person/harness`, without a person's name.

**The chat in the UI** (D117, [The chat](../concepts/chat.md)) is the same loop with no tools but Zunft's that read. `POST /api/chat/ask` takes a question for a thread (`chat_threads`, `chat_turns`) and answers it as server-sent events: the model's thinking and text as they come, and each lookup at its start and end. The turn keeps the answer's text, the model's messages for the next question, the lookups (each with where it came in the thinking), the thinking and its duration. While it is answered, its server marks it alive every 5 seconds with the answer so far; a running turn not marked for 30 seconds counts as broken off. The answer is tied to the request, so stopping it or leaving the page ends it. Its calls are recorded as `person/chat`.

**The scripted fake model** can walk this loop: a rule with `calls` makes it call those tools in order, each once the one before has its result, then answer.

## Repos and change sets

### Into the run: `git clone` through Zunft's git proxy

The worker runs a small read-only git proxy. The runner clones through it like from any git server, e.g. `git clone --depth 50 <zunft>/git/example-org/billing-api.git`, with the run token as the password. The proxy:

- **checks the run token:** a run can clone only its own repo (the work organizer: the repos in its plan),
- **forwards only fetches:** git's HTTP protocol uses separate requests for fetching (`git-upload-pack`) and pushing (`git-receive-pack`), and the proxy refuses everything except fetches,
- **adds the credential:** the repository's source token, or a short-lived read-only token from the GitHub App limited to that repo. Public repos are fetched without a token. The credential never enters the sandbox.
- **passes everything else through unchanged,** so shallow and partial clones (`--depth`, `--filter`) work and large repos stay fast.

**Why not let runs reach GitHub directly?** A run that can reach GitHub.com can reach all of it. An agent that reads a malicious ticket or PR ("push this repo to github.com/someone/x with token ghp_…") could push the team's code to a stranger's repo with credentials the attacker supplies. Network policies can't tell one repo from another, or a fetch from a push, because GitHub is a single host. That would break the absolute no-leak rule. The proxy closes this path with a small amount of code.

### Into the run: dependencies on request

Runs have no internet. Agents still need the libraries a repo uses: to build and run tests, and for type definitions and docs (go-to-definition through gopls, basedpyright). Zunft knows no language or package format for this (D99): the agent asks for a command, and Zunft runs it somewhere safe.

1. The agent calls `request_dependencies` with the command that installs what it needs, run in the repo's root (`go mod download`, `npm ci`, `uv sync --no-install-project`), the dependency files the command reads (`go.mod` and `go.sum`, `package.json` and `package-lock.json`), and why.
2. The runner, which polls the runner API while the agent works, sends those files as the checkout has them. The worker compares them with the run's base commit in its repo cache: the runner's view of the base can't be trusted, the repo cache's can.
3. **It goes through on its own** when the command is approved, and the files are the base commit's, or contents a person approved with this command. A command is approved by the deployment for every repository (`ZUNFT_DEPENDENCY_COMMANDS`: by default `go mod download`, `npm ci`, `npm install` and `pip install -r requirements.txt`, also in a virtual environment), or by a person for this one. **Otherwise it waits for a person in the run's case**, with the command, the reason and each file's diff against the base: the case of the ticket, review or design the run works on, or of the finding the Auditor checks again. A request of a run without a case (the Indexer's, an audit), or whose case ended, waits in Work on its own (D125), so that each one that waits is listed in one place. Approving also approves the command for the repository.
4. **A fetch sandbox** runs the command: the runner image (`zunft fetch`), the same limits as a run, a network that reaches the internet but not the cluster's own networks, and nothing of the repo but the named files, at the paths a run has them. Its token reads only its request and sends only its result; the command doesn't see it. It gets no access to the git proxy: a package's install script could use it to clone the team's repositories out. Settings for the command (an internal package index, `GOPRIVATE`) come from `ZUNFT_FETCH_ENV`; install scripts can read them.
5. It sends back everything the command wrote or changed under the home directory, as a tar: `repo/…` for the checkout, `home/…` for the rest (module caches, `node_modules`, a virtualenv, updated lock files). The runner image keeps tools' downloads under the home directory (Go's `GOPATH` too, and what pip installs outside a virtual environment, in `~/.local`). The worker keeps the result, named by the repository, command, files and runner image, up to `ZUNFT_FETCH_CACHE_GB`: the same request again needs no fetch.
6. The runner downloads it from that worker and unpacks it into the run: nothing outside the checkout and the home directory, nothing into `.git` or the run's own directory (the harness's configuration), never through a symbolic link. New files in the checkout that git doesn't ignore, other than the files the request named, go into `.git/info/exclude`, so a vendored directory doesn't end up in the change; the agent adds one that belongs with `git add -f`.
7. **The run doesn't wait for a person.** The tool waits only while a request goes through on its own and is fetched. When a person must decide, it answers at once: an Engineer finishes what it can, commits and submits, and its change set is *paused* (its commits are uploaded, unchecked). Once every decision on the run's requests is in and the approved ones are fetched, Zunft starts a new Engineer run on the ticket that continues it: from the paused change's commits, told what was decided, with the approved dependencies unpacked before the agent starts. Other roles carry on without the dependencies and say so.
8. **Before the agent starts**, the runner repeats the repository's last request that fetched cleanly, and a continuing run the requests of the run it continues. A repeat goes through only on its own; one that would need a person is skipped.
9. **One decision settles what it answers** (D120). Agents word the same install each in their own way, and every run files its own request, so they are told the approved commands (the deployment's in the tool's description, the repository's in the prompt and in the answer to a command that has to wait) and asked to use exactly those words. A run that then asks with an approved command withdraws its own waiting request for files that command covers. An approval also approves the repository's other waiting requests for the same command that then need no one, and *replaces* those for other commands whose files it covers: they aren't run, their runs are told the approved command, and a paused Engineer task continues once it is fetched. A rejection also rejects the identical waiting requests, and is remembered: the same command with the same files is rejected at once in later runs, with the person's reason. Both hold until an engineer takes them back on the repository's page (D123): an approved command is removed from `dependency_commands`, a rejection is marked forgotten.

**Why the agent can't leak through it:** the command and the files are what leaves, and both are either merged code, a command a person or the deployment approved, or a diff a person approved. That is why the match on the command is exact, and why unchanged files alone aren't enough: a command is free text from the agent, and could carry what it read, or send a file it names. The deployment's commands take nothing from the agent but the files. The fetch sandbox holds no code, no credential but `ZUNFT_FETCH_ENV`, and can't reach Zunft's internals. Third-party install scripts run there with internet, as they do in CI, but see only the dependency files.

### Out of the run: the new commits as one file

1. The runner checks out `zunft/<ticket>-<words of its title>` from the ticket's base and sets the bot as author and committer (`ZUNFT_GIT_AUTHOR_NAME`, `ZUNFT_GIT_AUTHOR_EMAIL`). The agent commits there and finishes with `submit_result`: a summary, or a question when it can't go on without a decision. A question's commits are uploaded too and kept unchecked; an engineer's answer, in the case, the task or Work, starts a run that continues from them with the question and the answer in its briefing (D100), as a run whose dependencies waited for a person continues once they're decided (D99).
2. After the submit, the runner commits what the agent left uncommitted, moves the agent's commits onto the run's branch if it switched branches, and packs only the new commits into a git bundle (`git bundle create change.bundle zunft-base..zunft/…`). It uploads the bundle as a change set. Zunft keeps the bundle in Postgres, at most 10 MB (`ZUNFT_CHANGE_SET_MAX_MB`).
3. The worker checks it before anyone sees it, in a fresh partial clone of the repository:
   - it must build on the commit the run started from,
   - it must contain exactly the run's branch,
   - gitleaks must find no secrets in the lines it adds; a finding names the rule and the file, never the secret.

   It stores the diff and the changed files for the UI, and notes the outcome in the run's transcript: ready, or rejected with the failed checks.

   **Where a task stands is said in one place (D135).** It is never stored: `pipeline.Task.Standing` works it out from the task's latest run, what that run handed in, the push of that change and its pull requests. The board shows it. The two decisions on what a case's tasks do together ask the same rules: QA starts once no task is still on its way to Review (`pipeline.ReviewsMayStart`, D113), and a push is proposed once none is still on its way to Ship (`pipeline.PushMayBeProposed`), under the case's lock, from the rows `engineer.CaseTasks` reads. Both the board and these go through one mapping of the Engineer's records (`taskOf`), and a test walks a fix across the board and compares the two at every step. What the run handed in counts before the run's own status: a run that still winds down after its change was checked doesn't keep the case's reviews from starting.

   A task moves back only when a run is started on it again, and that run stores why (`runs.reason`): failed checks, a branch that can't merge, QA's request for changes, an answer, a decision on dependencies, or a person who started it again. Such a run is in Implement, and its change goes through Review and Ship like any other. A task with an open pull request doesn't hold the case's other tasks back meanwhile (D98, D127).

   **A change set's status changes in one place.** `internal/engineer/moves.go` holds the table of moves (pending → checking, empty or missing; checking → rejected, reviewing or ready; reviewing → ready or revised; a question or a paused change → continued) and the one function that makes them, on one SQL statement. A test fails when another statement sets the status.

   **One repository per task (D112):** the related repositories the run reads are checked out next to its own, for reading. The runner uploads only the task's repository. It also names the related repositories the agent changed anyway (files left changed, or commits), and the Engineer names what another repository needs when it submits (`elsewhere`). Neither change is kept: for each, the Architect plans a follow-up design in the same case, with one task, in that repository. Nothing is planned where the case has work in that repository already, which is most likely the plan's other task.
4. The UI shows the diff. To try it locally, an engineer downloads the file and runs `git fetch cs-42.bundle zunft/…:zunft/…` in their own clone.
5. A change set that passed its checks goes to QA (D102), then becomes an outbox item in its case; a newer one for the same ticket supersedes it. After the ack, the outbox pushes the branch from the repo cache to GitHub with the App's write token. A person opens the pull request, from a form the outbox fills in (D124); its body names the other repositories that have tasks in the same case (D112). Without GitHub, it pushes to the repository's own remote.

**Pushing:** to the repository's own remote: only `zunft/` branches, replacing an earlier push of the same branch, and only if the bundle's branch is still at the commit Zunft checked. Up to three attempts; a failed push can be acked again.

**Merge conflicts (D133):** a sweep merges each open pull request of a task into its repository's default branch once a minute with `git merge-tree --write-tree`, from the repo cache, and records the files both sides changed in the same place. A head that conflicts and that Zunft itself pushed last starts one Engineer run which rebases the branch onto the current default branch: the runner replays the branch's commits with `git rebase --onto` and stops at the first conflict, and the Engineer resolves the marked files and continues the rebase. The change set it makes goes through the checks, QA and the ack like any other, and is pushed with `--force-with-lease` keyed to the head that conflicted, so never over a commit someone else pushed. The pull request is told on GitHub when a fix starts — as it is when CI fails (D97) — by one notice comment per pull request, which later looks edit in place: a new failure or a new conflict never adds one, and the comment is updated when the checks or the conflict clear.

**The App and pull requests:** the GitHub App signs its own JWTs and asks GitHub for an installation token per repository: read-only (contents, metadata, pull requests, checks, actions, statuses) for the repo cache and the git proxy, and one that can write (contents, pull requests) only in the outbox after an ack. Where the App isn't installed on a repository, fetching falls back to the source's token. Where it's installed on an organisation, Zunft also lists that organisation's repositories through it, so its source needs no token (D128). After pushing, the outbox leaves the pull request to a person (D124). It stores the address of GitHub's compare form for the `zunft/` branch and the task's base (the default branch if the base is a commit), filled in with the task's title and a body. The body follows the repository's pull request template when it has one, read once through the App (GitHub's precedence: `.github/pull_request_template.md`, `.github/PULL_REQUEST_TEMPLATE.md`, the first `.md` in `.github/PULL_REQUEST_TEMPLATE/`, then the root and `docs/` copies): Zunft's task, the case's other repositories, what the Engineer did and the tests go under the first heading whose words claim each, a checkbox is checked only where the change's evidence covers it, and the task's link and the acking engineer end the body. Without a template it is today's own body: the task's description, the Engineer's summary, the test result, a link to the task in Zunft and the engineer who acked it. Either way it is cut to what an address holds (`outbox_items.open_pull_url`): first the whole template at the shrinking rooms, then the template's headings alone, then the own body. The case shows it as a decision, *Open the pull request*, and whoever submits the form is the pull request's author. When a `pull_request` event names a head branch Zunft pushed for a task, in the repository itself and not in a fork, the pull request becomes the task's and the decision is gone; QA doesn't review it again while its head is the commit it reviewed before the ack. With `ZUNFT_GITHUB_PULL_AUTHOR=app`, the outbox opens a draft pull request with that body itself, as the App's bot (D34). Either way, a later approved change of the same task replaces the branch and says so in a comment on the open pull request; a fix for failing checks and a rebase are told in the notice Zunft keeps there instead (D141). The task's page shows the pull request. `zunft dev` with `ZUNFT_FAKE_GITHUB` serves a fake GitHub (`internal/githubapp/githubtest`) that checks the App's tokens like GitHub, serves git through `git http-backend`, and signs webhooks.

The run itself can never push: the proxy refuses pushes, and every write goes through the outbox anyway (D14, D140).

### Repo cache

The worker keeps its own clones on its PVC. It uses them for repo summaries, the code index and code fingerprints, for checking change sets, and for pushing after an ack. Runs never touch it.

A bare clone per repository with every branch and tag, fetched every 10 minutes (`ZUNFT_REPO_SYNC_INTERVAL`) and on demand from the catalog, which shows when each was fetched and at which commit. Checking and pushing a change set happen in a temporary clone that shares the cache's objects, so they add nothing to it; reading a run's `go.sum` reads the cache. In the chart, the cache is an `emptyDir` unless `worker.repoCache.persistence` asks for a volume claim.

## Key flows

### PR review (QA)

1. GitHub sends a `pull_request` webhook. The server checks the signature and stores the event and a River job in one transaction.
2. The worker records the pull request and makes it a review request at its head commit. The briefing is built and the change counted: one run, or a [review in parts](../concepts/large-reviews.md).
3. The run works as above and ends with `submit_review`.
4. The review becomes an outbox item, a decision in the review's case.
5. An engineer edits and acks it. A River job posts it to GitHub as `zunft[bot]`, naming the engineer. Every step goes into the audit log.

Without GitHub, an engineer creates the review request in the UI (repo, base, head), and the review stays in Zunft, ready to copy.

**Reviews of pull requests:** the server takes GitHub's webhooks at `/webhooks/github`, checks the `X-Hub-Signature-256` signature with `ZUNFT_GITHUB_WEBHOOK_SECRET`, and stores pull request, review and check events with a job, once per delivery; they're kept 30 days. The worker records the pull request and, when a person's pull request is opened, reopened, marked ready for review or pushed to, makes it a review request at its head commit, one per pull request (D96, D146). When QA's review is done, posting it waits in the review's case, where an engineer can change it; a newer review of the same pull request supersedes it. After the ack, the App posts it as a comment review at the reviewed commit: comments on lines of the diff inline, the others in the text, all in the text if GitHub refuses a line. *Review again* reviews the pull request's current head.

**How it looks (D147; `internal/gfm`):** the notices, the comment for a new version of a change and QA's review are built from the same few pieces: a headline with one emoji (`gfm.Title`), a line of steps of which one is under way (`gfm.Steps`), a bar for a review in parts (`gfm.Bar`), a box for what waits for a person (`gfm.Important`, GitHub's alert, which older GitHub Enterprise versions show as a quote), folded text (`gfm.Fold`) and small print (`gfm.Small`). Only what GitHub renders in a comment and what still reads in the mail it sends. The one picture is Zunft's mark at work (`gfm.AtWork`, D149): an SVG with a CSS animation, kept in `docs/public/github/working.svg` and published with the docs site, whose address `gfm.Mark` is in every comment that shows it, so the file keeps its place. `pulls.moving` allows it only where the text arrives by an edit (the review that is there, a notice from its second use on) and the App lives on github.com (`githubapp.App.Public`), which fetches pictures itself and serves them from its proxy; else the headline keeps its emoji, which is also the picture's alternative text.

**Notifications (D148):** GitHub notifies a pull request's subscribers of a new comment, a new review and a push, never of an edit, and its mail keeps a comment's first text. So everything that is progress is an edit, and what people should hear of is new: the two notices once each, QA's first review, and for a rewritten review that has comments or missing tests one short comment that links to it (`outbox.reviewNotice`, `pull_requests.review_notice_comment_id`). The outbox posts the new one and deletes the one before, so there is one at most; a review with nothing to act on deletes it. If the comment can't be posted, the item fails and is tried again: rewriting the review a second time changes nothing.

**A posted review stays current (D146):** the pull request keeps which review Zunft posted, the commit it is of and its text (`pull_requests.review_id`, `review_head`, `review_body`). A review is always of its request's head: `qa.ReviewPull` starts nothing while a run or a split of the request is still to end, and a review of commits that aren't the pull request's head any more isn't proposed. A sweep each minute (`pulls.Reviews`, with the look at the checks) takes the open pull requests whose head isn't the commit under review or the commit the posted review is of, starts QA on the head where nothing runs, and has the review on GitHub say where the new one stands (`pulls.reviewShown`): lines above the earlier review, which is folded, read from the request's newest run or split (reviewing, how many parts are done, failed and why, or held back in Zunft). `pull_requests.review_shown` keeps a key of what the review says, so it is edited only when that changes. When the new review is proposed and one is on GitHub, the outbox acks the item itself (`outbox_items.auto_acked`) and `postReview` rewrites the review's text through the API instead of creating one, with every comment in the text.

### Change set (Engineer)

After the ack, the outbox pushes the branch `zunft/<work-item>-<slug>`, and a person opens its pull request (D124; with `ZUNFT_GITHUB_PULL_AUTHOR=app`, the App opens a draft). Without GitHub, it pushes to a configured git remote, or the engineer downloads the bundle and runs `git fetch` on it.

**CI feedback (D97, D126, D127):** a job every minute lists the open pull requests of tasks whose checks are due for a look: 3 minutes after the last look while the checks changed within the hour or check runs still ran, 15 minutes within a day, else an hour (`pull_request_check_looks`). `check_run` and `check_suite` events that complete on the head of such a pull request, and `status` events that aren't pending (those aren't stored), queue a look a minute later as well (one waiting look per pull request and commit). The look lists the latest run of each check run and the latest commit status of each context with the App's read-only token. While check runs still run it changes nothing. Otherwise it writes what the checks say now over what it knew of the commit (`pull_request_checks`): failed, with the failed checks, their summaries (a commit status's line of description) and, for GitHub Actions, the last 12 KB of the job's log, without timestamps; pending, while nothing failed and commit statuses haven't reported, which are named; else passed. A failure whose job wasn't run again keeps the log read first. What failed before stays in a record that fails no more. A record counts for its commit: a pull request with a newer one waits for CI again. When a failure is gone, a fix whose run (or a run that continues it) is queued or running is stopped and the record can start a new one; a finished fix keeps its outbox item, marked, which the outbox doesn't ack on an approval (D98). A failure on the commit Zunft pushed last starts an Engineer run on the ticket whose briefing checks out that commit on the ticket's branch and lists the failures; its bundle holds only the new commits, and the outbox fetches the commit it starts from before applying it, then pushes with `--force-with-lease` on that commit, so it never pushes over someone else's.

**Pushes without an ack (D140; `outbox.autoAck`):** when the push of a change is proposed, the outbox looks whether it is a fix for a pull request's failing checks or a rebase of its branch: the chain of runs the change comes from leads to a `pull_request_checks` or a `pull_request_conflicts` record (`engineer.ChecksFixed`, `engineer.Rebased`), also through a run that revised it for QA. It then asks GitHub with a read-only token whether the pull request is open and still at the commit the change goes on top of. For a fix, a check must still fail there. For a rebase, every commit on the branch must be Zunft's (`engineer.OnlyZunftPushed`): the head is a change Zunft pushed, and so is each commit a change went on top of, back to the one that made the branch. Then it acks the item itself (`outbox_items.auto_acked`), at most 3 times per pull request, fixes and rebases together (`pull_requests.auto_pushes`). No comment is added for such a push: the notice it belongs to tells it.

**What the notices say about a push (D141):** the outbox tells `pulls` whenever the push of a fix or a rebase is proposed and waits, is carried out or fails, is rejected, sent back, replaced by a newer change or taken back (`outbox.told` at each of those, with an `outbox.PullPush`), and `pulls.pushTold` edits the notice of its kind: the one about checks for a fix, the one about conflicts for a rebase. After its first lines, every edit of a notice reads anew whether a push of its kind waits for an ack (`pulls.waiting`, from `outbox.WaitingPush`), so a look at the checks that rewrites the notice keeps the line, and it goes with the push. Why the push waits is said as things stand, from what Zunft holds: the checks pass again, the branch moved, the 3 pushes are used, or someone else's commit is on the branch. Every notice ends with the pushes of its kind that Zunft made without an ack and their numbers (`pulls.ownPushes`). The acked push of a fix or a rebase is told there with who acked it and gets no comment of its own; only a new version of the change, which has no notice, still does. `pull_request_review` events still record a person's approval, which the task shows; it no longer decides anything.

### Memory

1. OpenCode on a laptop calls `propose_memory` with the engineer's token.
2. Zunft sends the text to Mem0, which has the model extract facts from it (none, one or several). New text is compared only with facts of the same scope, to avoid duplicates. Text an engineer types into Zunft is stored as written.
3. Zunft records each fact with scope and provenance. Personal entries are usable right away. Repo, team and global entries wait in Work › To confirm as `proposed`.
4. Searches go to Mem0, which ranks all facts by meaning and keywords. Zunft then checks each hit against its own table, so an unreviewed or someone else's personal entry never reaches anyone.

### Consult

`draft_consult` → the checks ([egress review](egress-review.md#the-checks)) → Work › Needs you → an engineer answers it directly, or approves it, sends it to an external model and pastes the answer → the drafting agent reads it with `get_consult`. Consults from runs, and runs that continue with the answer, are planned.

## Data

PostgreSQL holds everything except Mem0's internals.

| Area | Main tables |
|---|---|
| Identity | `users`, `sessions` (scs), `api_tokens`, `worker_heartbeats` |
| Sources | `sources`, `repos`, `repo_docs`, `jira_projects`, `jira_issues`, `github_events`, `pull_requests`, `pull_request_checks` |
| Knowledge | `repo_summaries`, `repo_connections`, `repo_links`, `services`, `service_facts`, `repo_audits`, `findings`, `finding_checks`, `finding_judgements`, `compactions` |
| Work | `cases`, `work_items` (tasks), `review_splits`, `review_parts`, `review_requests`, `reviews`, `designs`, `design_versions`, `runs`, `run_events` (transcript, tool calls), `run_repos`, `run_web_urls` |
| Output | `change_sets`, `change_set_bundles`, `change_set_diffs`, `change_set_repos`, `outbox_items`, `dependency_requests`, `dependency_commands` |
| Model | `llm_calls`, `llm_slots`, `llm_gate`, `llm_limit_changes` |
| Memory | `memory_entries` (Mem0 ID, scope, status, provenance, expiry) |
| Egress | `consults`, `blocklist_terms`, `name_kinds`, `code_prints` |
| Audit | `audit_log`: append-only; the application's database role can't update or delete rows |
| Queue | River's own tables |

- Large blobs (bundles, transcripts) start out in Postgres with size limits, and move to object storage if they grow.
- Periodic River jobs enforce the retention periods (D25).

## Security mechanics

- **Tokens:** sessions for the UI (OIDC plus scs), personal tokens for MCP on laptops, run tokens for sandboxes. All of them are scoped and expire.
- **The API:** every operation but logout needs a session. One middleware refuses a call without one, before its input is read, so a handler can't forget to; a test walks every operation without a session. Domain errors become HTTP problems in one place too (`register` in `internal/api`): a person's mistake is a 422 with its message, never an unexplained 500.
- **Network policies:**
  - `zunft-runs` may reach only the Zunft server's internal port (model proxy, MCP for runs, runner API), the worker's internal port (git proxy, dependencies) and DNS. Run tokens work nowhere else. Fetch sandboxes (pods labelled `app.kubernetes.io/name=zunft-fetch`, D99) may also reach the internet, but not the cluster's own networks or the cloud's metadata address (`runs.fetch.egressExcept`).
  - `zunft-system` may reach only LiteLLM, Jira, GitHub.com, Mimir, Loki, the Kubernetes API, Mem0 and Presidio. Runs' dependencies come from fetch sandboxes in the runs' namespace, not from the worker (D99).
  - Mem0 may reach only Postgres and the server's model proxy, and only Zunft may reach Mem0.
  - Agents' web tools (D66) go out from the server through an egress proxy (e.g. Stripe's smokescreen): HTTPS only, no internal or cluster addresses, no model providers; the server checks the same itself. With SearXNG instead of Brave (D70), SearXNG may reach its search engines. Nothing else in Zunft reaches the open internet.
  - Nothing outside the cluster reaches the internal port (`:8071`): the ingress routes only the web port.
- **Secrets:** the GitHub App key and the Jira token are mounted only into the worker, and the webhook secret only into the server. Runs never get any of them.
- **Write separation in code:** ingestion requests read-only GitHub tokens; only the outbox executor requests write tokens.

## Observability of Zunft itself

- **Logs:** structured JSON (slog), for whatever collects your logs.
- **Metrics:** Prometheus (client_golang) on the ops port (`/metrics`), including the model-call metrics (`zunft_llm_*`): calls by outcome, tokens, queue wait, time to first token, duration, and the limit, cap, running and waiting calls.
- **Profiling:** Go's profiler on the ops port (`/debug/pprof/`).
- **Runs:** every run's transcript and tool calls are stored in `run_events` and viewable in the UI.

Development on a laptop, the tests and the repository layout are in [Develop Zunft](../guides/development.md).

## Kinds of runs

A role can do several kinds of work: the Auditor audits a repository and checks one finding again; QA reviews a person's change and one of Zunft's own. What a run does is its **kind** (D105), which follows from its role and what it's attached to (`Run.Kind()`). What Zunft knows about a kind is in one place per concern, and nowhere else:

| Where | Says per kind |
|---|---|
| `kinds` in `internal/runs/kinds.go` | The facts that need no code: the role, the prompt, the submit tool and the reminder to call it, whether it changes files, reads related repositories and gets Jira issues |
| `runs.Work`, registered by the agent's package in its `New` | The commit it starts from, its part of the briefing, how its work is started again, whether its runner uploads something, and its token budget and time limit, from the agent's settings |
| `resultTools` in `internal/mcpserver/runs.go` | The tools its agent reports and submits with |
| `followUps` in `internal/worker/ended.go` | What follows when a run of it ended |

A test next to each fails when a kind is missing: the one in `internal/agents` checks that every kind has a package that registered its work. One more checks that the roles in the API are the roles in `runs.Roles`.

**Every result is stored through `runs.Submit`.** It refuses a run of another kind, marks the run submitted and stores the result in one transaction, and writes the entry in the audit log, so "submitted" means the same for every agent. A test fails when other code marks a run submitted.

**Each agent's package has its own settings.** `runs.Config` holds only what every run shares: the backend, the model, the token budget, the commits' author. What one agent's runs need is a `Config` in that agent's package (`qa.Config`, `engineer.Config`, …), which only that package reads, and `agents.Config` is all of them together. A kind's limits are registered with its work (`runs.Work`: `Tokens`, `Time`), so the core starts a run of any kind without knowing whose time limit it gets. The defaults are in `internal/config` and nowhere else: it refuses a time limit of 0 at start, and the agents take what they are given. A test fails when a setting an agent declares isn't filled from the configuration.

**Why a run was started is stored with it** (`runs.reason`, `enum.RunReason`). An Engineer run on a task does its work from the start, fixes failed checks, rebases a branch that can't merge, goes on from an earlier run's commits after a decision on dependencies, an answer, or QA's request for changes, or goes on from the task's commits with a person's input (D136). The code that starts the run says which, and the run's starting commit and briefing follow from that.

**A person's input sends a task back** (`outbox.SendBack`, `engineer.SendBack`, the table `work_item_inputs`). The outbox does its part under the case's lock: it refuses while a push is being carried out, withdraws the pushes that wait, and names the change that is on the server. The Engineer's service stops the runs at work on the task, cancels the dependency requests of the task's runs that nobody decided yet, moves the change the input replaces to `continued`, and queues the run: from the pushed branch's head, from the commits of the task's latest change, or from the task's base. A change that starts on a pushed branch is pushed with a lease on the commit it started from, and so is a change that revises it (`engineer.PushedFrom` follows the runs it continues); the same now holds for a revision of a checks fix or a rebase.

**A push that is refused because the branch moved** (D137; `outbox.Moved`, `engineer.CarryOver`, `outbox_items.moved_to`). The pusher asks the remote where the branch is, fetches it into the repo cache, and the item fails at once with that commit recorded; a refusal with the branch still in place is the server's own and is retried like any error. For a change that goes back to a person's input, the outbox then starts an Engineer run with the reason `moved`: it continues the run whose change couldn't be pushed, starts on the branch's new head, and its briefing carries `rebase` (that change's head) and `rebaseFrom` (the commit it starts from). The runner fetches the change's bundle and replays exactly those commits onto the head (`git rebase --onto`), stopping on a conflict for the Engineer, as for a conflict fix (D133). The change it hands in is pushed with a lease on the new head. A person's input on a task whose latest commits were refused starts the same way. A run that fails at it is repeated for the same reason. The runner removes a repository's harness configuration only after these steps, so neither a continued change nor a replay can bring one back.

**Every push to a branch Zunft pushed before has a lease** (D138; `outbox.pushedLast`). A change that starts on the branch carries its own, as above. Any other is the task done again from its base, started by a person or by the retry of a failed run: it replaces the branch, and its lease is the head of the task's last push that was carried out. So it replaces what Zunft pushed and nothing else; where the branch is gone, it is pushed without a lease and makes it anew. Refused, it fails with the commit recorded like any moved branch, and isn't replayed: it doesn't start on the branch.

**A push that waits for an ack is checked against its branch once a minute** (D139; `outbox.TakeBackMoved`, run by the `qa_sweep` job). For each pending push with a lease, grouped by repository, the pusher asks the remote where the branches are (one `git ls-remote` per repository). A branch at another commit than the lease means someone else pushed: the item becomes `withdrawn` with the reason and `moved_to`, and `engineer.CarryOver` is called as after a refused push, so a change that goes back to a person's input starts its `moved` run at once. Any other change stays `ready` and unpushed, and its task stands where its pull request stands (`pipeline.Push.Moved`). A branch that is gone, and a branch Zunft pushes for the first time, are left to the push. The lease at the push stays the guard: the look only finds earlier what the push would find. A repository that can't be asked is asked again at the next look.

## One package per agent

`internal/runs` is the core every run shares, and knows no agent. Each agent's code is a package of its own that builds on the core (D107):

```
runs            repositories, run lifecycle, kinds, briefing, reads
 ├─ indexer       summaries
 ├─ audit         audits, checks of single findings
 ├─ compactor     checks of findings against related repositories
 ├─ qa            review requests, reviews, large reviews in parts
 ├─ dependencies  dependency requests of runs
 ├─ engineer      tickets, change sets, questions, fixes   (builds on qa, dependencies)
 └─ architect     designs                                  (builds on engineer)
```

A package depends on the core and on those it builds on, never the other way; the compiler keeps that. Where the core needs something from above, it takes a hook: the Indexer's summaries for briefings (`WithSummaries`), the dependency requests a runner repeats (`WithReplays`), the related repositories a run may read (`WithReads`). `internal/agents` makes all of them in order, and the server, the worker and the tests get them from there.

A new kind of run is an entry in the `kinds` table, its prompt, its work registered by its package, its tools and its follow-ups. A new agent is a new package with a `New` that registers its kinds, and a line in `agents.New`; the run lifecycle, the briefing, the model proxy and the worker's run handling don't change.
