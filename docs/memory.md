# Memory

Shared knowledge used by Zunft agents **and** by the tools on engineers' laptops.

## Four kinds of memory

| Kind | Examples | Written by | Lifecycle |
|---|---|---|---|
| **Curated** | Guidelines, ADRs, architecture overview, runbooks | Humans, in git | Changed by PR. Agents may draft changes, which go through the outbox. |
| **Learned** | "Test X is flaky because Y", "service Z retries on 503", conventions not yet written into the guidelines | Agents and engineers (through their tools) | `proposed` → `confirmed` by a human engineer → `expired` unless confirmed again |
| **Episodic** | Past incidents, reviews, design decisions and their outcomes, agent runs, case files of large jobs | Recorded by Zunft automatically | Append-only, searchable |
| **Derived** | Service catalog, repo summaries, current state | The [context layer](context-layer.md) | Regenerated from the sources. Only the catalog takes engineers' corrections, kept as overrides. |

**Promotion:** a learned entry that stays true over time should become curated, through a PR to the guidelines or ADR repo (drafted by Zunft, pushed by the outbox after an ack).

**Where each kind lives:**

- **Curated:** in git: the guidelines repo, plus `AGENTS.md` in each repo. Not in Mem0.
- **Learned:** in Mem0. Scope, owner, review status and provenance are also kept in Zunft's `memory_entries` table.
- **Episodic and derived:** in Zunft's own tables. They're searchable by service, repo and time, and through embedded summaries (pgvector).

## Scopes

Scopes apply to learned memory. They decide who sees an entry and whether it needs review.

| Scope | Who sees it | Review | Typical content |
|---|---|---|---|
| `personal` | Only its owner, in their own laptop sessions | None; usable right away | Preferences and notes: "I like table-driven tests", "run `make dev-services` before the integration tests" |
| `repo/service` | Everyone, and agent runs working on that repo or service | An engineer confirms it | "billing-api's integration tests need the ledger stub running" |
| `team` | Everyone, and all agent runs for the team | An engineer confirms it | "Every user-visible change goes behind a feature flag" |
| `global` | Everyone using this Zunft, and all agent runs | An engineer confirms it | Conventions that hold across teams |

- **Agent runs never see personal entries.** Their output is shared with the team, so they work only from reviewed knowledge.
- **Default scopes:** proposals from laptops start as `personal`. Proposals from agent runs start in the scope of the repo or service they worked on.
- **Sharing:** the owner can share a personal entry. It becomes a proposed entry in the chosen scope and goes through review.
- Every client has an identity (an SSO user or an agent run) and a token limited to its scopes.

## A memory entry (learned and episodic)

- **content**: short, one fact per entry,
- **kind, scope, tags** (service, repo, topic),
- **provenance**: author (agent run ID or user), source links (PR, ticket, incident, Mimir or Loki query), creation time,
- **confidence**,
- **status**: `proposed` | `confirmed` | `rejected` | `expired`,
- **expiry**: date of last confirmation and when the entry expires.

## Access over MCP

One MCP server, served over HTTP and reachable **only from the internal network**. Engineers' tools authenticate with a personal token they create after logging in with SSO; agent runs with their run token. Zunft agents and laptop tools use the same tools.

The memory tools (the full list for laptops is in [laptop setup](laptop-setup.md#what-the-tools-can-do)):

| Tool | Purpose |
|---|---|
| `search_memory` | Search by text, tags, service and scope |
| `get_memory` | Fetch one entry with its provenance |
| `propose_memory` | Propose a new entry; it lands as `proposed` |
| `get_service` | Look up a service in the catalog: owners, repos, dependencies |
| `get_briefing` | The briefing for a ticket, repository or service, with the repository's guidelines and related memory |

Only **confirmed** entries go into briefings. Proposed entries wait in the approvals inbox.

## Engineers' laptops

- **Policy (decided):** engineers use only internal models with internal code.
- **Tools (decided):** OpenCode and Crush. Agent runs use only Crush (D68). They are configured against the internal model gateway, with their own telemetry, crash reporting and web tools turned off. Zunft provides reference configurations.
- Laptop tools can propose memory entries; the same review rules apply. They connect to Zunft's MCP server, never to the memory engine directly.

## Review

- **Every team or global entry is reviewed by a human engineer** (anyone on the team except whoever proposed it) in the approvals inbox. Nothing shared is confirmed automatically.
- **Personal entries** are visible only to their owner and need no review.
- **Against poisoning:** provenance is mandatory, and entries that contradict curated knowledge are flagged in the review.
- **Expiry:** shared learned entries expire after N months unless an engineer confirms them again. Personal entries stay until their owner deletes them.
- **Memory never leaves the organisation.** Consults are written fresh for the outside world and never copied from memory ([egress](egress.md)).

## Engine: Mem0 on Zunft's Postgres (decided)

Mem0 is the only engine (D56). On a laptop it runs against Ollama ([try it](try-it.md)); tests use an in-memory fake.

All three options need an embedding model, served internally (D19).

| | Postgres + pgvector (a schema of Zunft's own) | Mem0 | Graphiti |
|---|---|---|---|
| **What it is** | A table: one fact per row, with metadata and an embedding vector | A memory library and server (Python). An LLM turns text into memories, which are stored in a vector store (pgvector works) and optionally a graph (Neo4j). | A knowledge graph: entities and relationships, each with the time it became true and the time it stopped being true |
| **How entries get in** | Zunft writes them directly | An LLM call on each add extracts facts from the text. In older versions the LLM also decided whether to add, update or delete existing memories; version 2 is reported to only add. | An LLM extracts entities and relationships from each piece of text |
| **Search** | Vector + full-text + filters (scope, service, status) | Vector search filtered by user, agent or run IDs and metadata; optionally the graph | Vector + keyword + walking the graph |
| **Strengths** | Simple; one database Zunft needs anyway; review, scopes and provenance are just columns; same Go stack | Ready-made API and MCP servers; turns conversations into memories automatically | Answers questions about relationships; handles facts that change over time |
| **Costs** | Relationships between facts are Zunft's job (most already live in the context layer) | An extra Python service in a Go stack; LLM calls on every add; the self-hosted server ships without authentication; Zunft's review states, scopes and expiry would still be Zunft's, as metadata | A graph database to run (e.g. Neo4j or FalkorDB); LLM calls on every write; extraction quality depends on the model; Zunft's review would be built on top |

**Recommendation: Mem0 as the engine, underneath Zunft's memory service.** An early test of Mem0 with Crush against a Qwen model worked well.

How it fits:

- **The `mem0ai` library, pinned to one version, in a small service of our own** ([`mem0/`](../mem0/README.md), D57), with Zunft's Postgres and pgvector as its vector store, in its own schema. No graph store. Its telemetry is forced off (D58).
- **Models through Zunft's model proxy:** the chat model for extraction, the internal embedding model for vectors.
- **Never exposed directly.** Agents and laptop tools talk to Zunft's MCP server. It adds SSO, scopes, provenance, review status and expiry (in Zunft's own table) and calls Mem0 underneath. Connecting Crush straight to Mem0, as in the local test, would skip review and scopes.
- **Extraction where it helps.** Text from tools and agents goes through Mem0's extraction, which may split it into several facts or keep none. What an engineer types into Zunft is stored as written (D59). New text is compared only with facts of the same scope, so a team proposal is never dropped because of someone's private note (D60).
- **Review stays.** Team and global entries are stored as `proposed`. The reviewer sees the facts Mem0 extracted, not the raw text. Searches by anyone else return only `confirmed` entries.
- **Nothing is rewritten behind the reviewer's back.** In the pinned version (2.2.1, checked in its source), adding only adds; the model never updates or deletes existing facts. If a later version brings that back, the service logs an error and ignores those changes, and an upgrade has to keep it that way.

What this costs:

- a Python service in a Go stack,
- one model call per memory write (cheap, because writes are rare compared with agent runs),
- following Mem0's releases: test before every upgrade.

To check when adopting it: extraction quality holds on your own content with your model. The 4B laptop model sometimes keeps only one of several facts without thinking, and sometimes words facts as "User's …".

Revisit Graphiti if memory grows large and questions about relationships *between memories* become the limit.
