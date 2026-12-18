---
title: Glossary
description: Ack, case, change set, briefing, outbox and the other terms Zunft uses.
---

| Term | Meaning |
|---|---|
| **Ack** | An engineer's approval of something an agent wants to write outside Zunft, given in Work. Nothing leaves Zunft without one, except up to 3 pushes that keep the pull request of an acked change green and mergeable. |
| **Briefing** | The compact context an agent gets at the start of a run: the task, the repository's summary and guidelines, related repositories, services, Jira issues and confirmed memory ([briefings](../concepts/knowledge.md#briefings)). |
| **Case** | One piece of work from what started it to done, across agents and repositories: a change, a finding someone takes on, or a review of a pull request. It goes through stages and waits at decisions ([Cases and Work](../concepts/cases-and-work.md)). |
| **Chat** | Where a person asks the internal model about the company in the UI (D117). The model looks things up with Zunft's tools, which only read, and each answer says what it rests on. See [The chat](../concepts/chat.md). |
| **Change set** | The new commits an Engineer run made, as one git bundle, with a summary and Zunft's checks. Stays in Zunft until acked. |
| **Connection** | A link the Indexer read between repositories (calls, uses as a library, deploys), with the file, line and a quote Zunft found in the file. |
| **Consult** | A generic question from an agent for an external model. An engineer answers it directly, or approves it after automatic checks and sends it by hand ([consults](../concepts/egress.md#consults)). |
| **Decision** (gate) | Something a case waits for from a person: a design to approve, a push or a fix to ack, a pull request to open, a review to post, a question, dependencies, a finding that still holds. Worked out from the outbox, change sets and requests, not stored. |
| **Dependency request** | An agent asking Zunft to run a command that installs dependencies, with the files it reads. A fetch sandbox with internet but none of the code runs it; a new command or changed files wait for a person, whose decision settles the repository's other requests it answers (D120). |
| **Derived state** | Data regenerated from the sources and never edited by hand: summaries, the catalog, the map, Jira issues. |
| **Design** | The Architect's plan for a change: options with the evidence in the code each rests on, a recommendation, risks, and one task per repository. |
| **Finding** | A problem the Auditor reported in a repository, with a file and line as evidence that Zunft checked, and a proposed fix ([findings](../concepts/knowledge.md#findings)). |
| **Git proxy** | The worker's read-only proxy that runs clone through. It forwards only fetches, of the repositories the run may read, and adds the credential ([how](../concepts/runs.md#the-read-only-git-proxy)). |
| **Internal names** | Names that must not leave the organisation: repositories, hosts, services, people, Jira keys, and names added by hand. The egress checks refuse them. |
| **Job file** | The shared working state of one large job: its plan, the status of each part, results and a running summary. For a [large review](../concepts/large-reviews.md), the review's page shows it. |
| **Kind of run** | What a run does: a role can do several kinds of work (the Auditor audits a repository and checks one finding again). |
| **Model endpoint** | Zunft's OpenAI-compatible address for people's harnesses (`/v1`). The model `zunft` there is the internal model with Zunft's tools in reach: Zunft runs them, and the harness needs no MCP server ([how](../guides/laptop.md#2a-with-the-model)). |
| **Map** | Knowledge's picture of every repository and how they call, use and deploy each other ([how repositories relate](../concepts/knowledge.md#how-repositories-relate)). |
| **Model proxy** | Zunft's OpenAI-compatible endpoint in front of your model: a priority queue, an adaptive limit, token budgets ([Model capacity](../concepts/model-proxy.md)). |
| **Outbox** | Holds every write meant for GitHub until it is acked, then carries it out as the bot. The only part of Zunft that writes to other systems. |
| **Run** | One agent working on one thing in a sandbox: OpenCode, headless, with Zunft's tools and model ([Agent runs](../concepts/runs.md)). |
| **Run token** | A run's credential: valid only while the run is active and only on Zunft's internal ports. It can read, never write. |
| **Scope** | Who sees a memory entry: `personal`, `repo`, `team` or `global`. Shared scopes need a second engineer's confirmation. |
| **Service catalog** | The team's services, with their repositories, workloads, images, owners and dependencies. |
| **Sweep** | A periodic job of the worker that starts runs where they're due: summaries, audits, the Compactor, automatic fixes. |
| **Suggested case** | What a case would say, proposed by the model while a person works with it: a repository, a title and a description. Nothing starts from it: the person gets a link that opens **New case** filled in, and opens the case themselves, or doesn't. |
| **Task** | What the Engineer works on in a case: a title, what is asked for, a repository and the branch to start from. The API and the agents' prompts still call it a *ticket* or a *work item*; elsewhere a *ticket* is an issue in your tracker, such as Jira. |
| **Work** | The first screen: every decision that waits for a person, inside its case, and every open case by stage. |
