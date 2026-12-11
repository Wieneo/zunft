# Work organizer

Some work doesn't fit into one agent's context window (~120k tokens): large PR reviews, explorations across many repos, architecture reviews of a whole system, design discussions from several perspectives. The work organizer **splits such work across agents**, keeps the shared state **outside any single context**, and merges the results into one proposal.

## When it takes over

- Before every task, the orchestrator **estimates its size**: the tokens of the briefing plus the material in scope (diff size, number of files, services or time range). This is counted by plain code, not guessed by the LLM.
- If the task fits the budget of one run, a single agent run handles it as usual.
- If it's too big, or a human explicitly starts an exploration or discussion in the UI, it goes to the work organizer.

## How it works

```
 big task ──► Organizer writes work plan ──► orchestrator checks limits ──► sub-tasks run in parallel
                  ▲                                                         (fresh context each)
                  │                                                             │
                  │ follow-ups (bounded)                                        │ structured results
                  │                                                             ▼
              Synthesis ◄──── case file (Postgres) ◄────────────────────────────┘
                  │
                  ▼
       one proposal for humans
```

1. **Plan.** The organizer (internal model) reads the task and its briefing and writes a **work plan**: a small graph of sub-tasks. Each sub-task has:
   - a goal,
   - a scope (files, services, time range or perspective),
   - the agent role that does it,
   - a briefing recipe,
   - an output format,
   - a token budget,
   - the sub-tasks it depends on.
2. **Check.** The orchestrator validates the plan against **hard limits**:
   - a maximum number of sub-tasks,
   - a maximum depth (sub-tasks don't make their own plans beyond one level),
   - a total token budget,
   - each scope fits its budget, counted rather than guessed.

   Plans with more sub-tasks than a threshold (initially 10) wait for an ack in the approvals inbox. Engineers can also add or remove sub-tasks there.
3. **Fan out.** Sub-tasks run as ordinary agent runs through the job queue, with the same priorities, concurrency limits, sandbox and permissions. Each one starts with a **fresh context**: the job's running summary plus its own scope.
4. **Report.** Each sub-task returns a **structured result with a size limit** (e.g. at most 3k tokens): findings, facts with evidence links, open questions, confidence. **It never returns its transcript.** Transcripts go only to the audit log.
5. **Merge.** A synthesis run merges the results: it removes duplicates, resolves or flags contradictions, and writes the overall answer. If the results don't fit into one context, merging happens **in levels**: groups first, then the groups' summaries.
6. **Follow up.** Synthesis may request extra sub-tasks for open questions, within a fixed number of rounds (e.g. two).
7. **Deliver.** One proposal for humans: a review, a report or a design proposal. Anything meant for GitHub or Jira goes to the outbox and waits for an ack. The case file is kept as episodic memory.

## The case file

The shared working state of one job. It is stored in Postgres and shown live in the UI:

- the task and the work plan,
- the status of each sub-task,
- results, open questions, contradictions,
- a **running summary**, rewritten after each step. New sub-tasks and synthesis read this, not everything.
- cost so far (tokens, time).

Agents read the parts they need through tools. Nothing requires holding the whole case file in one context.

## Splitting strategies

| Work | Split by | Notes |
|---|---|---|
| **Large PR review** | Units of change that belong together: package or module, commit, or concern. Never arbitrary chunks of files. | Every reviewer gets the PR summary and the interfaces its part touches. A final pass across all parts checks how they interact, using each part's summary. |
| **Exploration** ("how do our services handle auth?") | Service or repo | Each sub-task returns structured facts with links. Synthesis builds the overall picture and a map of the differences. |
| **Architecture review** | Perspective (data model, APIs, failure modes, security, operability) × service | The perspectives map to agent roles. |
| **Incident analysis / retro** | Signal source and time window | Metrics, logs, deploys and tickets are examined in parallel; synthesis builds the timeline. |
| **Design discussion** | Roles, in rounds | See below. |

## Discussions

If every participant reads the full transcript, a discussion doesn't fit into one context either. Instead:

1. The organizer writes the question and the options known so far into the case file.
2. **Each round,** every participant (a role agent: Architect, SRE, QA, Engineer) reads the **current summary**, not the transcript. It adds arguments, concerns and new options as structured entries with evidence.
3. After each round, the organizer rewrites the summary: positions, agreements, disagreements.
4. The discussion stops after a fixed number of rounds (e.g. three), or earlier if a round adds nothing new.
5. **Output:** options, trade-offs and a recommendation, **with dissenting views recorded**. Humans decide.

Generic questions that come up in a discussion can become consults. The egress rules don't change: the organizer drafts the question and a human approves it ([egress](egress.md)).

## Rules

- **The plan is data, executed by plain code.** The LLM proposes the split; the orchestrator enforces the limits.
- **Results travel between agents, transcripts don't.**
- **Links, not contents.** Results refer to evidence by link or ID, and any agent can fetch the details when it needs them.
- **Coverage is explicit.** If a sub-task fails twice, the final output says what wasn't covered. Nothing is dropped silently.
- **Same permissions as everywhere.** Sub-tasks are ordinary agent runs: they only propose, and they can't consult external models.

## Capacity

Fan-out multiplies the load on the model. Every organizer job has a **total token budget** and a **cap on parallel sub-tasks**, and runs below alert investigation and PR reviews in priority. Big jobs (explorations, very large reviews) can be scheduled overnight. The UI shows progress and cost while a job runs.

## Build or reuse

All of it is ours: planning prompts, splitting strategies, the case file. The task graph runs on Zunft's own job queue with dependency tracking, not a separate workflow engine (D26 in [decisions](decisions.md)).

## Built so far (step 7b): large reviews

What exists today follows the design above, with the plan made by plain code instead of the organizer model (D72):

- **Start.** A new review request, or *Review again*, asks the worker to plan the review. The worker fetches the repository into its repo cache if it's older than a minute and counts the change (`git diff base...head`): files, lines and diff size, a token taken as four bytes. Lock files, vendored and generated code are skipped. If the count fails (e.g. the head isn't in the repository yet), one QA run reviews the change, as before.
- **Split.** Up to `ZUNFT_REVIEW_PART_TOKENS` of diff (default: a quarter of `ZUNFT_RUN_CONTEXT_WINDOW`) gets one run. A larger change is split by directory: a directory's files stay in one part unless the directory alone is larger than a part; neighbouring directories, in path order, share a part while it has room. More than `ZUNFT_REVIEW_MAX_PARTS` (10) parts are refused, with the numbers, so the engineer can split the change.
- **Parts.** Each part is an ordinary QA run (same sandbox, budget and time limit), `ZUNFT_REVIEW_PARALLEL` (3) at a time. Its briefing is the change, the files of every part with their line counts, its own files, and the summaries of the parts finished so far (the running summary). It submits a review of its files with `submit_review`, which is stored in its task, not as the change's review. A part whose run fails is tried once more, then reported as not covered.
- **Synthesis.** Once every part ended, a QA run gets the parts' reviews (summaries, comments, missing tests; never transcripts) and the overview, checks how the parts fit together where their summaries name shared interfaces, drops duplicates and submits the one review the engineer sees. It names the files no part covered. If it fails twice, or the review's token budget (`ZUNFT_REVIEW_TOKEN_BUDGET`, 10M) is used up, plain code merges the parts' reviews instead, most severe comments first, and says so in the summary.
- **Case file.** The review request page shows the plan, each part's status, run, attempts and result, the cost so far, and lets an engineer cancel the review. Runs list their part ("Part 2 of 3, ledger"). The worker advances a case when one of its runs ends, and checks every running case once a minute.

Not built yet: the organizer model's plan by concern, plans that wait for an ack, follow-up rounds, merging in levels, and the other kinds of work (explorations, discussions).
