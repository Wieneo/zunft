---
title: Develop Zunft
description: Run Zunft from source, the make targets, tests, end-to-end scenarios, and how to contribute.
---

Everything in Zunft runs on a laptop: Docker Compose for the services, fakes for Jira and GitHub, Docker for agent runs, and any OpenAI-compatible model or a scripted fake.

```
 ┌── your laptop ─────────────────────────────────────────────────────────┐
 │  make dev-services   Postgres + pgvector, Keycloak (dev SSO), Mem0,    │
 │                      Presidio, SearXNG                                 │
 │  make dev-api        Zunft's server and worker in one process (:8070)  │
 │  make dev-web        the UI with live reload (:5175), proxies the API  │
 │                                                                        │
 │  Runs                Docker containers from the runner image           │
 │  Integrations        fakes of Jira and GitHub                          │
 │  Model               Ollama, your gateway over VPN, or the fake        │
 └────────────────────────────────────────────────────────────────────────┘
```

You need Go 1.27, Node, Docker, and Ollama or another [model](model.md). Log in as `lena`, `jonas` or `mira` with the password `password`.

## Make targets

| Target | What it does |
|---|---|
| `make dev-services` | Starts Postgres (pgvector), Keycloak, Mem0, Presidio and SearXNG in Docker |
| `make dev-stop` | Stops them again, and any agent runs left behind; the data stays for the next `make dev-services` |
| `make dev-api` | Runs server and worker in one process against them |
| `make dev-fresh` | Empties the database, runs `dev-api` and adds two upstream example repositories for Zunft to take over ([quickstart](../start/quickstart.md#watch-agents-work-on-real-code)) |
| `make dev-web` | The Vite dev server for the UI |
| `make runner-image` | The image agent runs execute in |
| `make reset-db` | Empties the dev database, memory included |
| `make generate` | Regenerates sqlc code, the OpenAPI spec and the UI's API types |
| `make test` | All tests (the integration tests need Docker) |
| `make lint` | The Go and frontend linters |
| `make kind-up`, `make kind-down` | The Helm chart on a local kind cluster |

`make help` lists the rest.

`deploy/dev.env` holds the development settings. For settings only your machine needs, such as [a model on another machine](model.md#ollama-on-another-machine), copy `deploy/dev.local.env.example` to `deploy/dev.local.env`: the make targets read it after `dev.env`, and it isn't in git.

## Fakes

`deploy/dev.env` switches on:

- **a fake Jira Data Center** (`ZUNFT_FAKE_JIRA`) with a made-up project `PAY` at `http://localhost:8071/fake-jira`;
- **a fake GitHub** (`ZUNFT_FAKE_GITHUB`) with the App installed on a sample repository `example-org/payments-api`. Its pages open pull requests as a person, also the one for a change Zunft pushed, approve them and fail their checks, as check runs or as the commit statuses of a CI system outside GitHub, so the whole pull request flow works offline;
- **local repositories** (`ZUNFT_ALLOW_LOCAL_REPOS`): an absolute path works as a remote.

`ZUNFT_LLM_URL=fake` adds the scripted fake model: chat answers from a script, Mem0's input stored as one fact, embeddings computed from words. UI work and CI need no model at all.

## End-to-end scenarios

`make e2e` drives a flow through the API, headlessly, against throwaway repositories, and acks where a person would. It exercises the model proxy, Zunft's tools and the run lifecycle together, so it's a quick check of an image or configuration change.

| `SCENARIO=` | What it drives |
|---|---|
| `qa` (default) | A QA review of a change on a branch; prints the verdict and comments |
| `engineer` | A change to a service and the repository that deploys it: the Architect's plan, the Engineer on its tasks, QA before each ack, the push to both |
| `architect` | The same path, checked for the plan: its evidence and one task per repository |
| `finding` | An audit of a repository with a planted flaw, a case from the finding fixed and merged, and the Auditor checking it again |
| `all` | All of them |

To review your own repository, run `python3 scripts/e2e.py --repo <path> --base main --head <branch>`. With a small local model, the scenarios take from minutes to an hour, and the model doesn't always manage.

## Tests

- **Go:** unit tests with fakes (an in-memory memory engine instead of Mem0), and integration tests with testcontainers (Postgres with pgvector in Docker). The API is tested over real sessions, the login against a fake identity provider.
- **UI:** svelte-check and vitest.
- **Opt-in:** a test against a running Mem0, and `TestJudgeLive` against a real model.
- **CI** (GitHub Actions) runs all of these, lints the Helm chart, deploys it to a fresh kind cluster and checks that run pods can't reach the internet. Every action is pinned to a commit.

## Repository layout

```
zunft/
├── cmd/zunft/          one binary: serve, work, run, dev, migrate, openapi, version
├── internal/           the packages; role prompts in internal/runs/roles/
├── web/                the SvelteKit UI, embedded into the binary
├── mem0/               the memory engine: Mem0 behind a small HTTP API (Python)
├── images/             Dockerfiles: zunft (server and worker), runner (agent runs)
├── deploy/             docker-compose.yml and dev.env, helm/, kind/, keycloak/, searxng/
├── docs/               this site (Astro Starlight); pages in docs/src/content/docs/
├── scripts/            e2e.py, examples.py
├── api/openapi.json    generated
└── tools/go.mod        sqlc and other tools, via go tool
```

[Architecture](../project/architecture.md) describes the packages and how a new agent or kind of run fits in.

## The docs

The pages are Markdown in `docs/src/content/docs/`. Link between them with relative links to the `.md` files, so they work on GitHub too; the build turns them into the site's addresses, links to code into GitHub links, and decision numbers such as D99 into links to the [decisions](../project/decisions.md). A broken link fails the build.

```sh
cd docs
npm install
npm run dev      # http://localhost:4321/zunft/
npm run build    # what CI publishes to GitHub Pages
```

## Contributing

Issues and pull requests are welcome. `make test` and `make lint` should pass. The [decisions](../project/decisions.md) explain why things are the way they are; a change that goes against one should say so, and a new design decision gets a row there, in the same change.

Please report security problems privately, as described in [SECURITY.md](../../../../../SECURITY.md).
