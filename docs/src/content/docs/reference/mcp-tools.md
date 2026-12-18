---
title: Tools
description: Every tool Zunft offers - to people's harnesses through the model endpoint, over MCP, and to agent runs.
---

Zunft offers its tools in three places:

- **The model endpoint** (`/v1`, personal token): the model `zunft` has Zunft's tools in reach, and Zunft runs them ([Connect your laptop](../guides/laptop.md#2a-with-the-model)). Their names start with `zunft_` there. The [chat](../concepts/chat.md) in the UI uses the same tools, except the two that write: `propose_memory`, and the link of `suggest_case` (it shows the case as a card instead).
- **MCP for people** (`/mcp`, personal token): a harness that keeps its own model calls them itself.
- **MCP for runs** (`/run/mcp` on the internal port, run token): each run gets its role's tools only.

Each tool's description tells the model when to use it.

## For people

| Tool | Model endpoint | MCP | What it does |
|---|:-:|:-:|---|
| `get_briefing` | ✓ | ✓ | A start for a task, a Jira issue, a repository or a service: the services involved with owners and dependencies, the repository's guidelines, related memory, open findings and recent tasks. About 6k tokens |
| `search_memory` | ✓ | ✓ | Searches memory by meaning and keywords: your personal entries and the team's confirmed ones |
| `propose_memory` | ✓ | ✓ | Remembers a fact: personal by default, or proposed as `repo`, `team` or `global` |
| `get_memory` | | ✓ | One entry with its provenance and review |
| `search_repos` | ✓ | ✓ | Finds the team's repositories by what they do, searching Zunft's summaries. Through the model, without words it lists them all, and words that find nothing list them all too |
| `get_repo_summary` | ✓ | ✓ | Zunft's summary of a repository |
| `list_files`, `read_file`, `search_code` | ✓ | | The code of any repository Zunft knows, at its default branch, from the worker's clones: a directory's entries, a file's lines (400 a call), the lines that match a pattern (60 a call). `search_code` without a repository searches all of them (6 lines from each), and limits to files by name or glob (`go.mod`, `*.proto`) at any depth |
| `get_service` | ✓ | ✓ | One service's catalog entry: repositories, workloads, images, owners, dependencies, alert rules |
| `search_jira`, `get_jira_issue` | ✓ | ✓ | Finds issues in the connected Jira projects by their words or key, and reads one. Through the model, only while a project is connected |
| `suggest_case` | ✓ | | Suggests a case: a repository, a title and what should change. The person gets a link that opens **New case** filled in; nothing starts until they open it |
| `get_case` | | ✓ | A case's current state: column, status, stage summaries, tickets and gates; name it by its id or its first 8 characters |

## For agent runs

Every run gets the memory tools (`search_memory`, `get_memory`, `propose_memory`; confirmed entries only), `get_service`, `search_repos`, `get_repo_summary`, `search_jira`, `get_jira_issue` and `get_case`. Its briefing comes before it starts, so it has no `get_briefing`. Besides those:

| Tool | Who | What it does |
|---|---|---|
| `refute_memory` | All roles | Disputes a confirmed memory a run believes wrong; the memory keeps serving until an engineer acks it (corrected or retired) or rejects it ([refusals](../concepts/memory.md#refusals)) |
| `search_web` | All roles | A checked web search ([web tools](../concepts/egress.md#web-tools-for-agents)) |
| `search_code` | All roles | A checked search of public code on Sourcegraph (not the team's code: runs have their repositories checked out) |
| `fetch_page` | All roles | Loads a public page as text, from an address the run may use |
| `request_dependencies` | All roles | Runs a command that installs dependencies in a fetch sandbox ([how](../concepts/runs.md#dependencies-on-request)) |
| `submit_design` | Architect | Hands in the design |
| `submit_result` | Engineer | Hands in the change's summary, or a question |
| `submit_review` | QA | Hands in a review |
| `submit_summary` | Indexer | Hands in a repository's summary, services and connections |
| `report_finding`, `resolve_finding`, `submit_audit` | Auditor | Reports a finding, marks an open one fixed, ends the audit |
| `submit_check` | Auditor, checking a finding again | Says whether the finding still holds, and where |
| `judge_finding`, `submit_compaction` | Compactor | Judges one finding against related repositories, ends the run |

### Texts people read

The texts a person reads to decide are held to what the UI shows of them without unfolding (D121). A longer one goes back to the agent with its length ("summary is 1340 characters; at most 800"), to shorten and submit again.

| Text | At most |
|---|---|
| Engineer: `summary`, `question` | 800 characters each |
| Architect: `summary`, an option's `approach` | 500 each |
| QA: `summary`, a comment's `body` | 400 each; the summary of one part of a review in parts 4,000, since the final run reads it |
| `request_dependencies`: `reason` | 300 |
| `propose_memory`: `text`; `refute_memory`: `claim`, `correction` | 4,000 each |

The UI renders these texts as Markdown, and the tools say so: names from the code in backticks, a short list for several points, no headings. Titles are shown as plain text. A ticket's `description` in a design stays long (8,000): it is the Engineer's brief.

The web tools are on only when Presidio is configured. In a run, OpenCode names Zunft's tools `zunft_<tool>`.
