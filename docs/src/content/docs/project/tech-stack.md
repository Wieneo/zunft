---
title: Tech stack and look
description: The libraries and services Zunft is built from, and the look of its UI.
---

Zunft uses a conventional Go and SvelteKit stack, so there's little new to learn. How the pieces fit together is in [Architecture](architecture.md).

## Backend (Go)

| Area | Choice | Note |
|---|---|---|
| Language | Go 1.27 | One binary with roles: `serve`, `work`, `run`, `dev`, `migrate`, `openapi`, `version` |
| HTTP | chi v5 | |
| REST API | Huma v2 | Code-first OpenAPI; the UI's TypeScript types are generated from it |
| Database | PostgreSQL 18 with pgvector | The pgvector image for Postgres 18 in development |
| Database access | pgx v5 + sqlc | |
| Migrations | goose | |
| Job queue | River | Runs on Postgres; priorities, per-queue limits, periodic jobs. Dependencies between sub-tasks live in Zunft's own tables (D26). |
| Sessions and SSO | scs v2 with pgxstore, go-oidc v3, x/oauth2 | |
| Configuration | caarlos0/env | |
| Logging | log/slog | Structured JSON |
| MCP server | modelcontextprotocol/go-sdk | The official Go SDK; typed tools with JSON-schema validation |
| Model proxy | `net/http/httputil` reverse proxy | In every server replica, with the adaptive limiter and metering |
| Adaptive limiter | go-concurrency-limits 1.0.2 | A Go port of Netflix's concurrency-limits. Zunft uses its AIMD limit; the priority queue around it is Zunft's own |
| GitHub | go-github | The App signs its own JWTs and asks for down-scoped installation tokens; webhook signature checks |
| GitLab | gitlab.com/gitlab-org/api/client-go | Listing a group's repositories |
| Jira | A small typed client of Zunft's own | Only a few Data Center REST endpoints |
| Kubernetes | client-go | Run Jobs |
| Docker sandbox | Docker Engine Go client (moby) | Starts the same runner image as in a cluster |
| Git | git CLI | Repo cache, change bundles, diffs |
| Git proxy | `net/http/httputil` reverse proxy | Forwards only fetches (git's HTTP protocol) and adds the read-only credential |
| Metrics | prometheus/client_golang | |
| Secret scanning | gitleaks v8, used as a library | For outbound text and change sets |
| Web pages as text | go-readability (main content) and html-to-markdown | |
| Tests | Go testing, testcontainers-go | Integration tests start Postgres with pgvector in Docker |

## Services

| Service | Choice | Note |
|---|---|---|
| Memory engine | `mem0ai` library 2.2.1, behind a small FastAPI service of Zunft's own (`mem0/`) | Python; Zunft's Postgres (pgvector) as its vector store, in its own schema; no graph store; telemetry forced off |
| Personal-data detection | Presidio analyzer | Official container image; patterns only (D71) |
| Web search for agents | A self-hosted SearXNG; the Brave Search API as the alternative | D70 |
| SSO in development | Keycloak 26 | Development only; any OIDC provider in production |
| Postgres in production | The Postgres you already run, or CloudNativePG | Needs the pgvector extension |

## Agent runtime

| Part | Choice |
|---|---|
| Harness | Crush, headless (`crush run`); only Crush for now (D68) |
| Run image | Debian with git, Crush, the `zunft` binary, Go, Python and the language servers (`images/runner`) |
| Isolation | A Kubernetes Job in `zunft-runs`, or a Docker container on a network without internet; a gVisor or Kata RuntimeClass if the cluster has one; default-deny network policy |

## Frontend

SvelteKit as an SPA (static adapter) with Svelte 5, TypeScript, Tailwind CSS 4, shadcn-svelte (bits-ui), TanStack Query, openapi-typescript + openapi-fetch, Lucide icons, svelte-sonner and mode-watcher. ESLint, Prettier and svelte-check.

| Need | Choice | Why |
|---|---|---|
| Map of how repositories relate (D87) | elkjs (ELK's layered layout, in a web worker) places the boxes and routes the lines at right angles; Svelte draws them as SVG; d3-zoom and d3-transition pan and zoom | ELK is the Eclipse layout engine, made for diagrams with direction and groups: it keeps boxes apart and routes lines between groups. Cytoscape.js with fcose, the first try, is a force layout: boxes overlapped and a hub with many links became a starburst |
| Diff view for change sets and reviews | jsdiff (`diff`) parses the unified diff; a small Svelte component renders it as text | Pinned, no dependencies, no HTML injected into the page |
| Fonts | Fontsource packages, bundled | No font is loaded from elsewhere |

## Look

The guild hall (D82, D101, D106), built from shadcn-svelte components. A top bar with three areas: **Work** (everything that waits for a person, and every case from its trigger to done: the agents at work on a band, then *Needs you* as a queue with the selected case beside it, the cases that are stuck, new findings, knowledge to confirm, the pipeline by stage, and what ended this week), **Knowledge** (opening on the map of how the repositories relate, D87; the repositories with their services as a second view, team memory, Jira, and the records of findings and consults) and **Guild** (the agents, their runs, model capacity); **Settings** (sources, internal names, audit log) apply to the whole team and open from a gear in the top bar; the avatar holds only what's yours: your tokens and logging out. **New case** in the top bar opens a case: a change, said in a repository, a title and what should change, which then goes its way from the Architect's plan on (D112); or a review of a branch. Nobody picks an agent. A case's page adds a change to it. What agents do for one repository on request (summarise it, audit it, check its findings) is on the repository's page. Work and the pages that show a list beside the selected item fill the window and never scroll as a whole: only the list and the item do. Pages about one thing (a case, a repository, a task, a run) scroll as a page, with a decision's bar in reach at the bottom of the window; a case's page and the case in Work open with the same head and the same rail of stages. Each agent has a colour and an icon, always next to its name. The UI shows only what Zunft records: a run is queued, starting its sandbox, with the agent at work, or reporting; an agent's state is its runs.

| Token | Value | Used for |
|---|---|---|
| Primary | `#4f3df5` | Actions, links, selection |
| Ink | `#16133a`, muted `#5b587a` | Text |
| Surfaces | `#f6f5fd` (bands, panels), `#efedff` (active menu item), lines `#e7e4f4` | |
| Agents | Indexer `#0b8a7c`, Auditor `#c4500b`, Compactor `#0369a1`, Architect `#8a5a14`, Engineer `#6d3fe0`, QA `#c2255c` | An agent's badge, never its text |
| Attention | `#c2410c` (counts), `#a8430a` (text), `#fff4ec` (background) | Only where something needs a person |
| Blocking | `#b42318` | Failed checks, destructive actions |
| Fonts | Bricolage Grotesque (headings), Inter (text), JetBrains Mono (code) | Bundled with the UI; no font is loaded from elsewhere |

## Build and deploy

- **Makefile:** `make help` lists the targets; sqlc and other tools run via `go tool` from `tools/go.mod`.
- **CI:** GitHub Actions for tests, lint, the Helm chart, a kind deployment, images, and this site (Astro Starlight on GitHub Pages).
- **Images:** `zunft` (server and worker, UI embedded), `zunft-mem0` (the memory engine) and `zunft-runner` (the run image).
- **Deployment:** a Helm chart in `deploy/helm/zunft`.
