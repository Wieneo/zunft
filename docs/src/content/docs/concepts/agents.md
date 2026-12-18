---
title: The agents
description: What each of Zunft's agents does, when it runs, what it reads, and what a person decides.
---

Zunft has six agents. Each is a role: a prompt, a set of tools, a briefing and limits, run by the same harness ([OpenCode](https://opencode.ai), headless) in the same kind of sandbox. The prompts are in [`internal/runs/roles`](../../../../../internal/runs/roles).

| Agent | Does | Starts when |
|---|---|---|
| **Architect** | Plans a change: options, evidence, one task per repository | Every change, before it's built |
| **Engineer** | Implements a task and hands in a change set | The plan's tasks start; CI fails on its pull request |
| **QA** | Reviews changes: people's pull requests and Zunft's own | A pull request opens; a case's changes are all implemented |
| **Indexer** | Summarises a repository and reads how it connects to others | A repository has no current summary |
| **Auditor** | Reports what's wrong in a repository, and checks a finding again | A repository's default branch moved; a finding's case is merged |
| **Compactor** | Checks findings against related repositories | A repository's neighbourhood changed |

## What every agent shares

- **Your model only.** Every model call goes through Zunft's [model proxy](model-proxy.md) to the model you configured.
- **No writes outside Zunft.** Agents hand in change sets, reviews, findings and plans inside Zunft. Anything meant for GitHub waits for an engineer's ack, and agents hold no write credentials for any other system.
- **A sandbox without internet.** A run reaches only Zunft: the model proxy, Zunft's tools over MCP and a read-only git proxy. Public documentation comes through Zunft's [web tools](egress.md#web-tools-for-agents), which check every query. See [Agent runs](runs.md).
- **Evidence is checked.** Whatever an agent cites (a file and line, a quote, a commit), Zunft checks against the code before anyone sees it.
- **Everything is logged:** the briefing, every model call and tool call, the tokens used and the outcome. Each run's page shows it, live.
- **Neighbours on the map.** Most agents get the repositories related to theirs on the [map](knowledge.md#how-repositories-relate), checked out next to their own, to read.

## Architect

Plans a change before the Engineer builds it.

- **Runs** for every change: a task a person asks for (**New case**, or *Add a change* on a case), a finding someone takes on, and an automatic fix. Reviews of people's pull requests don't go through it.
- **Reads** what was asked, the finding it's for, the repository's summary and its related repositories (checked out next to it), team memory and Jira. For a revision, the last version and what an engineer asked to change.
- **Hands in** one design: a summary; one option, or up to three when there is a real choice, each with its approach, pros, cons, and 1 to 6 places in the code it rests on (repository, file, line and the quoted text); the recommended option; the risks; and one task for each repository that changes, with what makes it done.
- **A person decides** only when Zunft can't find a quote in its file: then the design waits in *Needs you*, to approve or send back. When every quote is found, its tasks start at once. A run without a design is tried once more; after the second, the Engineer starts from the task as it was asked.

## Engineer

Implements a task, in one repository, following the team's guidelines.

- **Runs** on each task of the Architect's plan. Also when CI fails on the pull request Zunft opened for its change, and on its own, when the model has room, for an open finding nobody took on (below).
- **Reads** the task, the design, the repository's summary and guidelines (`AGENTS.md`), related memory, and the related repositories from the map, checked out next to it. Where its change touches what they use, it keeps them working, or says what they must change.
- **Can** build, run tests and linters, search code, read memory, use the web tools and [ask for dependencies](runs.md#dependencies-on-request).
- **Hands in** a **change set**: the new commits on its branch `zunft/<task>-…`, as one git bundle, with a summary. What another repository needs for the change to work, it names; the Architect then plans that as a task of its own in the same case. Or it hands in a **question** when it can't go on without a decision: its commits are kept, and an engineer's answer starts a new run that continues from them.
- **A person decides** after Zunft checked the change and QA reviewed it: *Ack and push*, or reject with a reason, which can go back to the Engineer with the change. At any time after the Engineer started, a person can send the task back with their [input](cases-and-work.md). The engineer can download the bundle and fetch it into their own clone to try it first. On GitHub, a person then opens the pull request, filled in by Zunft, and is its author.

**Automatic fixes.** When no call waits at the model and a slot is free, day or night, Zunft takes the most severe, oldest open finding that qualifies (new, high or medium severity, from the Auditor, no task made from it yet) and opens a case for it, one at a time (`ZUNFT_FIX_PARALLEL`). The Engineer is told to change nothing and say why if the finding doesn't hold. Rejecting the change leaves the finding as it was, and Zunft doesn't try it again on its own.

**Fixes for failing checks.** When checks fail on the commit Zunft pushed last to one of its pull requests, the task shows what failed, with the end of each GitHub Actions log, and the Engineer starts once more on the same branch, told to fix only those failures. Check runs and commit statuses both count ([which CI Zunft sees](../guides/sources.md#which-ci-zunft-sees)); a commit status comes without a log, so the Engineer runs what the check runs itself. One try per failed commit, none while another run of the task is going, and none when someone else pushed after Zunft. Zunft keeps looking at the checks while the pull request is open: when a check is run again and nothing fails any more, a fix whose run hasn't ended is stopped, and a finished one waits for an ack with a note. While the checks still fail, Zunft pushes the fix without an ack and says so in its comment on the pull request; so it does with a rebase of a branch that can't be merged any more and that only Zunft pushed to. At most 3 such pushes per pull request, then one waits for an ack, which the same comment says ([after your ack](cases-and-work.md#decisions)).

**What to expect from a 27B model:** bug fixes with a clear reproduction, tests, small features, refactors, dependency bumps. Not features that span several services in one task: the Architect splits those by repository.

## QA

Checks changes for correctness, test quality and the team's standards, within the diff.

- **Runs** on every pull request on GitHub, from people or agents, when it's opened, reopened, marked ready for review or pushed to; not on the pull request of one of Zunft's own changes, which QA reviewed before the ack. On a review a person asks for in Zunft. And on Zunft's own changes, once every task of a case is implemented and the changes passed their checks.
- **Reads** the diff, the pull request's description, the linked task, the guidelines, CI results, and the related repositories from the map, those that call or use this one first. Where the change touches what they use, QA searches them for the call sites and names in the review which of them the change breaks.
- **Can** read the repository and its neighbours, run tests and linters, read memory, other repositories' summaries and the web tools. Its file-editing tools are off.
- **Hands in** a review: a verdict, a summary, comments by file and line, and missing tests.
- **A person decides** for a pull request: the first review waits in its case, editable, and Zunft posts it after the ack, as a review that only comments. After that, QA's review of new commits [replaces it in place](cases-and-work.md#decisions) without another ack. For Zunft's own change: *Request changes* sends it back to the Engineer (at most twice); otherwise it waits for the ack with QA's review next to it. `ZUNFT_QA_BEFORE_ACK=false` skips this.

QA relies on hard signals (tests, linters) first, because a model reviewing output from the same model shares its blind spots. It doesn't comment on what a linter already enforces. Changes too large for one run are [reviewed in parts](large-reviews.md). With `ZUNFT_REVIEW_OCR` on, a run of [Open Code Review](large-reviews.md) also reviews the change in parallel, and the synthesis merges both findings into the one review QA owns; the pass's verdict never counts.

## Indexer

Summarises each repository for engineers and agents who haven't seen it.

- **Runs** for a repository without a summary of its default branch, or whose branch moved since (at most once a day, `ZUNFT_SUMMARY_REFRESH`), and on *Summarise now* on the repository's page. Also when the catalog gained a repository or service that could answer a reference it couldn't match before.
- **Reads** the repository at the newest commit of its default branch, the team's other repositories with their remote addresses, the services the catalog knows, and what memory knows about it.
- **Hands in** a structured summary: purpose, kind, languages, how to build, test and run it, structure, what it offers and uses, deployment, conventions, owners and notes. Also the services it builds or deploys, and its **connections**: each repository or service it deploys, calls or uses as a library, with the file, line and an exact quote. Zunft keeps a connection only when the quote is in the file.
- **Nothing to decide.** A summary is derived state: stored with its commit, replaced when the branch moves. It goes into every run's briefing, `get_briefing`, `search_repos`, `get_repo_summary` and the repository's page.

It runs at the model's lowest priority, `ZUNFT_SUMMARY_PARALLEL` (2) at a time. Hundreds of repositories take a night or two the first time. The same worker also reads finished Jira issues and proposes what's worth keeping as team memory: see [Jira](knowledge.md#jira).

## Auditor

Finds what's wrong in each repository.

- **Runs** for a repository whose default branch moved since its last audit, at most once a week (`ZUNFT_AUDIT_REFRESH`), and on *Audit now*. A repository's first audit waits for its first summary.
- **Reads** the repository at its newest commit, its summary, its open findings, the findings engineers dismissed with their reasons (so a dismissal teaches the next audit), its related repositories with their purpose, and memory. Some problems are handled elsewhere (authentication at a gateway, limits in the repository that deploys it), so it reads a neighbour's summary before reporting what that neighbour might handle.
- **Hands in** findings, at most 20: a category (security, reliability, performance, testing, maintainability, documentation, operations, configuration, dependencies, design), a severity, an explanation, a fix, and the file and line as evidence. And the open findings it sees fixed.
- **A person decides** in Work › New findings: open a case, *Not now* with a note, call it resolved, or dismiss it with a reason.

Zunft checks each finding's file and line at the audited commit and drops the ones that aren't there. A finding the Auditor merely doesn't mention again stays open: an agent that leaves something out hasn't shown it's fixed.

**Checking a finding again.** When a finding's case is done (for a pushed change, merged on the default branch), a narrow Auditor run checks that one finding at the default branch's newest commit, with the places it was seen and what the case did. Gone: the finding is resolved and the case ends. Still there: the case waits for a person.

## Compactor

Checks open findings against the repositories related to theirs, and proposes to dismiss what one of them handles.

- **Runs** for a repository with open security, reliability, operations or configuration findings and related repositories on the map, when a finding hasn't been checked in its current neighbourhood (the neighbours, their commits and the links). And on *Check findings* on the repository's page.
- **Reads** the repository and its summary, up to 15 findings with their file and line, and its related repositories in full, checked out next to it. Every fetch goes into the transcript and the audit log; the git proxy refuses any other repository.
- **Hands in** a judgement per finding: holds, handled elsewhere (with the repository, file and line), or unsure, with the reason.
- **A person decides** in Work › New findings: dismiss the finding with the Compactor's reason, or keep it. Nothing is dismissed without a person.

Zunft checks each cited place in the related repository and keeps the code around it; a place it can't find makes the judgement unsure.

## Planned agents

The **SRE** (alert investigations, watching rollouts, observability sweeps), the **Architect's review mode** (reviews of pull requests that cross boundaries) and the **work organizer** as a planning agent are designed but not built. [The full design](../project/design.md#planned-agents) describes them.

## Related

- [Cases and Work](cases-and-work.md): how the agents' work comes together.
- [Agent runs](runs.md): the sandbox, the git proxy and how a run ends.
- [Configuration](../reference/configuration.md#agent-runs): limits, budgets and parallelism per agent.
