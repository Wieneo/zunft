---
title: Memory
description: Personal notes and team knowledge, confirmed by a second engineer and shared by agents and engineers' own tools.
---

Zunft's memory holds what the team has learned and hasn't written down yet: "billing-api's integration tests need the ledger stub running", "every user-visible change goes behind a feature flag". Agents use it in their briefings, and engineers' OpenCode reaches it over MCP, so people and agents start from the same knowledge.

## Scopes

Every entry has a scope, which decides who sees it and whether it needs review.

| Scope | Who sees it | Review | For example |
|---|---|---|---|
| `personal` | Only its owner, in their own tools | None: usable right away | "I run `make dev-services` before the integration tests" |
| `repo` | Everyone, and runs on that repository | A second engineer confirms it | "billing-api's integration tests need the ledger stub running" |
| `team` | Everyone, and all runs | A second engineer confirms it | "Every user-visible change goes behind a feature flag" |
| `global` | Everyone using this Zunft, and all runs | A second engineer confirms it | Conventions that hold across teams |

- **Agent runs never see personal entries.** Their output is shared with the team, so they work only from reviewed knowledge.
- **Proposals from laptops start as personal.** The owner can share one later: it becomes a proposal in the chosen scope and goes through review.
- **Nobody confirms their own entry.** Any other engineer can, in Work › To confirm.

## How an entry lives

```mermaid
flowchart TB
  propose(["Proposed from the UI, a laptop tool, an agent or a Jira issue"])
  propose -- "personal" --> personal["Personal: usable at once"]
  propose -- "repo, team, global" --> waiting["Waits in Work › To confirm"]
  personal -- "Share…" --> waiting
  waiting -- "a second engineer keeps it" --> confirmed["Confirmed: agents and tools use it"]
  waiting -- "rejected" --> rejected(["Rejected"])
  confirmed -- "not confirmed again within 180 days" --> expired(["Expired"])
```

- **Provenance is kept:** who or what proposed it, from which source (the UI, `MCP (opencode)`, a Jira issue), and who confirmed it.
- **Shared entries expire** after `ZUNFT_MEMORY_EXPIRY` (180 days) unless someone confirms them again. Personal entries stay until their owner deletes them.
- **What you type into Zunft is stored as you wrote it.** Text from tools and agents goes through Mem0's extraction, which may split it into several facts, rephrase it, or keep none. The reviewer sees the extracted facts, not the raw text.
- **New text is compared only with facts of the same scope,** so a team proposal is never dropped because of someone's private note.
- **Memory never leaves the organisation.** Facts agents propose are about the team's own code and knowledge, and go through an engineer's confirmation before another agent uses them.

## Refusals

An agent that sees a confirmed memory it believes is wrong can dispute it with `refute_memory` (its id from `search_memory`, why it's wrong, and the fact that should replace it when it can say one). A refusal is a claim, not a change: **the disputed entry keeps serving agents until an engineer decides** in Work › To confirm.

- **Ack** the refusal: with a correction, the entry's text is replaced and stays confirmed; without one, the entry is retired (removed from the engine and the table). Nothing makes it past the engineer.
- **Reject** it with a reason: the entry stays, exactly as it was.
- **One open refusal per entry** — a second dispute of the same memory is told that the first already waits in To confirm.
- **At most 3 ack items per run:** a run may keep 3 of its proposals and refusals waiting for a decision at a time, so the confirmation queue stays readable for an engineer.

## From your tools

Engineers connect OpenCode with a personal token ([Connect your laptop](../guides/laptop.md)). The memory tools:

| Tool | What it does |
|---|---|
| `search_memory` | Searches your personal entries and the team's confirmed ones, by meaning: "how do I run billing's tests" finds the ledger stub entry. A query that matches nothing returns no results, with the note to try different terms (D132) |
| `propose_memory` | Remembers a fact: personal by default, or proposed as `repo`, `team` or `global` |
| `get_memory` | One entry with where it came from and who reviewed it |

Zunft tells the tool when to use them: search before starting a task, propose a fact when it learns something worth keeping, never store secrets or personal data. The other tools are in [MCP tools](../reference/mcp-tools.md).

## The engine: Mem0

Memory runs on [Mem0](https://github.com/mem0ai/mem0): the `mem0ai` library, pinned to one version, in a small service of Zunft's own ([`mem0/`](../../../../../mem0/README.md)). It stores its vectors in Zunft's Postgres with pgvector, in its own schema, without a graph store, and its telemetry is forced off. It calls your model through Zunft's model proxy, for extraction and embeddings.

Mem0 is never exposed directly. Agents and tools talk to Zunft's MCP server, which adds SSO, scopes, provenance, review and expiry (in Zunft's own table) and calls Mem0 underneath. Searches go to Mem0, which ranks facts by meaning and keywords; Zunft then checks each hit against its own table, so an unreviewed entry or someone else's personal entry never reaches anyone, and drops hits below the relevance gate (`ZUNFT_MEMORY_MIN_SCORE`, D132), so a query that matches nothing doesn't suggest unrelated facts.

In the pinned version, adding only adds: the model never updates or deletes existing facts behind a reviewer's back. If a later version brings that back, the service logs an error and ignores those changes.

<details>
<summary>Why Mem0, and not pgvector alone or a knowledge graph</summary>

| | Postgres + pgvector alone | Mem0 | Graphiti |
|---|---|---|---|
| **What it is** | One fact per row, with an embedding | A memory library: an LLM turns text into facts, stored in a vector store | A knowledge graph with facts that change over time |
| **Strengths** | Simple; review and scopes are just columns | Turns conversations into facts automatically; ready-made API | Answers questions about relationships |
| **Costs** | Extraction and deduplication would be Zunft's job | A Python service in a Go stack; a model call on every write | A graph database to run; a model call on every write |

An early test of Mem0 against a Qwen model worked well, and writes are rare compared with agent runs. Graphiti is worth revisiting if questions about relationships between memories become the limit. The 4B laptop model sometimes keeps only one of several facts, or words facts as "User's …": check extraction quality on your own content with your model before rolling it out.

</details>

## Other kinds of knowledge

Learned memory is one of four kinds of knowledge Zunft works with:

| Kind | Examples | Where it lives |
|---|---|---|
| **Curated** | Guidelines, ADRs, runbooks | In git: `AGENTS.md` in each repository. Changed by pull request |
| **Learned** | The entries above | Mem0, with Zunft's review |
| **Episodic** | Runs, reviews, cases and their timelines | Zunft's own tables, kept as records |
| **Derived** | Repository summaries, the catalog, the map | [What Zunft knows](knowledge.md), regenerated from the sources |

A learned entry that stays true over time belongs in the curated guidelines, through a pull request.
