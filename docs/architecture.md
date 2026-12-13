# Architecture

The concept: what Zunft is made of and how work flows through it. Parts of it are built and parts are planned; the [roadmap](../ROADMAP.md) says which, and "Built so far" notes in the docs say how far each part has come. The SRE agent, the Architect's review mode, ingestion from Mimir, Loki, Alertmanager and Kubernetes, and writing to Jira are designed but not built.

## Components

```
                     ┌──────────────────────────── Zunft (Kubernetes) ─────────────────────────────┐
 Jira DC (polled) ──►│  Ingestion ──► Context layer ──► Orchestrator ──────────────► Job queue     │
 GitHub (webhook) ──►│                      │            (briefings,                  ▲     │      │
 Mimir, Loki ───────►│                      ▼            size check)                  │     ▼      │
 Alertmanager ──────►│                   Sweeps               │ too big               │ Agent runs │
 Kubernetes ────────►│                      │                 ▼                       │     │      │
                     │                      ▼           Work organizer ── work plan ──┘     │      │
                     │                  Findings         (job file) ◄──── results ─────────┤      │
                     │                                                                      ▼      │
                     │                                        change sets, reviews,      Outbox ───│──► GitHub, Jira
                     │                                        comments, tickets        (human ack) │
                     │                                                                             │
                     │  Used by agent runs: Memory (MCP) · Guidelines · Git proxy · LiteLLM        │
                     │                                                                             │
                     │  Consults ──► an engineer answers, or: checks ──► approval ──► a model      │
                     │  Web UI: catalog · runs · findings · job files · approvals inbox · audit   │
                     └─────────────────────────────────────────────────────────────────────────────┘
 Engineers' laptops (OpenCode, Crush → internal LiteLLM) ──MCP──► memory · guidelines · briefings
```

| Component | Job | Build or reuse |
|---|---|---|
| **Ingestion** | Poll Jira Data Center, receive GitHub events, query Mimir and Loki, receive alerts from Alertmanager, watch rollouts in Kubernetes, discover the service catalog; normalise everything | Ours, on maintained Go clients: `go-github` (API and webhook signature checks) and a Jira Data Center client (or plain REST calls; Zunft needs only a small part of the API) |
| **Git proxy and repo cache** | Runs clone repos through a read-only git proxy, which adds the credential and forwards only fetches of the run's repo and of the repositories its briefing names: for the Compactor, QA and the Engineer, the repositories related to it on the map (D90, D91), which the runner checks out next to it. The worker's own clones serve summaries, checks and pushes. | Ours: a small reverse proxy for git's HTTP protocol; plain `git` for the cache |
| **Webhook receiver** | Receives GitHub webhooks, checks their signatures and queues the events. Reached through the shared ingress. | Ours (small, does nothing else) |
| **Context layer** | Store of derived state: service catalog (with engineers' corrections), work in flight, health, structure, repo summaries | Ours (Postgres) |
| **Orchestrator** | Turn triggers into tasks, estimate their size, build briefings, enqueue runs, check and execute work plans, collect proposals | Ours. Plain code, not an LLM: routing follows rules (labels, paths). |
| **Work organizer** | Split work too big for one context window into sub-tasks, keep the shared job file, merge the results ([work organizer](work-organizer.md)) | Ours |
| **Job queue** | Priorities, a concurrency limit per agent type, retries, dependencies between sub-tasks | River (Go/Postgres) for execution; dependency tracking in our own tables (no separate workflow engine) |
| **Agent runtime** | Execute agent runs in sandboxed pods | Crush, run headless, for every role; Zunft provides the tools over MCP ([technical architecture](technical-architecture.md#how-a-run-works)) |
| **Memory service** | MCP server for shared memory, with scopes and review | Mem0 on our Postgres with pgvector, see [memory](memory.md); SSO, scopes and review are ours |
| **Guidelines repo** | Coding standards, `AGENTS.md`, skills; the one source of truth | A git repo; the content is the team's |
| **Outbox** | Holds every write meant for GitHub or Jira (change sets, reviews, comments, tickets) until a human engineer acks it, then carries it out as the bot (the GitHub App and the Jira service account) | Ours. **The only component that writes to other systems.** |
| **LiteLLM** | Model gateway; **internal models only** | Brought by you: LiteLLM or any OpenAI-compatible endpoint |
| **Egress gate** | Runs automatic checks on consult questions and holds them for approval before an engineer sends them to an external model | Ours, built from Presidio, gitleaks and similar tools |
| **Web UI** | **Work** (every case, and what waits for people inside it), Knowledge (the map of how repositories relate, repositories, services, memory, Jira, findings, consults, what waits for a review), Guild (agents, runs, capacity), Settings | Ours |
| **Audit log** | Append-only record of runs, acks, memory reviews and consults | Ours (Postgres) |

## Work: cases and what waits for people

Work is organised in **cases** (D101). A case is one piece of work from its trigger to done, across agents and repositories: a task someone gives the Engineer, a finding someone (or an automatic fix) takes on, or a review of a person's pull request. Its tasks and reviews belong to it, a task can join an open case, and a case goes through stages: the audit that found its finding, then implement and ship for each task, or review and post for a review. QA reviews a case's changes together: a checked change waits until every task of the case is implemented (D113). A task is shipped once its change is on the default branch: a pull request says when it was merged; a branch pushed without one waits until Zunft sees its commit there after a fetch, or its changes where a squash or a rebase made new commits of them, or a person says it was merged (D111). Where each stage stands, and what the case waits for, is worked out from the runs, change sets, the outbox and pull requests; nothing about it is kept twice. The worker marks a case done once everything in it shipped or was decided, and opens it again when something new starts in it; an engineer can close a case with a reason.

Everything that waits for a human lands in **Work**, inside the case it belongs to:

| Decision (gate) | What the ack does |
|---|---|
| Change set (Engineer, SRE) | The outbox pushes a branch and opens a draft PR |
| Fix for failing checks (Engineer) | The outbox pushes it onto the same pull request |
| Drafted review (QA, Architect) | The outbox posts the review on the PR |
| The Engineer's question | The answer starts a run that continues the ticket ([D100](decisions.md)) |
| Dependencies an agent asked for | Zunft fetches them and the ticket continues ([D99](decisions.md)) |
| Drafted Jira ticket or comment | The outbox creates it in Jira |
| Design (Architect) | Its tickets start in the case, the Engineer on each (D103); later, the outbox also opens a PR to the docs repo |
| Large work plan | The orchestrator starts the sub-tasks ([work organizer](work-organizer.md)) |
| A finding that still holds after its case's work is merged | Nothing to ack: an engineer sends it back to the Engineer (one press: the task is written from what the Auditor still sees), asks the Auditor to check again, or closes the case (D104, D111) |

Work has four tabs: **Needs you** (each decision inside its case, next to the case's stages and tasks), **New findings** (risks no case covers yet: open a case for one, or dismiss it with a reason), **Pipeline** (every open case in the column of its earliest unfinished stage) and **Done this week**; above them, what the agents are doing right now. Each case has its page with its stages, decisions, tickets, reviews and a timeline of what happened.

Two things wait outside cases, both in Work (D106): **consult questions** from agents on engineers' laptops wait in *Needs you* on their own (a run's consult belongs to its case; a draft the automatic checks blocked waits there for its author), and **knowledge** waits in *To confirm*: proposed memory entries ([memory](memory.md)) and unconfirmed catalog links ([context layer](context-layer.md#service-catalog)).

- **Any engineer on the team** can ack.
- Each item shows exactly what will happen: the diff, the comment text, the ticket fields. It can be edited before the ack.
- One ack covers one bundle, e.g. a whole review or a whole change set (D31).
- Rejecting an item asks for a short reason, which feeds back into agent tuning.
- A finding's case ends only once the Auditor, checking that one finding again after the case's work, no longer sees it (D104).
- Before a change set of Zunft's own waits for the ack, QA reviews it; when QA asks for changes, the Engineer revises it first, at most twice (D102).
- Built so far: cases for tasks, findings (also automatic fixes) and reviews; the Architect's designs (D103); change sets (pushed as a `zunft/` branch, with a draft pull request where the GitHub App is installed), fixes for failing checks, QA's reviews of pull requests, the Engineer's questions, dependency requests, consults, memory entries, new findings and the Compactor's proposals. Jira tickets, design proposals and work plans come with their agents.

## Task lifecycle: a new feature

1. An epic in Jira gets the label `zunft:plan`. Zunft picks it up at its next poll.
2. The orchestrator builds a briefing: the epic, linked tickets, affected services, ADRs, related memory.
3. **Architect (plan mode)** drafts a design proposal internally. If it would help, it writes generic questions. An engineer answers one directly, or approves sending it to an external model and pastes the answer back. The Architect then revises the design internally.
4. An engineer reviews the design in the UI. After acks, the outbox opens a PR to the docs repo and creates the drafted tickets in Jira.
5. A ticket labelled `zunft:ready` starts an **Engineer** run in a sandbox, which produces a **change set** in Zunft.
6. **QA** reviews the change set before anyone else does; when it asks for changes, the Engineer revises it, at most twice (D102). An engineer then reviews the change set (in the UI, or by downloading it and fetching it into their own clone), with QA's review next to it, and acks it. The outbox then pushes a branch and opens a draft PR.
7. **QA** and **Architect (review mode)** draft reviews. The **work organizer** splits a large PR (by module, for example) and merges the results into one review. After an ack, the outbox posts it.
8. A human reviews and merges.
9. Once the rollout shows up in Kubernetes, **SRE** watches the affected services. If something regresses, it writes a finding.
10. What was learned along the way is proposed as memory entries, and an engineer confirms them.

## Triggers

| Source | Event | Goes to |
|---|---|---|
| Jira Data Center (polled) | Epic labelled `zunft:plan` | Architect (plan) |
| Jira Data Center (polled) | Ticket labelled `zunft:ready` | Engineer |
| GitHub.com (webhook) | PR opened or updated | QA; also Architect if it touches boundaries |
| Alertmanager (webhook, inside your network) | Alert firing | SRE |
| Kubernetes | Rollout of a service | SRE (post-deploy watch) |
| Schedule | Nightly / weekly | Sweeps |
| Web UI | Exploration or discussion request | Work organizer |
| Web UI | Manual | Any agent |
| Any of the above | Task too big for one run (size check) | Work organizer |

- Label names are placeholders.
- **Jira is polled** every 5 minutes, so Zunft works where Jira webhooks aren't allowed. Work triggered from Jira starts within about 5 minutes.
- **GitHub sends webhooks** to the webhook receiver, so PR reviews start within seconds. A nightly reconcile catches missed deliveries.

## Model routing

- Every agent run uses internal models through Zunft's model proxy and LiteLLM.
- **LiteLLM has no external models configured.**
- **No Zunft component holds credentials for any model provider.** Consults that leave the organisation are sent by the approving engineer, from their own seat with a provider such as Claude ([egress](egress.md)).
- Each agent type gets its own LiteLLM key with rate limits and budgets, which shows usage per agent type.
- **People's harnesses can use the internal model through Zunft** (D116): the same model, with Zunft's tools in reach of it. Zunft runs those tools; the harness needs no MCP server ([laptop setup](laptop-setup.md#with-the-model)).

## Capacity

Zunft is designed for a mid-size open-weight model (Qwen, about 27B) with about 120k tokens of context, shared with engineers' own tools, and that can't necessarily be load-tested before deploying. So Zunft **starts with conservative defaults and measures capacity itself** from its first day.

- Long-context runs use a lot of GPU memory for cached context (KV cache). Depending on the model's architecture and quantisation, one GPU may serve only a few near-full-context runs at the same time.
- **Engineers come first.** The same Qwen serves OpenCode and Crush on engineers' laptops. Zunft uses its own LiteLLM key with a hard cap on parallel requests, and backs off as soon as the model slows down. A person's calls through Zunft's model endpoint don't count against that cap and never wait in the agents' queue (D116).

### Adaptive concurrency

Zunft doesn't rely on one fixed number. It adjusts how many model calls it runs at once, the way TCP adjusts its sending rate:

- start low (2 calls at once),
- add one while latency stays within target (initially: first token within 10 s, at least 15 output tokens per second per request),
- halve on errors, timeouts, rate-limit responses, or latency above target,
- never go above the hard cap.

This uses an existing adaptive concurrency limiter library for Go, not a home-grown algorithm.

### Defaults

| Setting | Default |
|---|---|
| Model calls at once (hard cap) | 4 during working hours, 8 at night; adaptive below that |
| Priority order | Alert investigation > PR reviews > Engineer and planning runs > work organizer jobs > sweeps |
| Runs at once per agent type | SRE 1, QA 2, Architect 1, Engineer 1, work organizer sub-tasks 2, sweeps 1 |
| Context per run | Stop at 100k tokens, leaving room for the answer |
| Briefing | At most 30k tokens |
| Sub-task result | At most 3k tokens |
| Work plans | Ack above 10 sub-tasks; hard limit 30; one level deep; at most 2 follow-up rounds |
| Discussions | At most 3 rounds |
| Time limit per run | Reviews 60 min, SRE investigation 15 min, Engineer 45 min, work organizer job 4 h |
| Retries | 1 per sub-task, then reported as a gap |
| Sweeps | Between 22:00 and 06:00 |
| Jira polling | Every 5 minutes |

All of these are configuration, visible in the UI.

### Measuring

For every model call, Zunft records queue wait, time to first token, tokens per second, prompt and output tokens, and errors. It exposes them as Prometheus metrics and on a capacity page in the UI, per agent type. After the first few weeks, the team tunes the defaults from these real numbers.

## Deployment

- One Helm chart.
- Namespaces:
  - `zunft-system`: webhook receiver, ingestion, git proxy, repo cache, context layer, orchestrator, work organizer, memory service, outbox, egress gate, UI.
  - `zunft-runs`: agent sandboxes. Network is default-deny: they can reach only Zunft: the server (API, MCP, model proxy) and the worker (git proxy). Each pod is isolated (see [security](security.md)).
- Network:
  - Only the worker's ingestion, git proxy, repo cache and outbox may reach **GitHub.com**. It already hosts the code, and it isn't a model provider.
  - Jira Data Center, Mimir, Loki, Alertmanager and LiteLLM are internal.
  - **No component may reach a model provider.** If consults are ever sent automatically through a provider's API, the egress gate moves to its own namespace and becomes the only component allowed to reach it.
  - **One ingress** for the Web UI, Zunft's API, the MCP endpoints and the GitHub webhook path. The team secures it. Behind it, the UI, API and MCP require SSO, and the webhook path accepts only requests with a valid GitHub signature.
- Postgres with pgvector.
- SSO via your identity provider (OIDC) for the UI and the MCP endpoints.
- **Operations:** the team runs Zunft itself, with no on-call. Zunft is not on any critical path: if it's down, agent work waits and engineers work as before.

## Tech stack (decided)

Go + Postgres backend, SvelteKit UI. Details in [tech stack](tech-stack.md).
