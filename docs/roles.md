# Agent roles

Each agent is defined by five things: **trigger, briefing, tools, output, autonomy**. Agents are configuration kept in git: system prompt, tool allowlist, briefing recipe, budgets and model. The role prompts are in [`internal/runs/roles`](../internal/runs/roles).

Built: the Engineer, QA, the Indexer, the Auditor, the Compactor and the Architect's plan mode, and the work organizer for large reviews. Planned: the SRE, the Architect's review mode, and triggers from Jira labels and alerts.

## Rules for all agents

- **Internal model only** (Qwen via LiteLLM). Only the Architect in plan mode and the work organizer (in discussions) may draft consults, and only through the [egress gate](egress.md).
- **No writes outside Zunft.** Agents write only inside Zunft: findings, job files, drafts, change sets, proposed memory entries. Anything meant for GitHub or Jira goes to the **outbox** and only happens after a human engineer acks it ([architecture](architecture.md#inbox)). Agents hold no write credentials for any other system.
- **Read-only tools** everywhere else.
- **Same runtime for every role:** Crush in a sandbox, with Zunft's tools over MCP ([technical architecture](technical-architecture.md#how-a-run-works)).
- **Every run is logged:** briefing, transcript, tool calls, tokens, outcome.
- **The guidelines repo is the one source of truth.** The Engineer writes against it and QA checks against it, and so do engineers' laptop tools.

## Engineer

| | |
|---|---|
| **Purpose** | Implement well-scoped tickets following the team's guidelines |
| **Trigger** | A task of the Architect's plan, which every change starts with (D112): one a person asks for in the UI, also from a finding, and on its own, when the model has room, an open finding nobody took on (D95, below). Without a plan only where the Architect doesn't run, or didn't produce one in two runs. Later: a ticket labelled `zunft:ready` (a placeholder label, picked up at the next Jira poll). And when CI fails on the pull request Zunft opened for its change (D97, below) |
| **Briefing** | Ticket and acceptance criteria, design (if any), summary of the affected repo, guidelines, related memory, and the related repositories from the map, checked out next to it (D91): where the change touches what they use, the Engineer keeps them working, or says in its result what they must change |
| **Tools** | Sandboxed clone through Zunft's read-only git proxy, and of its direct neighbours on the map, which it reads but doesn't change (D112), build, tests, linters, dependencies on request (D99), code search, memory (read) |
| **Output** | A **change set** in Zunft: diff, test results and a summary linked to the ticket, in the task's repository alone. What another repository needs for it to work, it names when it submits, and the Architect plans that as a task of its own (D112). Or a **question** when it can't go on without a decision: its commits are kept, an engineer answers in the case, the task or Work, and a new run continues from them with the answer (D100). Posting it on the Jira ticket comes with step 5c. |
| **Autonomy** | None outside its sandbox. QA reviews each change set that passed Zunft's checks first; when QA asks for changes, a new run revises it with QA's review in its briefing, at most twice (D102). Then an engineer reviews the change set, with QA's review next to it, and acks it; only then does the outbox push a branch and open a draft PR. |

- **Automatic fixes (D95):** when no call waits at the model and a slot is free, day or night, Zunft makes a ticket from the most severe, oldest open finding that may have one and starts the Engineer on it, one at a time (`ZUNFT_FIX_PARALLEL`), at the lowest priority. A finding may have one when it's new, high or medium, from the Auditor, with no task made from it and no "handled elsewhere" waiting; where the Compactor could still find it handled in a related repository, the Compactor checks it first. The ticket tells the Engineer to change nothing and say why if the finding doesn't hold. The finding becomes a case, and its change waits there for an ack: acking pushes the branch and acknowledges the finding; rejecting leaves the finding as it was, and it isn't tried again on its own. Failed runs are retried as others are (D86).
- **Fixes for failing checks (D97):** when a check finishes on the head of one of Zunft's pull requests, the worker looks at all of them a minute later, and every two minutes while some still run. Once all are done, the task shows what failed, with the end of each GitHub Actions job's log. When they failed on the commit Zunft pushed last, the Engineer starts once more on the ticket, on the same branch at that commit, with the failures in its briefing, and is told to fix only them, or to change nothing and say so when they don't come from the change. One try per failed commit; none while another run of the ticket is going; none when someone else pushed after Zunft. The fix waits in its case, marked as one, and goes onto the same pull request, only while the branch is still at that commit. Once a person approved the pull request on GitHub, up to 3 such fixes go without an ack, each named in a comment on it (D98).
- **Dependencies (D99):** the sandbox has no internet. The Engineer asks for a command that installs what it needs (`request_dependencies`), with the dependency files it reads; Zunft runs it in a fetch sandbox and puts what it wrote into the run. A new command or changed dependency files wait for an engineer in the case, and the Engineer doesn't wait: it submits what it has, its change pauses, and once every decision is in, a new run continues the ticket from there, told what was decided.
- **Runtime:** Crush, run headless in the sandbox (`crush run`) and pointed at Zunft's model proxy (D68). Zunft doesn't build its own coding loop.
- **Before acking,** the engineer can download the change set and fetch it into their own clone to try it.
- **Built (step 4c):** tickets created in the UI; the Engineer works on its own branch, the runner uploads the new commits, and Zunft checks them before anyone sees them (D69); after an ack, the outbox pushes the branch and opens a draft pull request (step 5). Tickets from Jira come later.
- **Expectations with a 27B model:** bug fixes with a clear reproduction, tests, small features, refactors, dependency bumps. Not features that span several services.
- **Before rollout:** measure it on about 20 past closed tickets.
- **Success metric:** share of change sets acked and later merged with minor or no changes; reviewer time per change set.

## QA

| | |
|---|---|
| **Purpose** | Check changes for correctness, test quality and adherence to the team's standards, **within the diff** |
| **Trigger** | Every PR on GitHub, from people or agents, when it's opened, reopened or marked ready for review (via GitHub webhook, within seconds); drafts once they're ready; new pushes when someone clicks *Review again* (D96). Or a review request made in Zunft. And each change of Zunft's own once it passed its checks, before an engineer sees it (D102, below) |
| **Briefing** | Diff, PR description, linked ticket and acceptance criteria, guidelines, CI results, coverage, and the related repositories from the map, those that call or use this one first (D89), checked out next to it (D91): where the change touches what they use, QA searches them for the call sites and names in the review which of them the change breaks or must change with it |
| **Tools** | Repo and its direct neighbours on the map (read, through the git proxy, D91), CI results (read), tests and linters in a sandbox (optional), memory (read), other repositories' summaries (`get_repo_summary`, `search_repos`), the web tools |
| **Output** | A drafted review: inline comments, a summary, a list of missing tests |
| **Autonomy** | An engineer acks the review, after editing or dropping comments if needed. Only then does the outbox post it, as a review that only comments (D96). |

- **Before the ack (D102):** QA reviews every change set of the Engineer's that passed Zunft's checks, once no task of its case is still being implemented (D113), with the ticket, the Engineer's summary and the checks in its briefing, and the change's commits put on its base. *Request changes* sends it back: a new Engineer run continues from the change with QA's review, and QA reviews the new version, seeing its earlier review. After two rounds, an approval or comments, the change waits for the ack with QA's last review next to it; a QA run that fails is tried once more, then the change waits without a review. Nothing of it leaves Zunft. `ZUNFT_QA_BEFORE_ACK=false` turns it off.

- **Rely on hard signals** (tests, linters, coverage). The LLM's judgment is an extra, not the basis, because a model reviewing output from the same model shares its blind spots.
- Don't comment on anything a linter already enforces. Cap the number of comments and put the important ones first.
- **Success metric:** share of comments kept in acked reviews; bugs caught before merge.

## Indexer

| | |
|---|---|
| **Purpose** | Summarise each repository for engineers and agents who haven't seen it (D77), report the services it builds or deploys for the catalog (D81) and how it connects to the team's other repositories and services (D93); propose what's worth keeping from finished Jira issues (step 9d) |
| **Trigger** | A repository without a summary of its default branch, or whose branch moved since its summary was written (at most once a day); one whose summary has references it couldn't match, once the catalog has gained a repository or a service (at most once a day, D93); or *Summarise now* on the repository's page |
| **Briefing** | The repository at the newest commit of its default branch, the team's other repositories with their remote addresses and the catalog's services with where their code is and their images (names only past 150), and what memory knows about it |
| **Tools** | Repo (read, cloned through the git proxy), memory (read); it doesn't build, test or change anything |
| **Output** | A structured summary: purpose, kind, languages, how to build, test and run it, structure, what it offers and uses, deployment, conventions, owners, notes; its services; its connections to repositories and services on the list, and the references it couldn't match, each with the file, line and a quote Zunft finds in the file (a connection whose quote isn't there is left out) |
| **Autonomy** | Its summary is derived state: Zunft stores it with its commit and replaces it when the branch moves. Nothing leaves Zunft. |

- **Where the summaries go:** every run's briefing (QA, Engineer, parts of a review), `get_briefing`, the tools `search_repos` and `get_repo_summary` for runs and laptops, and the repository's page in the catalog.
- **Finished Jira issues:** not a run but one call to the internal model per issue, from the worker: it reads the issue without the names of the people on it, with the team's matching memory, and proposes at most 3 facts as team memory for engineers to confirm ([how](context-layer.md#jira-as-a-source-step-9d)).
- **Capacity:** the lowest priority at the model, rising while a call waits, so a busy model delays summaries but doesn't starve them; `ZUNFT_SUMMARY_PARALLEL` (2) at once, summaries started by hand included: *Summarise now* queues first in line rather than starting beside the others. Time waiting at the model doesn't use up a run's time limit (D84). Hundreds of repositories take a night or two to summarise the first time.

## Auditor

| | |
|---|---|
| **Purpose** | Find what's wrong in each repository: the findings (D81) |
| **Trigger** | A repository whose default branch moved since its last audit, at most once a week (`ZUNFT_AUDIT_REFRESH`); or *Audit now* on the repository's page. A repository's first audit waits until the Indexer has summarized it once (D110); *Audit now* doesn't wait |
| **Briefing** | The repository at the newest commit of its default branch, its summary, its open findings, the findings engineers dismissed with their reasons, its related repositories with their purpose (D88), and what memory knows about it |
| **Tools** | Repo (read, cloned through the git proxy), memory (read), other repositories' summaries (`get_repo_summary`, `search_repos`), the web tools, `report_finding`, `resolve_finding`, `submit_audit`; it doesn't build, test or change anything |
| **Output** | Findings with a category, severity, explanation, fix, and the file and line as evidence; open findings it sees fixed |
| **Autonomy** | Zunft checks every finding's file and line before it shows; findings stay inside Zunft. Engineers open a case for one, set it aside for now, call it resolved or dismiss it, each with a note (D109); opening a case takes it on. |

- **Capacity:** the lowest priority at the model, `ZUNFT_AUDIT_PARALLEL` (1) at once; a run's limit is `ZUNFT_AUDIT_TIMEOUT` (45 minutes).
- **The whole context (D88):** an audit judges one repository, but some problems are handled in another: authentication at a gateway, limits and probes in the repository that deploys it, timeouts in a shared client. The briefing lists the repository's neighbours from the map (D87), what deploys it first, and tells the Auditor to read a neighbour's summary before reporting what that neighbour might handle; if the summary doesn't say, the finding names what was checked. It also lists the latest 30 dismissed findings with their reasons, so a dismissal teaches the next audit.

- **Checking a finding again (D104):** when everything in a finding's case is done, which for a pushed change means merged into the default branch (D111), a narrow Auditor run checks that one finding at the default branch's newest commit, with the places it was seen and what the case did, and submits whether it still holds (`submit_check`, with a place where it does). When it's gone, the finding is resolved and the case ends; when it holds, the case waits for a person.

## Compactor

| | |
|---|---|
| **Purpose** | Check open findings against the repositories related to theirs, and propose to dismiss what one of them handles (D90) |
| **Trigger** | A repository with open security, reliability, operations or configuration findings and related repositories on the map, when a finding hasn't been checked in the current neighbourhood (the neighbours, their commits and the links) and no engineer kept it; or *Check findings* on the repository's page, which checks kept ones too |
| **Briefing** | The repository at its newest commit and its summary, up to 15 findings with their file and line (for one an engineer kept, the place they rejected), and the related repositories: how each is related, its purpose, and the command to fetch it |
| **Tools** | Repo (read) and its related repositories (read, checked out next to it before the agent starts, D91), memory (read), `get_repo_summary`, `search_repos`, `judge_finding`, `submit_compaction`; it doesn't build, test or change anything |
| **Output** | A judgement per finding: holds, handled elsewhere (the related repository, file and line), or unsure, with the reason |
| **Autonomy** | Zunft checks each file and line in the related repository at its newest commit and keeps the code around it; one it can't find makes the judgement unsure. "Handled elsewhere" waits in Work's *New findings*: an engineer dismisses the finding with the Compactor's reason, or keeps it. Nothing is dismissed without a person. A finding that changed while the run worked (dismissed, resolved, decided or judged meanwhile) isn't recorded, nor a "handled elsewhere" that cites the place an engineer rejected (the same file, and a line that reads the same) (D94). |

- **What it may read:** besides its own repository, every repository directly linked to it on the map ([D87](context-layer.md#how-repositories-relate-d87)), and along chains of deploys links those that deploy what deploys it. The list is fixed when the run starts and shows on the run page; the git proxy refuses every other repository, and each fetch goes into the transcript and the audit log. The other agents fetch only their own repository.
- **Checked again** only when its neighbourhood changes: a related repository's commit, or a link added, confirmed or hidden. A finding an engineer kept is checked again only by *Check findings* (D94).
- **Capacity:** the lowest priority at the model, `ZUNFT_COMPACTOR_PARALLEL` (1) at once; a run's limit is `ZUNFT_COMPACTOR_TIMEOUT` (45 minutes). Failed checks are tried again as other runs are (D86).

## Architect

The Architect has two modes; plan mode is built (D103).

### Plan mode

| | |
|---|---|
| **Purpose** | Plan a change before the Engineer builds it: where it goes, and the tickets for it |
| **Trigger** | Every change (D112): a task a person asks for (New case, or *Add a change* on a case), a finding someone takes on, and an automatic fix when the model has room (D95). Reviews of people's pull requests don't go through it. Later: an epic labelled `zunft:plan` |
| **Briefing** | The ask, the finding it's for, the repository's summary and its related repositories from the map, checked out next to it (D91), team memory and Jira; for a revision, the last version and what an engineer asked to change |
| **Tools** | Repo and its related repositories (read, through the git proxy), memory (read), `get_repo_summary`, `search_repos`, Jira search, the web tools, `submit_design`; it doesn't change anything |
| **Output** | One design: a summary, one option, or up to three when there is a real choice (approach, pros, cons, and 1 to 6 places in the code each rests on: repository, file, line and the quoted text), the recommended option, the risks, and one ticket for each repository that changes, with what makes it done (D112) |
| **Autonomy** | Zunft looks for each quote in its file and marks it found or not. When it finds them all, the design's tickets start in the case at once. When it misses one, the design waits: any engineer approves it, or asks for changes, and a new run revises it; a version an engineer asked for waits for them too. A run without a design is tried once more; after the second, the Engineer starts from the task as it was asked. Writing the design to a docs repository and the tickets to Jira come with step 5c. |
| **Consults** | May draft generic questions. An engineer answers each one directly, or approves sending it to an external model ([egress](egress.md)). |

### Review mode

| | |
|---|---|
| **Trigger** | PRs that touch boundaries: API definitions, schemas and migrations, new dependencies, new services, infrastructure. Detected by path rules. Also ADR and RFC PRs. |
| **Output** | A drafted review on fit: does this belong here, does it match the team's ADRs, does it add coupling, is it consistent with similar services? Posted by the outbox after an ack, like QA's. |

- **Scope split with QA:** QA covers what's inside the diff; the Architect covers what crosses boundaries. They don't comment on the same topics.
- **Success metric:** comments kept in acked reviews; design proposals adopted.

## SRE (planned)

| | |
|---|---|
| **Purpose** | Investigate alerts and improve observability over time |
| **Triggers** | Alertmanager webhook (inside your network); a rollout seen in Kubernetes (post-deploy watch); weekly observability sweep |
| **Briefing** | The alert, the affected service from the catalog, recent rollouts and PRs, related incidents, runbook, related memory |
| **Tools** | PromQL queries against Mimir, LogQL queries against Loki, Alertmanager (read), Kubernetes (read), memory (read) |
| **Output** | An investigation note per alert in Zunft: likely cause, evidence, next steps. Changes to alert rules and instrumentation as change sets. Findings for noisy or missing alerts. |
| **Autonomy** | Never restarts, scales or changes config. Change sets go through the outbox like the Engineer's. Posting a note to a chat channel would need an ack too. |

- **No tracing:** dependencies come from the service catalog and code, not from traces.
- **Success metric:** time to the first useful hypothesis; alert-rule change sets merged; less alert noise.

## Work organizer

Plans and merges work that doesn't fit into one context window: large PR reviews, explorations across many repos, architecture reviews, design discussions. Details in [work organizer](work-organizer.md).

| | |
|---|---|
| **Purpose** | Split big work into sub-tasks for the other roles, then merge their results into one proposal |
| **Trigger** | The orchestrator's size check says a task is too big for one run, or a human starts an exploration or discussion in the UI |
| **Briefing** | The task's briefing plus the size estimate; later, the job file's running summary and the sub-task results |
| **Tools** | Job file (read and write), context layer (read), memory (read) |
| **Output** | A work plan, which the orchestrator checks and executes; then one merged proposal. Anything for GitHub or Jira goes to the outbox. |
| **Autonomy** | Starts nothing itself: the orchestrator executes plans within hard limits. Plans above the sub-task threshold need an ack. |

- **Success metric:** nothing in scope silently left out; reviewers judge the merged result as good as one careful review.

## Orchestrator

Not an agent. It is plain code: it maps triggers to agents, estimates task size, builds briefings, enqueues runs, checks and executes work plans, enforces budgets and collects proposals. Routing follows rules (labels, path patterns), not LLM decisions.

## Possible later agents

- **Delivery / PM:** Jira hygiene, sprint health. Covered by sweeps for now.
- **Docs:** keeps runbooks and READMEs in sync with the code.
