# Roadmap

What's built, what's next, and ideas. Decisions live in [the decisions](https://zunft-org.github.io/zunft/project/decisions/) (`docs/src/content/docs/project/decisions.md`), the reasoning behind them in [the docs](https://zunft-org.github.io/zunft/).

Ordering principle: **value early, risk tested early, and the most expensive and least reliable part last.**

Everything is built and tested on a laptop first, against fakes of Jira and GitHub and a scripted fake model ([how](https://zunft-org.github.io/zunft/guides/development/)). Nothing has run in production yet.

## Build steps

- [x] **1. Skeleton:** one binary with roles (`serve`, `work`, `dev`, `migrate`), Postgres and migrations, SSO with Keycloak, the append-only audit log, the River worker with its heartbeat, and the first UI shell.
- [x] **2a. Memory:** the memory service, personal memory, shared entries confirmed by a second engineer in the Inbox, expiry, personal tokens, the MCP server (`search_memory`, `propose_memory`, `get_memory`), setup for OpenCode.
- [x] **2b. Mem0:** Mem0 as the only memory engine, in a small service around the pinned `mem0ai` library (Zunft's Postgres, no graph store, no telemetry), tested against Ollama on a laptop (`qwen3.5:4b`, `qwen3-embedding:0.6b`), and a [walkthrough](https://zunft-org.github.io/zunft/start/tour/) with OpenCode.
- [x] **3. Model proxy:** the OpenAI-compatible proxy in every server replica, sharing one gate in Postgres: priority queue with an adaptive limit below the hard cap, call records and Prometheus metrics, the scripted fake model, the capacity page. Mem0 calls the model through it.
- [x] **4. Runs**, in four parts:
  - [x] **4a. First run, a QA review:** repositories and review requests in the UI, run tokens, the read-only git proxy, the runner (`zunft run`) with the OpenCode adapter, the process backend, MCP tools for runs (briefing, memory, `submit_review`), run identity, budgets and transcripts in the model proxy, and the runs and review pages.
  - [x] **4b. The sandbox:** the Docker backend with no internet, also the default for development (the process backend becomes an opt-in for working on the runner), the runner image (OpenCode, git, Go, Python, gopls, basedpyright, bash-language-server, shellcheck, jq, yq, yamllint, shfmt), and Go modules through Zunft's module proxy (D65, replaced by dependencies on request, D99).
  - [x] **4c. The Engineer:** work items created in the UI, Engineer runs that end in a change set (git bundle, test output). OpenCode only (D119).
  - [x] **4d. Web tools** (D66), with the egress checks they share with consults.
  - [x] **4e. Dependencies on request** (D99): `request_dependencies` runs a command in a fetch sandbox with internet and only the named dependency files, and puts what it wrote into the run; a new command or changed files wait for a person in the Inbox, and a paused Engineer task continues in a new run once they decided. Replaces the module proxy.
  - [x] **4f. Answers to the Engineer's questions** (D100): a run that can't go on submits a question and keeps its commits; an engineer answers in the task or Work, and a new run continues from those commits with the answer.
  - [x] **4g. One decision per repository's dependencies** (D120): common install commands need no engineer when their files are unchanged (`ZUNFT_DEPENDENCY_COMMANDS`), agents are told the approved commands, an approval settles the repository's other requests it answers, and a rejection is remembered. Both can be taken back on the repository's page (D123). Every request that waits is listed in one place: in its run's case, or in Work on its own (D125).
- [ ] **5. Outbox and approvals**, in three parts:
  - [x] **5a. The outbox:** every write outside Zunft waits in the Inbox until an engineer acks or rejects it (with a reason); the worker carries it out as the bot, with retries, and everything goes into the audit log. First target: pushing a checked change set's `zunft/` branch to the repository's own remote (D42).
  - [x] **5b. GitHub:** the GitHub App (D33), built against a fake GitHub:
    - [x] **Draft pull requests:** read-only App tokens for fetching; after the ack, the outbox pushes with a token that can write and opens a draft pull request naming the acking engineer ([how](https://zunft-org.github.io/zunft/project/architecture/#change-set-engineer)).
    - [x] **The App lists a source's repositories** (D128): where it's installed on the organisation, a GitHub source needs no token — the App lists it on every sync, and Settings › Sources shows the App's installations.
    - [x] **A person opens the pull request** (D124): the outbox pushes and fills in GitHub's form; whoever submits it is the author, so review rules that count the author out hold for Zunft's changes; GitHub's event links it to its task. `ZUNFT_GITHUB_PULL_AUTHOR=app` keeps the App's draft.
    - [x] **Reviews of pull requests:** signed webhooks; a person's pull request becomes a review request when it's opened or ready; QA's review waits in the Inbox, editable (D31), and is posted as a comment review after the ack (D96, [how](https://zunft-org.github.io/zunft/project/architecture/#pr-review-qa)).
    - [x] **CI feedback:** when checks fail on a pull request Zunft opened, the task shows the failing checks and their logs, and the Engineer tries a follow-up fix (D97).
    - [x] **Commit statuses count as checks** (D126): what CI systems outside GitHub report (Jenkins, Prow and others) reaches the task and the Engineer like a failed check run, without a log; nothing waits for a status that is pending.
    - [x] **Checks are looked at for as long as the pull request is open** (D127): a check that is run again and passes takes its failure off the task and stops a fix that hasn't finished; one that fails late is added.
    - [x] **Follow-up pushes without a second ack:** once a person approved the pull request on GitHub, Zunft pushes up to 3 fixes for its failing checks without an ack, each named in a comment on it, and never over someone else's commits (D98).
  - [ ] **5c. Jira:** tickets and comments drafted by agents, created by the service account after an ack.
- [x] **6. Deployable:** one production image (server and worker, UI embedded), a Helm chart with Mem0, Presidio and SearXNG, GitHub Actions (CI, images to GHCR) and a local kind cluster (`make kind-up`).
- [x] **7. Context, large reviews and consults**, built against local repositories and fakes:
  - [x] **7a. The context layer, locally:** a repo cache on the worker, service discovery from the repositories, first checks with findings, `get_briefing` over MCP for laptops ([what's built](https://zunft-org.github.io/zunft/concepts/knowledge/#sources)).
  - [x] **7b. Work organizer:** splitting large reviews across runs ([what's built](https://zunft-org.github.io/zunft/concepts/large-reviews/), D72); with `ZUNFT_REVIEW_OCR`, an Open Code Review pass runs natively on Zunft's own model beside QA and the synthesis merges both (D134).
  - [x] **7c. Consults:** drafting, the automatic checks, approval, answers, and a security review of everything outbound ([what's built](https://zunft-org.github.io/zunft/concepts/egress/#consults), [review](https://zunft-org.github.io/zunft/project/egress-review/), D73–D75).
- [ ] **8. Clusters and observability:**
  - [x] **8a. Runs as Kubernetes Jobs** in their own namespace `zunft-runs` (D76) ([agent runs](https://zunft-org.github.io/zunft/guides/runs-in-kubernetes/)).
  - [ ] **8b.** Ingestion from Mimir, Loki, Alertmanager and Kubernetes, then the SRE and Architect agents.
- [x] **9. Sources and indexing** (D77):
  - [x] **9a. Git servers as sources:** GitHub organisations and GitLab groups added in the UI with an encrypted read-only token; Zunft lists their repositories and keeps them in step ([how](https://zunft-org.github.io/zunft/guides/sources/#git-servers)).
  - [x] **9b. Repository summaries:** a read-only Indexer run per repository writes a structured summary of the default branch at its commit; shown on the repository's page, searchable (`search_repos`), and in every run's briefing and `get_briefing` ([how](https://zunft-org.github.io/zunft/concepts/knowledge/#repository-summaries), [Indexer](https://zunft-org.github.io/zunft/concepts/agents/#indexer)).
  - [x] **9c. The catalog around repositories:** search first, a card per repository with its purpose, where it runs, findings and summary state; services, internal names and git servers on their own pages ([how](https://zunft-org.github.io/zunft/concepts/knowledge/#repository-summaries)).
  - [x] **9d. Jira as a source**, in three parts:
    - [x] **Projects and issues:** connect a Jira Data Center project in the UI with an encrypted token; the worker polls it every 5 minutes and lists it fully once a day; full-text search for engineers and agents (`search_jira`, `get_jira_issue`); the Jira server, projects, components and issue keys become internal names; a fake Jira for development ([how](https://zunft-org.github.io/zunft/concepts/knowledge/#jira)).
    - [x] **Knowledge from finished issues:** the model reads each issue finished since a date (default a year back) and proposes at most 3 lasting facts as team memory, for engineers to confirm (D78).
    - [x] **Briefings:** issues a task mentions go into its briefing; `get_briefing` takes a Jira key.
  - [x] **9e. Agents instead of rules** (D81): the Indexer reports each repository's services for the catalog, and the Auditor finds what's wrong; Zunft checks the evidence ([how](https://zunft-org.github.io/zunft/concepts/knowledge/#the-service-catalog)).
  - [x] **9f. The whole context:** the map of how repositories relate (D87), the neighbours in the Auditor's and QA's briefings (D88, D89), the connections the Indexer reads (D93), and the Compactor, which checks open findings against related repositories it may read whole (D90) ([how](https://zunft-org.github.io/zunft/concepts/agents/#compactor)).
- [x] **10. Automatic fixes** (D95): when the model has room, the Engineer works on open high- and medium-severity findings nobody took on, one at a time; the change waits in the Inbox in the finding's place ([how](https://zunft-org.github.io/zunft/concepts/agents/#engineer)).
- [x] **11. Cases** (D101), in steps:
  - [x] **11a. Cases and Work:** every task, finding taken on and review is a case with its stages and decisions; Work shows what needs you inside each case, new findings, the pipeline and what ended; each case has a page with a timeline; Home and the Inbox are gone, memory and catalog proposals wait in Knowledge › To review.
  - [x] **11b. QA before the ack** (D102): QA reviews each of Zunft's own change sets that passed its checks; when it asks for changes, the Engineer revises the change, at most twice; then it waits for the ack with QA's review next to it.
  - [x] **11c. Tickets across repositories** (D92): the Engineer may change the repositories related to its ticket's; each becomes a part of the change set, checked against its own repository and seen by QA, and one ack pushes them all, with a draft pull request in each.
  - [x] **11d. The Architect, plan mode** (D103): a design for a case with up to 3 options, each with quoted evidence Zunft checks, a recommendation, risks and up to 6 tickets; any engineer approves it and the tickets start, or asks for changes and a new run revises it.
  - [x] **11e. Closing cases by checking the finding again** (D104): when a finding's case is done, a narrow Auditor run checks the finding at the default branch; gone, the finding is resolved and the case ends; still there, the case waits for a person.
- [x] **12. The model through Zunft** (D116, D117), in two parts:
  - [x] **12a. For people's harnesses:** an OpenAI-compatible model endpoint (`/v1`) with a personal token. The model `zunft` is the internal model with Zunft's tools in reach (briefing, memory, repository summaries and code, services, Jira, suggesting a case); Zunft runs them, shows what it looked up, and keeps what the harness never saw so the model has it on the next call. No MCP server to set up ([how](https://zunft-org.github.io/zunft/project/architecture/#the-model-through-zunft), [laptop setup](https://zunft-org.github.io/zunft/guides/laptop/#2a-with-the-model)).
  - [x] **12b. A chat in the UI** (D117): the same loop with no tools but Zunft's that read, and the list of repositories with every question. Each answer shows the model's thinking and Zunft's lookups in one log, says what it rests on, and names what Zunft never showed the model; a suggested case opens *New case* filled in ([how](https://zunft-org.github.io/zunft/concepts/chat/)).

## Next

- **Jira writes (5c):** tickets and comments drafted by agents, created after an ack.
- **Observability (8b):** ingestion from Mimir, Loki, Alertmanager and Kubernetes rollouts; then the SRE and the Architect.
- **The rest of the work organizer:** a plan by concern made by the model, plans that wait for an ack, follow-up rounds, merging in levels, explorations and discussions ([work organizer](https://zunft-org.github.io/zunft/project/design/#the-work-organizer)).
- **The UI rework:** one scroll per screen, a UI that keeps your place, one place for each thing, and a look that impresses ([the list](#ui-rework)).
- **Consults from agent runs,** and runs that continue with the answer.
- **Less parsing in Zunft (D93):** switch what Zunft still parses or matches itself to the Indexer's reports, and remove it:
  - Go library links: `go.mod` read after every fetch (D87; `relations.ParseGoMod`, `repos.go_module`, `repos.go_requires`).
  - Python library links: `pyproject.toml`, `setup.cfg`, `setup.py` and requirements files read after every fetch (D89; `relations/python.go`, `repos.python`).
  - Calls from cluster addresses: `name.namespace.svc` in a summary's uses matched to workloads (D87; `dnsName` in `relations.go`).
  - The same-image rule: a repository that deploys an image another repository reports (D81; `CatalogRecorder.links` in `internal/indexer`).
  - The catalog facts the fixed rules found before D81 (origin `rule` and `guess`), and the rules' explanations in the UI, once every repository has a summary with its services.

## UI rework

From a review of the running UI on 12 December 2026: every page at 1440 px and at phone width, with 17 decisions waiting and 32 open cases. The bar: **the UI should impress, and it must not feel clunky.** Today it doesn't feel intuitive or fluid: a page scrolls in several places at once, it loses your place, the same thing is done in several places, and everything is a box. Loading is not the cause (a first visit shows "Loading…" for under 100 ms, and nothing shifts). In the order to do it:

**One scroll per screen**

- [x] **Queues fill the window and never scroll as a whole:** Work › Needs you and New findings, and Knowledge › Findings, Services, Consults and To review. Only the list and the selected item scroll. Today the panes' height is a guess (`100dvh - 16rem` in Work, `- 17rem` in `SplitView`), so the page scrolls by another 100 px or so next to its two panes, and in Services and New findings the selected item scrolls for its last 20 to 40 px.
- [x] **Pages about one thing scroll only as a page:** a case, a task, a review, a run, a repository. No box with its own height inside them: not the decision on a case's page (75% of the window's height, which cuts the diff), and not a tool's output inside a run's transcript (a third scroll bar inside the second). The decision's buttons stay in view while the page scrolls.
- [x] **The pipeline fits the window's width.** It is at least 1500 px wide, so at 1440 px the last column is cut off, and its scroll bar sits below a board 3,000 px tall. A long column shows its first cases and how many more.
- [x] **Less above the content.** Work spends 300 px on its title, description, the agents at work and the tabs before the first case; a case's title fills six lines on a phone. One compact line for Work, and titles that follow the window's width.

**Keep your place**

- [x] **After a decision, the next one opens.** Today the first in the list does (`current` falls back to `flat[0]` in `web/src/routes/(app)/work/+page.svelte`).
- [x] **The selected decision or finding is in the address,** so Back from a case returns to it (today to the first one) and a decision has a link.
- [x] **`j` and `k` keep the selection in view** (after nine presses the selected row is 1,100 px below the list's edge), **and an item opens at its top** (today where the last one was scrolled to).
- [ ] **Keys for the decisions** (`a` ack, `e` edit, `r` reject), and a line on the page that says the keys exist.
- [x] **Work's tabs switch in place.** `show` calls `goto`, which jumps to the top of the page and drops the keyboard's focus to the start of the document.
- [x] **Below 1024 px, picking a decision opens it.** Today it appears 3,000 px further down, under the list, and nothing seems to happen.
- [ ] **Movement where an action changes something:** an acked decision leaving the list, the selected item changing, a stage moving on. Nothing in the app is animated today. Short, and off with `prefers-reduced-motion`.
- [ ] **The exact time on hover** wherever "2 hours ago" stands (71 places, none has it), and skeletons instead of "Loading…" (28 places; the component is installed and unused).

**One place for each thing**

- [x] **Needs you as a queue of rows,** one per decision, with what tells them apart: severity, the size of the diff, QA's verdict, the checks, age. Today 16 of 17 are "Ack a push" and look the same, three fit in a window, and the case's title is on screen four times.
- [x] **A place for failed cases.** 14 of 32 open cases have failed; they show only in the pipeline and count nowhere. A "Stuck" group in Work, Retry and Close on the case (retry is on the task's page only), and identical failures folded into one.
- [x] **One place to decide.** The same ack was offered in Work, on the case and on the task, laid out three ways. All three show the same block now, and so does a review to post on its review's page; a task's and a review's page are built like their case's (head, steps, what waits, the facts beside).
- [x] **A shorter timeline:** one line per run with how long it took, instead of "started work" and "finished"; repeated failures as one line, with the error behind a click.
- [ ] **New case starts from what you want:** change code, plan a change, review a branch. Today the button says "New case", the dialog "Give the guild a task", and it asks for the agent first; the Indexer, Auditor and Compactor don't open cases and have their buttons on the repository's page.
- [x] **Findings are triaged in one place** (Work › New findings); Knowledge › Findings is the record, with search and filters by repository, severity and kind.
- [ ] **Jira is connected in Settings › Sources,** next to the git servers; Knowledge › Jira is the search.
- [x] **Task, not ticket:** what the Engineer works on was a *task* in some places and a *ticket* in others; it is a task wherever a person reads it (D108).
- [x] **A finding's choices say what they do:** *Acknowledge* is *Not now*, each choice has a hint at its button and takes a note (D109).
- [x] **A fix that isn't merged isn't a fix that failed:** a branch pushed without a pull request waits for its merge before the Auditor checks the finding, and a finding that still holds afterwards goes back to the Engineer in one press (D111).
- [x] **A case is in one stage at a time:** QA starts on a case's changes once every task is implemented, instead of reviewing each as it comes while another still fails (D113).
- [x] **Two levels, the case and the run:** a task and a review are sections of their case's page, with all their runs; the run's page keeps the transcript (D114).
- [ ] **QA sees how a case's changes fit:** it reviews them at the same time now, but each on its own; give it the other parts' diffs in its briefing.
- [ ] **Task below the surface too:** the API's fields (`tickets`, `ticketId`), the Architect's `tickets` argument and the agents' prompts still say *ticket*, and so do the design docs where they mean a task. Renaming them is one change across the API, the tools and the prompts, so the agents' words keep matching their tools.
- [ ] **Names match:** a page's title is its tab's name (Team memory is titled "Memory", Agents "The guild", Sources "Git servers and repositories"). Done for Repositories; what waits to be confirmed shows its count once now, in Work (D106).
- [x] **Runs: filters by agent, status and repository,** and the agents' badges as in Recent runs. The filters are in the address, so Back from a run returns to the same list.

**A look that impresses**

- [ ] **Mock the three screens that carry it first** (Work, a case, the map) and agree on them before building; the other pages follow their look.
- [ ] **Fewer boxes, and a type scale without a hole.** Work's first screen has 12 boxed surfaces and 15 pills, and its type jumps from 18 px to 40 px. One level of surface, lines and space instead of borders, pills only for states.
- [x] **The guild at work, live.** "At work now" is one grey line. Give the running agents a band of their own: each with what it works on, in which repository and for how long. Not the command it is running, and no blinking cursor.
- [ ] **A decision worth looking at:** the diff with syntax colours and QA's comments on its lines (the review lists them as cards that say "line 7"); on the ack the row leaves, the next decision opens and the case's stage moves on.
- [x] **The case as one story,** from its trigger to done (the timeline from the mockups, D82): what was found, the design, the change, the review, the ack, with the stage strip in view as the way through it.
- [x] **The map as a place to work from:** agents shown on the repository they're in, findings on it, and a repository opening beside the map instead of on another page.
- [ ] **⌘K** to jump to pages, repositories, cases and runs (from the mockups, D82), and **dark mode** (the colours are prepared in `web/src/routes/layout.css`).

**Defects**

- [ ] The repositories table in Settings › Sources is wider than its card at 1440 px; "Sync" and the last column are cut off. (The runs table fits now.)
- [ ] On a phone the stage strip cuts its labels ("Implem").
- [x] "Inbox" is still in four texts: `ReviewView.svelte:110`, `knowledge/findings/+page.svelte:63`, `work/tasks/[id]/+page.svelte:262`, `knowledge/jira/+page.svelte:132`.
- [x] A finding that already has a task still offers "Open a case" as its main button (`FindingDetail.svelte:129`).
- [x] "1 workloads · 1 repos" (`ServicesView.svelte:67`).
- [x] "compactor runs" and "architect runs" in lower case on the capacity page (`roleNames` lacks both roles).
- [ ] An Engineer's question that is just "None" waits for an answer like a real one; the server should not accept it.

## Before connecting real systems

Zunft works without any of these; they switch on the real integrations.

- [ ] A Jira service account with a personal access token ([accounts](https://zunft-org.github.io/zunft/concepts/security/#accounts)).
- [ ] A GitHub App with the permissions in [accounts](https://zunft-org.github.io/zunft/concepts/security/#accounts).
- [ ] One ingress for the UI, the MCP endpoints and the GitHub webhook path, secured by the team.
- [ ] Internal names seeded by hand (customers, codenames, internal domains) before web tools and consults are switched on ([egress review](https://zunft-org.github.io/zunft/guides/go-live/#checklist)).
- [ ] A check that your model handles long tool-call chains in OpenCode.

## A suggested rollout

For a team adopting Zunft, one agent at a time. The team sets the threshold for each exit criterion.

### Phase 1: Guidelines and memory

- A guidelines repository (`AGENTS.md` plus skills): the team's standards, written down.
- Memory over MCP with Mem0 underneath, with SSO, scopes and review by engineers. Check that extraction quality holds on your own content with your model.
- A reference configuration for OpenCode against your model gateway, with telemetry off.
- **Exit:** engineers use it every day, and memory has entries that people have confirmed.

### Phase 2: Context layer and UI

- Git servers and Jira as sources; repository summaries, the catalog and the map.
- Findings from the Auditor, with dismissal reasons recorded.
- `get_briefing` over MCP for laptop tools.
- **Exit:** the team finds the findings worth reading (dismissal rate below the agreed threshold).

### Phase 3: Outbox, QA and the work organizer

- The outbox with bundled acks, before any agent output can reach GitHub.
- QA drafts reviews on pull requests in one or two pilot repositories; an engineer acks before anything is posted.
- Large reviews split across runs, with the job file visible in the UI.
- **Exit:** the share of comments kept in acked reviews is above the threshold, and the team wants QA on more repositories.

### Phase 4: SRE agent (planned)

- Investigation notes on alerts, watching services after rollouts, a weekly observability sweep, change sets for alert rules.
- **Exit:** a useful hypothesis for most alerts in the pilot.

### Phase 5: Consults and Architect (partly planned)

- Consults: engineers answer directly, or send a checked and approved question to an external model. All checks, the audit log, and **a security review before go-live.**
- The Architect in plan mode (with consults) and review mode.
- The work organizer for explorations and design discussions (role agents discussing in rounds).
- **Exit:** security signs off, and design proposals get adopted.

### Phase 6: Engineer

- Evaluate on about 20 past closed tickets, then pilot in one repository.
- Change sets are reviewed and acked before the outbox pushes anything.
- **Exit:** the share of change sets acked and merged with only minor changes is above the threshold.

## Ideas

- Search Mem0 only within the scopes the viewer may see (filter by group), instead of fetching more hits and filtering them in Zunft. Matters once memory holds many personal entries.
- Show the original text next to what Mem0 extracted, in Knowledge › To review, so reviewers can check the extraction.
- Capacity chart: zoom to the last hour. On a 24-hour axis, a burst of a few minutes is under a pixel wide.
- Runs: use more of OpenCode's local features. Its LSP tools need language servers in the runner image and the repository's dependencies, which runs get on request (D99). With the dependencies in the sandbox (Go module cache, Python virtualenv), agents read upstream type definitions and source offline, at exactly the versions the repository uses. Its sub-agents help with large repositories inside one run; a per-run cap on parallel model calls keeps one run from taking every slot. Vetted local (stdio) MCP servers could join, offline, in the runner image. OpenCode's own network tools stay off.
- The same web tools for engineers' laptops, over their personal token.
- From the UI mockups (D82), not built yet: a ⌘K palette to jump to pages, repositories, tasks and runs; the task page as one timeline from the Jira issue through plan, change, review and tests to the ack; the run page's counts of tool calls, files read and findings so far, from the transcript.
- Show the CI status of a pushed `zunft/` branch on its task, for git servers where CI runs on branches rather than only on pull requests.
- Mem0's graph store or Graphiti, if questions about relationships between memories become a bottleneck (D48).
- Sending consults through a provider's API instead of copying them by hand, if there are many (D23).
- A Delivery/PM agent for Jira hygiene, and a Docs agent that keeps runbooks in sync with the code.
- Object storage for change sets and transcripts, if they outgrow Postgres.
- An access log and rate limiting for the HTTP server.
- Adding a repository by hand: read the remote's default branch instead of assuming `main` (repositories from git servers get theirs from the server).
- A guard that ends a run after repeated identical failing tool calls, so a stuck agent doesn't use up its whole token budget (one 4B run spent 2M tokens in under 7 minutes).
- Findings with the whole context, next steps: if engineers accept almost all of the Compactor's proposals, dismiss low-severity ones on their own; if the other agents need it, the same read access for them (each its own decision).
