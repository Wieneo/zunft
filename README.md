<p align="center"><img src="docs/assets/logo.svg" width="96" height="96" alt=""></p>

<h1 align="center">Zunft</h1>

<p align="center">A self-hosted AI hub for engineering teams: agents that review, index, audit and code on a model you run yourself, a memory the whole team shares, and a human ack before anything is written.</p>

> **Zunft** is German for guild: craftspeople with shared standards, shared knowledge, and a closed shop.

> [!WARNING]
> **Zunft is vibe coded and has not been tested in production.** Most of its code and documentation was written by an AI coding agent under human direction. It has unit and integration tests, and CI deploys it to a local kind cluster on every change, but no team has run it against real repositories, Jira or GitHub yet. Treat it as an experiment and a reference design: read the code before you give it credentials, and expect rough edges.

## What is Zunft?

Zunft runs in your Kubernetes cluster and puts a model you host yourself (any OpenAI-compatible endpoint, such as LiteLLM, vLLM or Ollama) to work for an engineering team. Specialised agents review changes, summarise and audit repositories, and implement tasks. They know the team's repositories, tickets and conventions, and they remember what the team has learned.

It's built for teams whose code must stay on internal models. Two rules hold everywhere:

- **Nothing is written without an engineer's ack.** Pushes, pull requests, reviews and memory shared with the team wait in Work, inside the case they belong to, until someone acks them. Agents hold no write credentials, so this doesn't depend on prompts.
- **Nothing internal leaves your organisation.** Agents use only the model you configure, in sandboxes without internet. Their web searches pass automatic checks for secrets, internal names, personal data and your own code. A question for an external model needs an engineer's approval, and the engineer sends it by hand.

## What works today

- **Agents in sandboxes.** Each run is [Crush](https://github.com/charmbracelet/crush), headless, in a Docker container or a Kubernetes Job without internet. It reaches only Zunft: a read-only git proxy, a model proxy and Zunft's MCP tools.
  - **QA** reviews changes and GitHub pull requests. Large changes are split across several runs and merged into one review.
  - **Engineer** implements tasks and produces a change set (a git bundle) that waits for an ack; one task may change several related repositories. It also tries to fix failing CI on its own pull requests, and works on open findings when the model is idle.
  - **Indexer** summarises every repository and reports its services and how it connects to the others.
  - **Auditor** reports what's wrong in each repository. Zunft checks the file and line of every finding before showing it.
  - **Compactor** checks findings against related repositories and proposes dismissing what another repository already handles.
  - **Architect** plans a case before the Engineer builds it: a design with options, the evidence in the code each rests on, and the tasks it would take.
- **Shared memory** on [Mem0](https://github.com/mem0ai/mem0): personal notes, and team entries that a second engineer confirms. Engineers' OpenCode and Crush reach it over MCP with a personal token, along with briefings, repository summaries and Jira search.
- **The model through Zunft:** an engineer's OpenCode or Crush can use the internal model through Zunft's own OpenAI-compatible endpoint, with one address and a personal token. The model then has Zunft's tools in reach without an MCP server: memory, briefings, every repository's summary and code, the service catalog, Jira, and suggesting a case that the engineer opens. Zunft runs the tools and shows what it looked up.
- **A model proxy** in front of your model: one priority queue, a concurrency limit that adapts to the model's latency under a hard cap, token budgets per run, and a capacity page.
- **Sources:** GitHub organisations and GitLab groups (read-only tokens, stored encrypted), Jira Data Center projects (polled, read-only), and a map of how the repositories relate.
- **The outbox:** after an ack, Zunft pushes a `zunft/` branch and, through a GitHub App, opens a draft pull request or posts a review.
- **Egress checks** for agents' web tools and for consults: gitleaks, internal names, Presidio, code fingerprints and an LLM judge.
- **Deployment:** one image, a Helm chart (with Mem0, Presidio, SearXNG and optionally CloudNativePG), GitHub Actions, and a local kind cluster.

Designed but not built yet: the SRE agent, the Architect's review mode, ingestion from Mimir, Loki, Alertmanager and Kubernetes, and writing to Jira. The [roadmap](ROADMAP.md) has the details.

## Try it

**The quickest look** needs Docker, [kind](https://kind.sigs.k8s.io), kubectl and Helm, but no model: a local cluster running on a scripted fake model.

```sh
make kind-up     # then open http://localhost:8090
make kind-down   # deletes the cluster
```

**To watch agents work on your laptop,** you need Go 1.27, Node, Docker and [Ollama](https://ollama.com) with two small models:

```sh
ollama pull qwen3.5:4b && ollama pull qwen3-embedding:0.6b
make dev-services   # Postgres, Keycloak, Mem0, Presidio and SearXNG in Docker
make dev-api        # server and worker on http://localhost:8070
make dev-web        # the UI with live reload on http://localhost:5175
```

Log in as `lena`, `jonas` or `mira` with the password `password`. **[Try it](docs/try-it.md)** walks you through memory, Crush on your laptop, a QA review, an Engineer task, the web tools and Jira in about 30 minutes. `make help` lists everything else.

To run Zunft in a cluster, see [deployment](docs/deployment.md).

## Documentation

**Getting started**

| | |
|---|---|
| [Try it](docs/try-it.md) | A 30-minute walkthrough on your laptop, with a local model |
| [Laptop setup](docs/laptop-setup.md) | Connecting OpenCode and Crush to Zunft |
| [Deployment](docs/deployment.md) | The Helm chart, agent runs as Kubernetes Jobs, kind, CI and images |
| [Configuration](docs/configuration.md) | Every `ZUNFT_*` setting |

**Concepts**

| | |
|---|---|
| [Architecture](docs/architecture.md) | Components, cases and Work, the task lifecycle, capacity |
| [Agent roles](docs/roles.md) | Engineer, QA, Indexer, Auditor, Compactor, Architect, and the planned SRE |
| [Context layer](docs/context-layer.md) | What Zunft knows about the team's repositories, services and work, and how agents get it |
| [Memory](docs/memory.md) | Kinds of memory, scopes, review, Mem0 |
| [Work organizer](docs/work-organizer.md) | Splitting work too big for one context window |
| [Egress](docs/egress.md) | What may leave your organisation, web tools and consults |
| [Security](docs/security.md) | Threat model, permissions, accounts, audit |

**Reference**

| | |
|---|---|
| [Technical architecture](docs/technical-architecture.md) | Processes, packages, the model proxy, the git proxy, data, development |
| [Tech stack](docs/tech-stack.md) | Libraries, services and the look |
| [Egress review](docs/egress-review.md) | The egress checks, the bypasses tried, and the residual risks |
| [Decisions](docs/decisions.md) | Every design decision with its reason (the docs cite them by number, D1 and up) |
| [Glossary](docs/glossary.md) | Briefing, case file, change set, outbox and the other terms |
| [Roadmap](ROADMAP.md) | What's built, what's next, and ideas |

## Principles

1. **Internal first.** Only models you run process your code, data and knowledge.
2. **Nothing leaves unless you'd publish it under your organisation's name.**
3. **A human acks every write.** Agents hold no write credentials, so this doesn't depend on prompts.
4. **Evidence decides, the LLM explains.** Zunft checks what agents claim against the code before anyone sees it.
5. **Context beats model size.** A good briefing matters more than a bigger model.
6. **Split big work, never squeeze it.**
7. **Reuse before build.** Use maintained tools; build only the glue.
8. **Everything is auditable.**

## Contributing

Issues and pull requests are welcome. `make test` runs all tests (the integration tests need Docker), and `make lint` the linters. The [decisions](docs/decisions.md) explain why things are the way they are; a change that goes against one should say so.

Please report security problems privately, as described in [SECURITY.md](SECURITY.md).

## License

[Apache License 2.0](LICENSE)
