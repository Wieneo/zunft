---
title: The full design
description: The complete concept Zunft is built toward, including the parts not built yet - observability sources, the SRE agent, the Architect's review mode, Jira writes and the full work organizer.
---

This is the concept Zunft is built toward. Most of it is built, and the built parts have pages of their own under Concepts. This page keeps the whole picture, and the parts that are designed but not built yet: they are marked **planned**. The [roadmap](../../../../../ROADMAP.md) tracks what's next.

Zunft was designed for one kind of environment: an internal open-weight model (Qwen, about 27B, with about 120k tokens of context) behind LiteLLM, Jira Data Center, GitHub.com and GitLab, and Kubernetes with Mimir, Loki and Alertmanager. Most of these are configuration or optional adapters.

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
                     │  Used by agent runs: Memory (MCP) · Guidelines · Git proxy · model proxy    │
                     │                                                                             │
                     │  Consults ──► an engineer answers, or: checks ──► approval ──► a model      │
                     │  Web UI: Work · Knowledge · Guild · Settings                                │
                     └─────────────────────────────────────────────────────────────────────────────┘
 Engineers' laptops (OpenCode → internal LiteLLM) ──MCP──► memory · summaries · briefings
```

| Component | Job | Status |
|---|---|---|
| **Ingestion** | Read the sources and normalise what they say | Git servers, GitHub webhooks and Jira built; Mimir, Loki, Alertmanager and Kubernetes planned |
| **Git proxy and repo cache** | Runs clone through a read-only proxy; the worker's clones serve summaries, checks and pushes | Built ([how](../concepts/runs.md#the-read-only-git-proxy)) |
| **Context layer** | Derived state: summaries, the catalog, the map, findings, Jira issues | Built ([What Zunft knows](../concepts/knowledge.md)) |
| **Orchestrator** | Turn triggers into runs, build briefings, check sizes, collect proposals. Plain code, not an LLM | Built for every trigger that exists |
| **Work organizer** | Split work too big for one context window | Large reviews built; the rest planned ([below](#the-work-organizer)) |
| **Job queue** | Priorities, limits per kind, retries | Built on River |
| **Agent runtime** | OpenCode, headless, in a sandbox, with Zunft's tools over MCP | Built ([Agent runs](../concepts/runs.md)) |
| **Memory** | Shared memory with scopes and review, on Mem0 | Built ([Memory](../concepts/memory.md)) |
| **Guidelines repo** | The team's standards, `AGENTS.md`, skills; the one source of truth | The team's; Zunft reads `AGENTS.md` per repository |
| **Outbox** | Holds every write for GitHub or Jira until a person acks it | Built for GitHub; Jira planned |
| **Egress gate** | Checks every outbound text; holds consults for approval | Built ([What may leave](../concepts/egress.md)) |
| **Model proxy** | One queue and limit in front of the model | Built ([Model capacity](../concepts/model-proxy.md)) |
| **Audit log** | Append-only record of runs, acks, reviews and consults | Built |

## Triggers

| Source | Event | Goes to | Status |
|---|---|---|---|
| Web UI | New case: a change | Architect, then Engineer | Built |
| Web UI | New case: a review of a branch | QA | Built |
| GitHub (webhook) | A pull request opened, reopened or ready for review | QA | Built |
| GitHub (webhook) | Checks failed on Zunft's pull request | Engineer | Built |
| Schedule, when the model has room | Repositories to summarise, audit or compact; findings to fix | Indexer, Auditor, Compactor, Engineer | Built |
| Jira (polled) | An epic labelled `zunft:plan` | Architect | Planned |
| Jira (polled) | A ticket labelled `zunft:ready` | Engineer | Planned |
| GitHub (webhook) | A pull request that crosses boundaries | Architect (review mode) | Planned |
| Alertmanager (webhook, inside your network) | An alert firing | SRE | Planned |
| Kubernetes | A rollout of a service | SRE (post-deploy watch) | Planned |
| Web UI | An exploration or design discussion | Work organizer | Planned |
| Any | A task too big for one run | Work organizer | Built for reviews |

Label names are placeholders. Jira is polled every 5 minutes, so Zunft works where Jira webhooks aren't allowed.

## A new feature, end to end

How the full design takes a feature from Jira to production. Steps marked *planned* aren't built yet; today a change starts from **New case**.

1. *Planned:* an epic in Jira gets the label `zunft:plan`; Zunft picks it up at its next poll.
2. The orchestrator builds a briefing: the ask, related tickets, affected repositories and services, related memory.
3. **The Architect** drafts a design. *Planned:* if it would help, it drafts generic questions as consults, and revises the design with the answers.
4. When Zunft finds every quote in the design, its tasks start; otherwise an engineer reviews it. *Planned:* after an ack, the outbox opens a pull request to the docs repository and creates the tasks in Jira.
5. **The Engineer** implements each task in a sandbox and hands in a change set.
6. **QA** reviews the case's changes; when it asks for changes, the Engineer revises them, at most twice. An engineer acks, the outbox pushes a branch, and a person opens its pull request (D124).
7. **QA** reviews the pull request on GitHub. *Planned:* the **Architect in review mode** reviews it for fit. Large pull requests are split and merged into one review.
8. A person reviews and merges.
9. *Planned:* once the rollout shows up in Kubernetes, the **SRE** watches the affected services, and writes a finding if something regresses.
10. What was learned along the way is proposed as memory, and an engineer confirms it.

## Planned sources

| Source | What Zunft would take | How |
|---|---|---|
| **Mimir** | Error rates, latency, saturation, SLOs | PromQL queries |
| **Loki** | Logs | LogQL queries |
| **Alertmanager** | Firing and resolved alerts | A webhook to Zunft, inside your network |
| **Kubernetes** | Namespaces, deployments, labels, rollouts, image versions | The Kubernetes API; rollouts give the deploy history without integrating CI |

With them, the **service** becomes the central entity that connects data across systems, through these links:

- ticket ↔ pull request, from ticket keys in branch names and titles,
- pull request ↔ rollout, from image versions,
- rollout ↔ alert, by service and time window,
- service ↔ service, from code and manifests (no tracing is assumed).

The catalog would also learn from the cluster: workloads and their labels, the image's source label (`org.opencontainers.image.source`) linking a workload to its repository, and Mimir and Loki label values confirming that a service's selectors return data. Guesses are marked unconfirmed until an engineer confirms them; corrections are kept as overrides that discovery never overwrites. A catalog entry would read like:

```yaml
services:
  - name: billing-api
    team: payments
    repos: [example-org/billing-api]
    jira: { project: PAY, component: Billing }
    kubernetes: { namespace: billing, deployments: [billing-api] }
    metrics: '{namespace="billing", app="billing-api"}'   # Mimir selector
    logs: '{namespace="billing", app="billing-api"}'      # Loki selector
    depends_on: [ledger-api, billing-postgres]
    tier: 1
```

**Checks across sources.** The first design had fixed rules flag problems; the Auditor replaced them for code (D81). Checks that need the planned sources remain to be built:

| Domain | Check |
|---|---|
| Delivery | A ticket in progress for more than N days with no linked pull request; epics with blocked children; tickets without acceptance criteria |
| Code | Pull requests open for more than N days; failing CI on the default branch; security alerts left open |
| Operations | An SLO's error budget burning fast; alerts that fire more than N times a week without action; services without alert rules; error rates changing after a rollout |
| Architecture | New dependencies between services; dependencies far behind; deviations from ADRs |

If most findings of one kind get dismissed, that check gets fixed or removed. If people stop reading findings, the feature has failed.

## Planned agents

### SRE

| | |
|---|---|
| **Purpose** | Investigate alerts and improve observability over time |
| **Triggers** | An Alertmanager webhook; a rollout seen in Kubernetes (post-deploy watch); a weekly observability sweep |
| **Briefing** | The alert, the affected service from the catalog, recent rollouts and pull requests, related incidents, the runbook, related memory |
| **Tools** | PromQL against Mimir, LogQL against Loki, Alertmanager and Kubernetes (read), memory (read) |
| **Output** | An investigation note per alert: likely cause, evidence, next steps. Changes to alert rules and instrumentation as change sets. Findings for noisy or missing alerts |
| **Autonomy** | Never restarts, scales or changes configuration. Its change sets go through the outbox like the Engineer's |

No tracing is assumed: dependencies come from the catalog and the code. Success: time to the first useful hypothesis, alert-rule changes merged, less alert noise.

### The Architect's review mode

Reviews pull requests that cross boundaries: API definitions, schemas and migrations, new dependencies, new services, infrastructure, detected by path rules; and ADR and RFC pull requests. It drafts a review on fit: does this belong here, does it match the team's ADRs, does it add coupling? QA covers what's inside the diff; the Architect covers what crosses boundaries, and they don't comment on the same topics. Posted by the outbox after an ack, like QA's.

### Later, maybe

- **Delivery / PM:** Jira hygiene, sprint health.
- **Docs:** keeps runbooks and READMEs in step with the code.

## The work organizer

Some work doesn't fit into one agent's context window: large pull request reviews, explorations across many repositories, architecture reviews of a whole system, design discussions from several perspectives. The work organizer splits such work across agents, keeps the shared state outside any single context, and merges the results into one proposal. [Large reviews](../concepts/large-reviews.md) are built, with the plan made by plain code; the rest of this section is planned.

```
 big task ──► organizer writes a work plan ──► orchestrator checks limits ──► parts run in parallel
                  ▲                                                          (fresh context each)
                  │ follow-ups (bounded)                                            │
                  │                                                                 │ structured results
              Synthesis ◄──── job file (Postgres) ◄────────────────────────────────┘
                  │
                  ▼
       one proposal for people
```

1. **Plan.** The organizer (your model) writes a **work plan**: a small graph of parts, each with a goal, a scope, the role that does it, a briefing recipe, an output format, a token budget and its dependencies.
2. **Check.** Plain code validates the plan against hard limits: the number of parts, one level deep, a total token budget, each scope fitting its budget (counted, not guessed). Plans above 10 parts wait for an ack; engineers can add or remove parts there.
3. **Fan out.** Parts run as ordinary runs, each starting with a fresh context: the job's running summary plus its own scope.
4. **Report.** Each part returns a structured result with a size limit (e.g. 3k tokens): findings, facts with evidence links, open questions, confidence. Never its transcript.
5. **Merge.** A synthesis run merges the results, resolves or flags contradictions, and writes the answer, in levels if the results don't fit into one context.
6. **Follow up.** Synthesis may ask for more parts for open questions, within a fixed number of rounds (e.g. two).
7. **Deliver.** One proposal for people: a review, a report or a design. The job file is kept as a record.

| Work | Split by |
|---|---|
| **Large pull request review** | Units of change that belong together: package, commit or concern, never arbitrary chunks. A final pass checks how the parts interact |
| **Exploration** ("how do our services handle auth?") | Service or repository; synthesis builds the picture and a map of the differences |
| **Architecture review** | Perspective (data model, APIs, failure modes, security, operability) × service |
| **Incident analysis** | Signal source and time window; synthesis builds the timeline |
| **Design discussion** | Roles, in rounds (below) |

**Discussions.** If every participant read the full transcript, a discussion wouldn't fit into one context either. Instead, each round every participant (Architect, SRE, QA, Engineer) reads the current summary, not the transcript, and adds arguments, concerns and options as structured entries with evidence. After each round the organizer rewrites the summary: positions, agreements, disagreements. It stops after a fixed number of rounds (e.g. three), or earlier if a round adds nothing. The output is options, trade-offs and a recommendation, with dissenting views recorded. People decide.

**Rules.** The plan is data, executed by plain code. Results travel between agents, transcripts don't. Links, not contents. Coverage is explicit: what a failed part didn't cover is named. Parts have the same permissions as every run: they only propose.

## Writing to Jira

*Planned:* agents draft tickets and comments (the Architect's tasks, a finding as a ticket, the Engineer's question on its ticket), and the Jira service account creates them after an ack, through the outbox, like everything else that leaves Zunft.

## Capacity defaults

The design's starting points; the built ones are settings ([configuration](../reference/configuration.md)):

| Setting | Default |
|---|---|
| Model calls at once (hard cap) | 4 during working hours, 8 at night; adaptive below that |
| Context per run | Up to the model's window; briefings a fraction of it |
| Time limit per run | Indexer 30 min, Auditor, Compactor and Architect 45 min, QA 60 min, Engineer 90 min; *planned:* SRE investigation 15 min, work organizer job 4 h |
| Large reviews | At most 10 parts, 3 at once, 10M tokens together |
| Work plans | *Planned:* ack above 10 parts; at most 30; one level deep; at most 2 follow-up rounds; discussions at most 3 rounds |
| Retries | A failed run an hour later, at most 3 times |
| Jira polling | Every 5 minutes |

## Deployment

- One Helm chart; Zunft in its namespace, agent runs in `zunft-runs` with a default-deny network policy ([Deploy](../guides/deploy.md)).
- Only the worker reaches GitHub, which already hosts the code. Jira, the model gateway and, planned, Mimir, Loki and Alertmanager are internal.
- **No component may reach a model provider.** If consults are ever sent automatically through a provider's API, the egress gate moves to its own namespace and becomes the only component allowed to reach it.
- One ingress for the UI, the API, MCP and the GitHub webhook path.
- **Operations:** the team runs Zunft itself, with no on-call. Zunft is not on any critical path: if it's down, agent work waits and engineers work as before.
