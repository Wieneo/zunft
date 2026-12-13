<p align="center"><img src="docs/src/assets/logo.svg" width="96" height="96" alt=""></p>

<h1 align="center">Zunft</h1>

<p align="center"><b>An AI guild for your engineering team.</b><br>
Agents that plan, code, review and audit on a model you host yourself, in sandboxes without internet.<br>
They share what the team knows, and write nothing until an engineer acks it.</p>

<p align="center">
  <a href="https://zunft-org.github.io/zunft/"><b>Documentation</b></a> ·
  <a href="https://zunft-org.github.io/zunft/start/quickstart/">Quickstart</a> ·
  <a href="https://zunft-org.github.io/zunft/start/tour/">30-minute tour</a> ·
  <a href="ROADMAP.md">Roadmap</a>
</p>

<p align="center">
  <a href="https://github.com/zunft-org/zunft/actions/workflows/ci.yml"><img src="https://github.com/zunft-org/zunft/actions/workflows/ci.yml/badge.svg" alt="CI"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-Apache%202.0-4f3df5" alt="License: Apache 2.0"></a>
  <img src="https://img.shields.io/badge/status-experimental-c2410c" alt="Status: experimental">
</p>

> [!WARNING]
> **Zunft is vibe coded and has not been tested in production.** Most of its code and documentation was written by an AI coding agent under human direction. It has unit and integration tests, and CI deploys it to a local kind cluster on every change, but no team has run it against real repositories, Jira or GitHub yet. Treat it as an experiment and a reference design: read the code before you give it credentials.

## Why Zunft

Your team wants AI agents working on its code, but the code may only go to models you run yourself. Zunft runs in your Kubernetes cluster and puts that model (any OpenAI-compatible endpoint: LiteLLM, vLLM, Ollama) to work for the whole team: agents that know your repositories, tickets and conventions, and remember what the team has learned.

*Zunft* is German for guild: craftspeople with shared standards, shared knowledge, and a closed shop.

| Nothing is written without an ack | Nothing internal leaves | Evidence decides |
|---|---|---|
| Pushes, pull requests, reviews and shared memory wait until an engineer acks them. Agents hold no write credentials, so this doesn't depend on prompts. | Agents use only your model, in sandboxes without internet. Their web searches pass checks for secrets, internal names, personal data and your own code. | Zunft checks what agents claim against the code (every finding's file and line, every quote in a plan, every commit) before anyone sees it. |

## Meet the guild

| Agent | What it does |
|---|---|
| **Architect** | Plans every change before it's built: options, the evidence in the code each rests on, and one task per repository |
| **Engineer** | Implements each task on its own branch, asks when it can't go on, and fixes failing CI on its own pull requests |
| **QA** | Reviews your team's pull requests and Zunft's own changes; large changes are split across runs and merged into one review |
| **Indexer** | Summarises every repository and reads how they connect: what calls, uses or deploys what |
| **Auditor** | Reports what's wrong in each repository, and checks a finding again once its fix is merged |
| **Compactor** | Checks findings against related repositories and proposes dismissing what another one already handles |

Each runs as [Crush](https://github.com/charmbracelet/crush), headless, in a Kubernetes Job or Docker container that reaches nothing but Zunft: your model through Zunft's model proxy, code through a read-only git proxy, and context through Zunft's tools over MCP.

## How a change flows

```mermaid
flowchart LR
  ask(["You ask for a change,<br/>or take on a finding"]) --> plan["<b>Architect</b><br/>plans it"] --> eng["<b>Engineer</b><br/>builds it"] --> qa["<b>QA</b><br/>reviews it"] --> ack["<b>You</b><br/>ack it"] --> pr(["Draft<br/>pull request"])
  qa -. "asks for changes" .-> eng
```

Every step happens in a **case**, and every decision a person makes waits in one place: **Work**. When the model is idle, the Engineer takes on what the Auditor found by itself, and the change waits there for you too.

## What's in the box

- **Your own tools, with the team's knowledge:** point your OpenCode or Crush at Zunft's model endpoint with one address and a token. The model gets Zunft's tools in reach (memory, briefings, every repository's summary and code, the service catalog, Jira) and Zunft runs them, shows what it looked up, and can suggest a case for you to open. No MCP server to set up; MCP works too.
- **Shared memory** on [Mem0](https://github.com/mem0ai/mem0): personal notes, and team knowledge that a second engineer confirms.
- **A map of your code:** summaries of every repository, and how they call, use and deploy each other, with the line in the code that shows it.
- **A model proxy:** one priority queue in front of your model, a concurrency limit that adapts to its latency, and token budgets per run, so your engineers' own tools keep room.
- **Sources:** GitHub organisations, GitLab groups and Jira Data Center projects, all read-only. Writes go through a GitHub App, after an ack.
- **Egress checks** for everything outbound: gitleaks, internal names, your own code, Presidio and an LLM judge.
- **Deployment:** one image and a Helm chart with Mem0, Presidio, SearXNG and optionally CloudNativePG.

## Quickstart

**Look around without a model** (Docker, kind, kubectl, Helm): the Helm chart on a local cluster, with a scripted fake model.

```sh
make kind-up     # then open http://localhost:8090 and log in as lena / password
make kind-down
```

**Watch agents work on real code** (Go 1.27, Node, Docker, [Ollama](https://ollama.com)): Zunft takes over two pinned upstream repositories, podinfo and the Flux example that deploys it, and summarises, audits and fixes them.

```sh
ollama pull qwen3.5:4b && ollama pull qwen3-embedding:0.6b
make dev-services runner-image
make dev-fresh   # terminal 1: Zunft with the example repositories
make dev-web     # terminal 2: http://localhost:5175, log in as lena / password
```

The [quickstart](https://zunft-org.github.io/zunft/start/quickstart/) explains what you'll see; the [tour](https://zunft-org.github.io/zunft/start/tour/) walks through memory, your own Crush, a review and a change in about 30 minutes. To run Zunft in a cluster, see [Deploy to Kubernetes](https://zunft-org.github.io/zunft/guides/deploy/).

## Documentation

All of it is on **[zunft-org.github.io/zunft](https://zunft-org.github.io/zunft/)**, searchable, and as [`llms-full.txt`](https://zunft-org.github.io/zunft/llms-full.txt) for your own model.

| | |
|---|---|
| **Start here** | [What is Zunft?](https://zunft-org.github.io/zunft/start/introduction/) · [Quickstart](https://zunft-org.github.io/zunft/start/quickstart/) · [A 30-minute tour](https://zunft-org.github.io/zunft/start/tour/) |
| **Guides** | [Connect your laptop](https://zunft-org.github.io/zunft/guides/laptop/) · [Choose a model](https://zunft-org.github.io/zunft/guides/model/) · [Connect repositories and Jira](https://zunft-org.github.io/zunft/guides/sources/) · [Deploy](https://zunft-org.github.io/zunft/guides/deploy/) · [Before you go live](https://zunft-org.github.io/zunft/guides/go-live/) |
| **Concepts** | [Cases and Work](https://zunft-org.github.io/zunft/concepts/cases-and-work/) · [The agents](https://zunft-org.github.io/zunft/concepts/agents/) · [Agent runs](https://zunft-org.github.io/zunft/concepts/runs/) · [Memory](https://zunft-org.github.io/zunft/concepts/memory/) · [What may leave](https://zunft-org.github.io/zunft/concepts/egress/) · [Security](https://zunft-org.github.io/zunft/concepts/security/) |
| **Reference** | [Configuration](https://zunft-org.github.io/zunft/reference/configuration/) · [Tools](https://zunft-org.github.io/zunft/reference/mcp-tools/) · [Architecture](https://zunft-org.github.io/zunft/project/architecture/) · [Decisions](https://zunft-org.github.io/zunft/project/decisions/) |

The pages are Markdown in [`docs/src/content/docs`](docs/src/content/docs) and read fine on GitHub too.

## Status

**Built:** the six agents above, cases and Work, shared memory, the model endpoint for engineers' own tools, the model proxy, git servers and Jira as sources, the GitHub App (draft pull requests, posted reviews, fixes for failing CI), the agents' web tools with their egress checks, consults, the Helm chart and the kind cluster.

**Designed, not built yet:** a chat in the UI, the SRE agent with Mimir, Loki, Alertmanager and Kubernetes as sources, the Architect's review mode, writing to Jira, and the rest of the work organizer. The [roadmap](ROADMAP.md) has the details.

## Contributing

Issues and pull requests are welcome. `make test` runs all tests (the integration tests need Docker), and `make lint` the linters; [Develop Zunft](https://zunft-org.github.io/zunft/guides/development/) has the rest. The [decisions](https://zunft-org.github.io/zunft/project/decisions/) explain why things are the way they are; a change that goes against one should say so.

Please report security problems privately, as described in [SECURITY.md](SECURITY.md).

## License

[Apache License 2.0](LICENSE)
