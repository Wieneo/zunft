<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/src/assets/logo-inverse.svg">
    <img src="docs/src/assets/logo.svg" width="80" height="80" alt="">
  </picture>
</p>

<h1 align="center">Zunft</h1>

<h3 align="center">Your own AI engineering team, on your own model.</h3>

<p align="center">
  Agents that find what's wrong in your code, plan the fix, write it, review it, and check it's gone.<br>
  They run on the model you host, in sandboxes without internet, and push nothing until you ack it.
</p>

<p align="center">
  <a href="https://zunft-org.github.io/zunft/start/quickstart/"><b>Quickstart</b></a> &nbsp;·&nbsp;
  <a href="https://zunft-org.github.io/zunft/"><b>Docs</b></a> &nbsp;·&nbsp;
  <a href="https://zunft-org.github.io/zunft/start/tour/">30-minute tour</a> &nbsp;·&nbsp;
  <a href="ROADMAP.md">Roadmap</a>
</p>

<p align="center">
  <a href="https://github.com/zunft-org/zunft/actions/workflows/ci.yml"><img src="https://github.com/zunft-org/zunft/actions/workflows/ci.yml/badge.svg" alt="CI"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-Apache%202.0-4f3df5" alt="License: Apache 2.0"></a>
  <a href="#status"><img src="https://img.shields.io/badge/status-experimental-c2410c" alt="Status: experimental"></a>
  <img src="https://img.shields.io/badge/runs%20on-your%20own%20model-16133a" alt="Runs on your own model">
</p>

<br>

<img src="docs/src/assets/screenshots/work.png" alt="Zunft's Work screen: a queue of decisions on the left; on the right, a fix the Engineer made on its own for a High finding in a public GitOps repository, approved by QA, all checks passed, with an Ack and push button">

<p align="center"><sub><b>Real output, nothing staged.</b> On its own, the Engineer fixed a High finding the Auditor made in a public GitOps repository.<br>QA approved the change, 3 of 3 checks passed, and one key pushes it.</sub></p>

<br>

## What it does

🔍 **Finds what's wrong.** Point Zunft at a GitHub organisation or a GitLab group. It summarises every repository, maps how they call, use and deploy each other, and audits each one. Every finding comes with a file and line that Zunft has checked.

🛠️ **Fixes it, end to end.** The Architect plans the fix, the Engineer writes it in a sandbox, QA reviews it, and after your ack Zunft pushes the branch and hands you its pull request to open, filled in. You are its author, so your team's review rules still ask for a second person. Once it's merged, the Auditor checks the problem is really gone. When the model has nothing else to do, Zunft starts on the open findings by itself.

👀 **Reviews your team's pull requests** seconds after they open. You edit the review, ack it, and Zunft posts it.

🧠 **Remembers what your team learns.** Personal notes, and team knowledge a second engineer confirms, in every agent's briefing.

💻 **Works in your own editor.** Point OpenCode at Zunft with one address and a token. The model can then read every repository, search memory and Jira, and suggest a case for you to open.

<br>

<img src="docs/src/assets/screenshots/case.png" alt="A finished case in Zunft: Audit, Design, Implement, Review, Ship and Verify all done; the Auditor's SQL injection finding at store.go line 11 and the Architect's plan to use a parameterised query">

<p align="center"><sub><b>From finding to verified fix in ten minutes.</b> A case from Zunft's end-to-end test on a laptop (the test acks where a person would):<br>the Auditor found an SQL injection, the Architect planned the fix, the Engineer wrote it, QA approved it, and after the merge the Auditor confirmed it was gone.</sub></p>

<br>

## Why teams with private code use it

|  |  |
|---|---|
| 🔒 **Your model, your network** | Any OpenAI-compatible endpoint you run: LiteLLM, vLLM, Ollama. Agents work in sandboxes without internet, and their web searches pass checks for secrets, internal names and your own code. Nothing calls an external model. |
| ✋ **No change leaves without an ack** | Agents hold no write credentials, so this doesn't depend on a prompt. Changes, reviews and shared memory wait for an engineer. After the ack, Zunft keeps the pull request green and mergeable with at most 3 pushes of its own. |
| 🔎 **Evidence, not vibes** | Every finding's file and line, every quote in a plan, every commit in a change is checked against the code before you see it. |
| ⚖️ **Your engineers come first** | One queue in front of your model that backs off when it slows down, so the team's own tools keep their share. |

## Meet the guild

| | Agent | Its job |
|:-:|---|---|
| 🟤 | **Architect** | Plans every change: the options, the code each one rests on, one task per repository |
| 🟣 | **Engineer** | Implements each task on its own branch, asks when it's stuck, fixes failing CI on its pull requests |
| 🔴 | **QA** | Reviews your team's pull requests and Zunft's own changes; splits big ones across runs |
| 🟢 | **Indexer** | Summarises every repository and reads how they connect |
| 🟠 | **Auditor** | Finds what's wrong, and checks again once a fix is merged |
| 🔵 | **Compactor** | Drops findings that a neighbouring repository already handles, once you agree |

Each one is [OpenCode](https://opencode.ai), headless, in a Kubernetes Job or Docker container that can reach nothing but Zunft.

<img src="docs/src/assets/screenshots/map.png" alt="Zunft's map of how repositories relate, with a side panel for the k8s-agents repository: the Indexer's summary, the services it runs as, what deploys and uses it, and its open findings">

<p align="center"><sub><b>It knows how your code fits together.</b> The map of what calls, uses and deploys what, with the line in the code that shows each link, and every repository summarised.</sub></p>

## Try it

On a laptop with Go, Node, Docker and [Ollama](https://ollama.com). Zunft takes over two real open-source repositories ([podinfo](https://github.com/stefanprodan/podinfo) and the Flux example that deploys it) and gets to work:

```sh
git clone https://github.com/zunft-org/zunft && cd zunft
ollama pull qwen3.5:4b && ollama pull qwen3-embedding:0.6b
make dev-services runner-image   # once: Postgres, Keycloak, Mem0, … and the sandbox image
make dev-fresh                   # Zunft, with the two repositories to work on
make dev-web                     # in a second terminal: http://localhost:5175, log in as lena / password
```

No model at hand? `make kind-up` runs the whole Helm chart on a local kind cluster with a scripted model. Ollama on a bigger machine? [Point Zunft at it](https://zunft-org.github.io/zunft/guides/model/#ollama-on-another-machine).
The [quickstart](https://zunft-org.github.io/zunft/start/quickstart/) explains what you'll see, and [Deploy to Kubernetes](https://zunft-org.github.io/zunft/guides/deploy/) how to run it for real.

## Documentation

Everything is at **[zunft-org.github.io/zunft](https://zunft-org.github.io/zunft/)**: [how a case flows](https://zunft-org.github.io/zunft/concepts/cases-and-work/), [the agents](https://zunft-org.github.io/zunft/concepts/agents/), [what may leave your network](https://zunft-org.github.io/zunft/concepts/egress/), [connecting your editor](https://zunft-org.github.io/zunft/guides/laptop/), [every setting](https://zunft-org.github.io/zunft/reference/configuration/) and [every design decision](https://zunft-org.github.io/zunft/project/decisions/). Feeding it to a model? There's [`llms-full.txt`](https://zunft-org.github.io/zunft/llms-full.txt).

## Status

> [!WARNING]
> **Zunft is vibe coded and has not been tested in production.** Most of its code and documentation was written by an AI coding agent under human direction. It has unit and integration tests, and CI deploys it to a kind cluster on every change, but no team has run it against real repositories, Jira or GitHub yet. Treat it as an experiment and a reference design: read the code before you give it credentials.

**Built:** the six agents, cases and Work, a chat that answers from your code and knowledge, shared memory, the model endpoint for your editor, the model proxy, GitHub, GitLab and Jira Data Center as read-only sources, the GitHub App (pushes, pull requests ready to open, posted reviews, CI fixes), checked web tools, the Helm chart.
**Next:** the SRE agent with Mimir, Loki and Alertmanager, the Architect's review mode, and writing to Jira. See the [roadmap](ROADMAP.md).

## Contributing

Issues and pull requests are welcome: `make test` and `make lint` should pass, and [Develop Zunft](https://zunft-org.github.io/zunft/guides/development/) has the rest. A change that goes against one of the [decisions](https://zunft-org.github.io/zunft/project/decisions/) should say so. Please report security problems privately, as described in [SECURITY.md](SECURITY.md).

*Zunft* is German for guild: craftspeople with shared standards, shared knowledge, and a closed shop. Licensed under [Apache 2.0](LICENSE).
