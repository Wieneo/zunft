# Context layer

The context layer gives every agent an accurate, current and **compact** picture of the team's engineering state. It has two outputs:

- **Briefings**: what an agent gets at the start of a task.
- **Findings**: what scheduled sweeps flag.

With a ~120k context window, agents cannot read raw API data. The context layer does that reading ahead of time.

## Sources

| Source | What Zunft takes | How |
|---|---|---|
| **Jira Data Center 11** | Epics, tickets, status, links, labels, sprints | Polled through the REST API with JQL (`updated >= <last sync>`) every 5 minutes; full reconcile nightly. Works without webhooks, which Jira admins often don't allow. A service account with a personal access token. |
| **GitHub.com** | Repos, PRs, reviews, CI results, releases, `CODEOWNERS` | Webhooks from the GitHub App to Zunft's webhook receiver; the API for details; a nightly reconcile |
| **Mimir** | Metrics: error rates, latency, saturation, SLOs | PromQL queries |
| **Loki** | Logs | LogQL queries |
| **Alertmanager** | Firing and resolved alerts | Webhook to Zunft, inside your network |
| **Kubernetes** | Namespaces, deployments, labels, rollouts, image versions | Kubernetes API. Rollouts give the deploy history without integrating CI. |
| **Docs** | ADRs, runbooks, guidelines | Git |
| **Code** | Repo structure, dependencies, ownership | Repo cache, code index, generated repo summaries |

Jira ingestion is a small poller of Zunft's own, in Go, against the Data Center REST API: an incremental JQL query every 5 minutes is all it needs. Apache DevLake was considered, but its docs list Jira Data Center 7.x and 8.x, not 11, and it's a whole platform for a single data source. Jira 11's REST rate limits (configurable per node by the admins) are far above one query every 5 minutes.

## Data model

The central entity is the **service**. Other entities: team, repo, epic, ticket, PR, rollout, alert, incident, SLO, ADR.

Key links:

- ticket ↔ PR, from ticket keys in branch names and PR titles,
- PR ↔ rollout, from image versions,
- rollout ↔ alert, by service and time window,
- service ↔ service, from code and manifests (no tracing is assumed; see below).

## Service catalog

**What it is:** a list of all the team's services. For each one it records how that service shows up in every other system: its repos, its Jira component, its Kubernetes workloads, its metric and log labels, its owners and its dependencies.

**Why it matters:** it's the key that connects data across systems. With it, Zunft knows that *an alert in Mimir for namespace `billing`*, *the repo `billing-api`*, *the Jira component "Billing"* and *the team that owns it* all belong to the same thing. Without it, each system's data stays separate, and agents can't tell which PR or rollout an alert relates to.

Example entry (shown as YAML):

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

**How Zunft keeps it:** the catalog lives inside Zunft (Postgres), not in a file.

1. **Discovery.** Zunft builds and refreshes entries automatically:
   - Kubernetes: namespaces, deployments, labels and image names,
   - the image's source label (`org.opencontainers.image.source`), where it's set, links a workload to its GitHub repo,
   - GitHub: repos, and owners from `CODEOWNERS`,
   - Jira: projects and components, matched by name,
   - Mimir and Loki: label values, to confirm that the selectors actually return data.
2. **Confidence.** Every field records where it came from. Links found by fixed rules (an image label, a Kubernetes label) are used right away. Guesses, such as matching a Jira component by name, are marked unconfirmed, and an engineer confirms or corrects them in the approvals inbox.
3. **Corrections stick.** An engineer's correction is stored as an override that discovery never overwrites. If discovery later disagrees with an override, Zunft flags it instead of changing it.
4. **History.** Every change, automatic or human, is logged, so the catalog has a history even without git.
5. **Access.** Agents and laptop tools read it through `get_service` (MCP) and the UI. It can be exported as YAML at any time, e.g. to move to Backstage one day.

The catalog never leaves Zunft, so keeping it up to date needs no outbox acks.

**Dependencies without tracing:** derived from code and manifests (service URLs in config and environment variables, Kubernetes Services, client libraries), plus `depends_on` entries where humans know better.

## Freshness

- Jira is polled every 5 minutes for the labels that trigger agents. GitHub events arrive by webhook within seconds. Both are fully reconciled every night.
- Alertmanager pushes alerts as they happen; Kubernetes rollouts are watched through the API.
- Everything here is **derived state**: regenerated from the sources and never edited by hand in Zunft. If something is wrong, fix it at the source. The one exception is the service catalog, where engineers' corrections are kept as overrides.

## Repo summaries

For each repo (and each major module): purpose, structure, key entry points, dependencies and conventions.

- Generated by the internal model after merges to the default branch (batched, not on every merge).
- Stored as derived state together with the commit SHA it describes.
- Used in briefings, and readable by humans in the UI.

**Built (step 9b):** an Indexer run ([roles](roles.md#indexer)) reads the repository at the newest commit of its default branch and submits a structured summary: purpose, kind, languages, how to build, test and run it, structure, what it offers and uses, deployment, conventions, owners, notes. The worker starts one every 5 minutes for repositories without a current summary, `ZUNFT_SUMMARY_PARALLEL` at a time and at the model's lowest priority; one whose branch moved gets a new one at most once a day, a failed one is tried again an hour after it ended, at most three times at one commit (D86), and *Summarise now* on the repository's page queues one first in line: it starts at once when a slot is free, else when the next running summary ends, ahead of the ones the worker picks. Summaries go into every run's briefing, `get_briefing`, and the tools `search_repos` (full-text search over the summaries, and the names of repositories not summarised yet) and `get_repo_summary`.

**The catalog (step 9c).** Knowledge's *Repositories* tab is built around the repositories: a search over what their summaries say, filters by git server, kind and *needs attention* (a high-severity finding, a failed summary or a failed fetch), and a card per repository with its purpose, the services it runs as, its open findings and its summary's state. A card opens the repository's page: the summary, where it runs, its open findings. Services, Jira, team memory, findings and consults have their own pages under Knowledge; internal names and the git servers (with the full repository list and adding by hand) are under Settings.

*Runs as* comes from the service catalog: the services whose `repo` fact names the repository. Since D81 the Indexer reports them; a service deployed from one repository with an image another repository reports is linked to both.

## How repositories relate (D87)

Knowledge opens on the **map**: every repository of every git server (GitHub, GitLab, added by hand), grouped by server and group, and the links between them. A link is one of three kinds: one repository **calls** another, **uses it as a library**, or **deploys** what the other builds. The map fills the window below its toolbar. It's a **bundled flow**: every repository once and every link drawn, flowing left to right, what deploys or uses something standing to its left. ELK's layered layout places the boxes and routes the lines at right angles, and no box overlaps another. Each box has a port per kind of link on each side; lines that share a port share a trunk that branches like a tree, so a repository with many links has one line that splits instead of a fan, and two kinds of link between the same pair run side by side. A link that would have to run back to the left (a loop: a deploys b, which deploys a) is found in a first pass, left out of the layout, and drawn as a **dashed curve** from the repository into the bottom of the one it points back to, so it crosses the straight lines instead of running alongside them. Unconfirmed links are dotted. Repositories linked with at least 8 others and more than a third of those on the map are outlined. Repositories linked with each other are laid out together, with their groups as boxes in them; parts not linked with the rest are laid out on their own, and repositories without links (shown with *Without links*) sit in a grid per group; the pieces are packed in rows as wide as the window, biggest first. The layout comes from the repositories and every link, so filters (each kind, unconfirmed links, repositories without links) only show and hide lines, and the same repositories and links come out the same way. It opens at the size that shows everything, but no smaller than readable (80 %); the rest is a drag away, and until someone moves it, it fits itself to the window again. Pointing at a repository, or tabbing to it, lights up its links and fades the rest; on a touch screen the first tap does that and the second opens it. Clicking one, or picking it by name, opens it with its neighbours around it: what deploys it above, what calls or uses it on the left, what it calls, uses or deploys on the right, each a click away, with a trail and Back (the open repository is in the address, so the browser's Back works too). The **matrix** (`?view=matrix`) shows the same links as squares: the row deploys, calls or uses the column, sorted by group and by how many links each has, so nothing crosses however dense it gets and a hub is a full row; clicking a square shows how the link was found, the quoted part marked.

**The Indexer reads the connections (D93).** Its briefing lists every other active repository with its remote address and every service the catalog knows with the repositories that have its code and its images. In its summary it reports `connections`: each repository or service on that list this repository deploys, calls or uses as a library, with the file, the line and a quote: the text there that names it, copied exactly. And it reports `unmatched`: references that could be the team's own but match nothing on the list, as written, `external` when clearly not the team's. Whatever the files say (a deployment tool's source, a template's remote base, an image path, a CI variable standing for one, a downstream pipeline, a package requirement, an address in configuration), the model reads and matches it; Zunft has no parser for any of these formats. A downstream pipeline counts as deploys. Zunft only checks: the quote must be in the file at the summarised commit, compared loosely (case, quote marks, spacing and a line number in front don't count); the connection goes on the line nearest the cited one where the quote is, so a wrong line number is corrected, and is left out when the file doesn't contain it. The line is kept as it reads there and shown with the link, the quote marked. An unmatched reference is its own quote. Zunft doesn't check that the quote names the target: that would be matching again. And the name must be on the list: a repository's full name or remote address (with or without scheme, credentials and `.git`; `git@host:group/repo` is `host/group/repo`), a service's name, or a repository's own name when only one has it. A name not on the list becomes an unmatched reference. Each finished summary replaces what the previous one read (`repo_connections`).

**When the Indexer didn't know the other repository yet.** A repository indexed before the one it deploys, or pointing at a repository Zunft doesn't have yet, keeps those references as unmatched. The summary sweep summarises it again once the catalog has gained a repository or a service since its summary, at most every `ZUNFT_SUMMARY_REFRESH` (24 h), as long as one of them is unanswered; then the Indexer reads it with the new list. Summaries from before D93 are written again once, as after D81.

Links aren't stored: they're worked out when they're read, from what the Indexer read and the catalog, so they follow both as they change.

| Kind | Found from |
|---|---|
| any | The Indexer's connections (D93), with the file and line |
| deploys | The catalog: a service's workload or chart was seen in one repository, and its code is in another (its `repo` facts, the deploying repository left out) |
| calls | The catalog's `depends_on` facts: the repository where the dependency was seen calls the repository of the service it names. And cluster addresses in what a summary says the repository uses: `ledger-api.payments.svc` is the service whose workload is `payments/…/ledger-api` |
| library | `go.mod`: the worker reads each repository's module path and its direct requirements after every fetch; requiring another repository's module (or a package in it) is using it as a library. Python (D89): the packages a repository's `pyproject.toml` (PEP 621 or Poetry), `setup.cfg` and `setup.py` declare, and what those and its requirements files require, names compared as PyPI normalises them (`Acme_HTTP` is `acme-http`); virtualenvs and vendored code are left out |
| any | Engineers, on a repository's page |

The catalog, `go.mod`, Python and cluster-address rows predate D93; they're to be replaced by the Indexer's connections (roadmap).

A link found only from facts no engineer confirmed is *unconfirmed* (dashed). A repository's page has **Around this repository**: what calls it or uses it, what it calls, uses or deploys, what deploys it, and how each link was found (repository, commit, file and line, with the line as it reads and the quoted part marked). There engineers confirm or reject an unconfirmed link (it decides the catalog fact behind it), hide a wrong one (hidden links stay listed on the page, with *Show again*), and add their own. *Not matched* lists the references the Indexer couldn't match that could be ours, with the file and line; each can be linked to a repository or marked as not ours, and either answer is kept, so it no longer counts for summarising again. The references it read as clearly not ours are listed below them.

Engineers' decisions are in `repo_links`; loose names are never matched automatically: a wrong neighbour misleads more than a missing one.

The *Services* page lists the catalog's services with a search over names, teams, descriptions and every fact's value, and filters for services with guesses, without a workload and without an owner.

## Briefings

A briefing is assembled by the orchestrator: mostly fixed rules plus retrieval, with a **token budget**.

Example briefing for an Engineer task:

- the ticket: description, acceptance criteria, comments,
- the parent epic and its approved design, if there is one,
- affected services from the catalog: summary, owners, dependencies,
- the guidelines that apply (by language and repo),
- relevant ADRs,
- related memory entries (confirmed only),
- recent changes, rollouts and alerts in the affected services,
- **links, not contents,** for everything else. The agent fetches more through tools if it needs to.

**Budget:** start with roughly 25–30% of the context window (≈30–35k tokens) and leave the rest for the work itself. Tune by measurement.

Each briefing is stored with its run, so engineers can reproduce runs and answer "why did the agent do that?".

Tasks too big for one briefing go to the [work organizer](work-organizer.md). It gives each sub-task its own briefing: the job's running summary plus that sub-task's scope.

Briefings are also available to engineers' laptop tools over MCP (`get_briefing` for a ticket), so humans and agents start from the same context.

## Sweeps and findings

A sweep is a scheduled check. In the original design, **fixed rules (detectors) decide** that something is off; an agent then investigates, explains and proposes a fix. Since D81 the findings come from the Auditor agent instead, and Zunft checks their evidence ([below](#agents-instead-of-rules-d81)); detectors for delivery and operations need the planned Jira, Mimir and Alertmanager ingestion.

The detectors first designed:

| Domain | Detector |
|---|---|
| Delivery | Ticket in progress for more than N days with no linked PR; epics with blocked children; tickets without acceptance criteria |
| Code | PRs open for more than N days; failing CI on the default branch; security alerts left unaddressed for more than N days |
| Operations | SLO error budget burning fast (Mimir); alerts that fire more than N times a week without action (Alertmanager); services without alert rules; error rate changing after a rollout |
| Architecture | New dependencies between services; dependencies far behind their latest version; deviations from ADRs (agent-assisted) |

Each finding has:

- title, domain, severity, affected service(s),
- **evidence**: links to tickets, PRs, Mimir and Loki queries,
- explanation and proposed fix (possibly as a change set or a drafted ticket),
- a **fingerprint** for deduplication: the same issue updates the existing finding instead of creating a new one,
- a status: `new` → `acknowledged` → `resolved`, or `dismissed` with a reason. `acknowledged` means someone has seen to it without closing it: opening a case for a new finding sets it, and so does *Not now*, which sets a real finding aside with a note why (D109). Either way it leaves Work's *New findings*, stays open until the Auditor no longer sees it, and isn't picked for an automatic fix. When the model has room, the Engineer works on high- and medium-severity findings nobody took on by itself, and its change waits in the finding's place (D95).

Findings live inside Zunft. Turning one into a Jira ticket goes through the outbox and needs an ack.

Dismissal reasons feed back into the detectors. If most findings of one type get dismissed, that detector gets fixed or removed. If people stop reading the findings, the feature has failed.

## Built so far (step 7a)

Everything below works from repositories alone; Jira, GitHub, Kubernetes, Mimir and Loki follow with their access.

**Repo cache.** The worker keeps a bare clone of each repository and fetches it every 10 minutes (`ZUNFT_REPO_SYNC_INTERVAL`), or when someone presses Sync in the catalog. When a repository's default branch has moved since the last pass, the worker stores the guideline files (`AGENTS.md`, `CONTRIBUTING.md`, `README.md`, up to 16 KiB each) for briefings, and runs the repository checks. After each pass it runs the catalog checks.

**Discovery rules and detectors (replaced by agents, D81).** Until 2026-12-09, fixed rules read the manifests, charts, `CODEOWNERS` and alert rules for the catalog, and seven detectors flagged missing memory limits, readiness probes, unpinned images, missing `CODEOWNERS`, Go dependencies far behind, services without alert rules and without owners. Zunft holds no static rules since: the Indexer now reports each repository's services, and the Auditor finds what's wrong ([below](#agents-instead-of-rules-d81)). The findings of the removed detectors were resolved.

**Briefings over MCP.** `get_briefing` (laptop tools, with a personal token) takes a ticket (its ID, or the first 8 characters as in `zunft/<id>-…` branches), a repository or a service. It returns the ticket, the services with their owners, workloads, dependencies and dependents, the repository's guideline files (`AGENTS.md` and `CONTRIBUTING.md`; the README only without them), the viewer's confirmed memory, open findings and recent tickets. The budget is 24,000 characters (about 6k tokens), small enough for a laptop model's context. `get_service` returns one service's catalog entry.

## Git servers as sources (step 9a)

Repositories come from the git servers (D77): under Catalog → *Git servers*, an engineer adds a GitHub organisation (github.com or GitHub Enterprise) or a group on a GitLab, with a read-only token:

- **GitHub:** a fine-grained token with read access to the repositories' Contents and Metadata.
- **GitLab:** a group access token with `read_api` and `read_repository`. Subgroups are included.

Zunft checks that it can list the repositories before it stores the source. The token is encrypted with `ZUNFT_SECRET_KEY`, never shown again, and used only by Zunft's server (to check it) and worker (to list and fetch). Runs never see it: they clone through the git proxy, which fetches with the repository's source's token.

Every 15 minutes, and when a source is added or changed, the worker lists each source's repositories and keeps Zunft's in step:

- new repositories are added and fetched, with their server's default branch;
- renamed and moved ones keep their identity (the server's id) and follow;
- ones archived on the server, deleted, empty, or left out by the source's filters (*only* and *not* path patterns, e.g. `payments/*`) are archived in Zunft: kept with their reviews, tickets and runs, no longer fetched. They come back if they reappear.

Two servers can have a repository at the same path; the second one's name gets its server in front (`gitlab.example.com/payments/api`). Removing a source archives its repositories. Repositories can still be added by hand, for one that isn't on a git server.

## Jira as a source (step 9d)

Under Catalog → *Jira*, an engineer connects a project on a Jira Data Center: the server, the project's key and the service account's personal access token (D32). Zunft checks that the token can read the project and search its issues before it stores it, encrypted with `ZUNFT_SECRET_KEY`. Only the server (to check it) and the worker (to poll) use it; nothing is written to Jira.

- **Polling** (D35, D39): every 5 minutes the worker asks Jira's REST API (v2, `/rest/api/2/search`) for the project's issues updated since the newest update it has seen, relative to Jira's own clock (`updated >= -15m`), so time zones and clock skew lose nothing. Once a day it lists all of them and drops the ones deleted or moved to another project.
- **What Zunft keeps** of each issue: key, type, status and its category, resolution, priority, summary, description (up to 20,000 characters), labels, components, epic, parent, assignee, reporter, links to other issues, the newest 50 comments, and the dates. It's derived state, replaced on every update.
- **Search:** full-text over summary, description and comments (summary weighted most), or by key. Engineers search on the Jira page and open an issue as agents read it; agents use the MCP tools `search_jira` and `get_jira_issue`, in runs and on laptops. `get_jira_issue` returns up to 12,000 characters, cutting the description and the oldest comments first.
- **Internal names:** the Jira server's host, the projects' names and their components become internal names for the egress checks, and so do the issue keys: `PAY-412` is refused in a web search, while the word *pay* on its own is not. Names made of ordinary words, as project and component names often are (Payments, Ledger), are judged in context when written as plain words (D79).
- **For development:** `ZUNFT_FAKE_JIRA=true` (set in `deploy/dev.env`) serves a fake Jira Data Center with a made-up project at `http://localhost:8071/fake-jira`, project `PAY`, any token.

**Knowledge from finished issues.** A project can name a date (by default a year back when it's connected): every issue finished since then is read once by the internal model, which keeps only what a teammate would need months later (decisions and their reasons, causes and fixes, agreed rules, pitfalls) and proposes it as team memory, at most 3 facts per issue and usually none. The model doesn't see who worked on the issue, nor the team's memory, which a small model copies from. Zunft checks each fact itself: the commands and names it quotes must occur in the issue, and a fact the team already has, confirmed or waiting for review, isn't proposed again. Each fact waits in Work › To confirm like any other proposal, with the issue as its source; nothing reaches agents before an engineer confirms it. The worker reads 20 issues every 5 minutes, newest first, at the model's lowest priority; a failed call is tried again after an hour; a reopened issue is read again when it's finished. An earlier date reads older issues too. The calls go through the server's model proxy with the worker's token, derived from `ZUNFT_SECRET_KEY`, and show on Guild → Model capacity as `service/indexer`.

**Briefings.** A run's briefing (QA and Engineer) carries the Jira issues its change or ticket mentions by key, in its title, description or branch name: up to 3 in full (4,000 characters each), the others by key. Once a project is connected, it also tells the agent to search Jira. On laptops, `get_briefing` takes a Jira key as the ticket: the issue, the issues it links, the repository and services it names, with their summary, guidelines, memory and findings.

Disconnecting a project forgets its token and issues; memory confirmed from them stays.

## Agents instead of rules (D81)

The catalog and the findings come from agents, not fixed rules (D81). The outbound checks (gitleaks, internal names, Presidio, the judge) are security controls and stay.

**The catalog from the Indexer.** Each summary ([above](#repo-summaries)) also lists the services the repository builds or deploys: name, Kubernetes workloads (`namespace/Kind/name`), images, charts, owners, the services it calls, alert rules, and the files that show it. When the summary is done, the worker checks the files at the summarised commit; a service none of whose files exists is left out. The rest become catalog facts found by the Indexer, used at once; the facts a repository's summary no longer reports go. Where one repository deploys an image another repository reports, the deployed service gets both repositories. An engineer can reject a fact, which stays rejected when the next summary reports it again, and add facts by hand. Summaries from before D81 are written once more, so every repository's services arrive.

**Findings from the Auditor.** A read-only run per repository ([Auditor](roles.md#auditor)) reads the default branch at its newest commit, with the repository's summary, the team's memory and its open findings, and reports what's wrong: a category (security, reliability, performance, testing, maintainability, documentation, operations, configuration, dependencies, design), a severity, an explanation, a fix, and the file and line as evidence; at most 20. It marks open findings it sees fixed. When the run has ended, the worker checks each finding's file and line at the audited commit and leaves out the ones that aren't there; findings in one file and category become one. Each finding links the run that found it. A finding the Auditor saw fixed, or whose file is gone, is resolved; one it merely doesn't mention again stays open, because an agent that leaves something out hasn't shown it's fixed. A dismissed finding stays dismissed when it's reported again.

Each audit's briefing also names the repository's neighbours on the map ([above](#how-repositories-relate-d87)) and the findings engineers dismissed there, with their reasons (D88). QA's briefings name them too, those that call or use the repository first, so a review says which of them a change affects (D89). The **Compactor** ([roles](roles.md#compactor), D90) then checks open findings against those repositories, which it may read whole, and proposes to dismiss what one of them handles; engineers decide in Work's *New findings*.

Audits start when the default branch moved since the last one, at most once a week (`ZUNFT_AUDIT_REFRESH`), `ZUNFT_AUDIT_PARALLEL` at a time, at the model's lowest priority; *Audit now* on the repository's page queues one first in line.

