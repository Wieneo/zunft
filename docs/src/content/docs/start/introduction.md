---
title: What is Zunft?
description: What Zunft does for an engineering team, the rules it keeps, and what works today.
---

Zunft is a self-hosted AI hub for an engineering team. It runs in your Kubernetes cluster and puts a model you host yourself to work: specialised agents plan and implement changes, review pull requests, summarise and audit repositories, and remember what the team has learned. Everything they want to write outside Zunft waits for an engineer's ack.

It's built for teams whose code must stay on internal models: a mid-size open-weight model (such as a 27B Qwen) behind LiteLLM, vLLM or Ollama, repositories on GitHub or GitLab, and optionally Jira Data Center.

## Two rules hold everywhere

**Nothing is written without an engineer's ack.** Pushes, pull requests, reviews and memory shared with the team wait in Work, inside the case they belong to, until someone acks them. Agents hold no write credentials, so this doesn't depend on prompts.

**Nothing internal leaves your organisation.** Agents use only the model you configure, in sandboxes without internet. Their web searches pass automatic checks for secrets, internal names, personal data and your own code. A question for an external model needs an engineer's approval, and the engineer sends it by hand.

## What Zunft does for a team

**It learns your code.** Connect a GitHub organisation or a GitLab group with a read-only token. The **Indexer** summarises every repository (purpose, how to build and test it, what it offers and uses) and reads how the repositories connect: what calls, uses or deploys what. Knowledge opens on a map of it.

**It finds what's wrong, and fixes it.** The **Auditor** reports problems in each repository, each with a file and line that Zunft checks before showing it. The **Compactor** checks findings against related repositories and proposes dismissing what another repository already handles. When the model has nothing else to do, the Engineer takes on high- and medium-severity findings by itself.

**It builds what you ask for.** Click **New case**, pick a repository and describe the change. The **Architect** plans it: options, the evidence in the code each rests on, and one task per repository that changes. The **Engineer** implements each task in a sandbox, **QA** reviews the changes, and you ack the push. Zunft pushes the branch through its GitHub App and hands you the pull request to open, filled in: you are its author, so your team's review rules still ask someone else to review it. If CI fails there, the Engineer tries a fix.

**It reviews your team's pull requests.** When someone opens a pull request, GitHub tells Zunft within seconds, and QA drafts a review. You edit it, ack it, and Zunft posts it. Large changes are split across several runs and merged into one review.

**It remembers.** Engineers keep personal notes and propose team knowledge, which a second engineer confirms.

**It works inside your own tools.** Point your OpenCode at Zunft's model endpoint, with one address and a token. You get the internal model with Zunft's tools in reach: memory, briefings, every repository's summary and code, the service catalog and Jira. Zunft runs them, shows what it looked up, and the model can suggest a case for you to open. Or keep your own model address and add Zunft as an MCP server. See [Connect your laptop](../guides/laptop.md).

## How it fits together

```mermaid
flowchart TB
  people(["Engineers<br/>UI · OpenCode"])
  runs["<b>Agent runs</b><br/>OpenCode in a sandbox<br/>no internet"]
  server["<b>Zunft server</b><br/>UI · API · MCP · model proxy"]
  worker["<b>Zunft worker</b><br/>jobs · git proxy · outbox"]
  model["Your model"]
  git["GitHub · GitLab · Jira"]
  people --> server
  runs -- "model, tools" --> server
  runs -- "read-only clone" --> worker
  server --> model
  worker -- "reads; writes after an ack" --> git
```

A run reaches nothing but Zunft: the model goes through Zunft's model proxy, code comes through a read-only git proxy, and context comes from Zunft's tools over MCP. Only the worker talks to GitHub, GitLab and Jira, and it writes only what someone acked. [Agent runs](../concepts/runs.md) explains the details.

## Principles

1. **Internal first.** Only models you run process your code, data and knowledge.
2. **Nothing leaves unless you'd publish it under your organisation's name.**
3. **A human acks what leaves Zunft.** Agents hold no write credentials. After the ack of a change, Zunft pushes at most 3 fixes or rebases onto its pull request on its own.
4. **Evidence decides, the LLM explains.** Zunft checks what agents claim against the code before anyone sees it.
5. **Context beats model size.** A good briefing matters more than a bigger model.
6. **Split big work, never squeeze it.**
7. **Reuse before build.** OpenCode runs the agents, Mem0 keeps memory, Presidio and gitleaks check what leaves, River queues the jobs; Zunft is the glue.
8. **Everything is auditable.**

## What works today, and what doesn't yet

:::caution[Not tested in production]
Zunft was written almost entirely by an AI coding agent under human direction. It has unit and integration tests, and CI deploys it to a local kind cluster on every change, but no team has run it against real repositories, Jira or GitHub yet. Treat it as an experiment and a reference design.
:::

**Built:** the Architect (plan mode), Engineer, QA, Indexer, Auditor and Compactor; cases and Work; a [chat](../concepts/chat.md) that answers from the company's code and knowledge; the shared memory; the model endpoint for engineers' own tools; the model proxy; git servers and Jira Data Center as read-only sources; the outbox with the GitHub App (pushes, pull requests for a person to open, posted reviews, fixes for failing CI); the agents' web tools and their egress checks; consults from engineers' laptop agents; the Helm chart and the kind cluster.

**Designed, not built yet:** the SRE agent and ingestion from Mimir, Loki, Alertmanager and Kubernetes; the Architect's review mode; writing to Jira; the rest of the work organizer (explorations, design discussions). [The full design](../project/design.md) describes them, and the [roadmap](../../../../../ROADMAP.md) tracks them.

## Next

- [Quickstart](quickstart.md): Zunft running on your laptop in a few minutes.
- [A 30-minute tour](tour.md): memory, OpenCode, a review and a change, step by step.
- [Cases and Work](../concepts/cases-and-work.md): how work flows through Zunft.
