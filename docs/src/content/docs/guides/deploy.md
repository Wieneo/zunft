---
title: Deploy to Kubernetes
description: Install Zunft with its Helm chart - what you bring, the values, the secrets, the database, upgrades and monitoring.
---

Zunft runs in Kubernetes from one Helm chart ([`deploy/helm/zunft`](../../../../../deploy/helm/zunft)). Try it first on a local kind cluster ([Quickstart](../start/quickstart.md)); the same chart and images go to a real cluster.

:::caution
Zunft has not been tested in production. Start with a test cluster, test repositories and a test GitHub organisation.
:::

## What you bring

- **Kubernetes** 1.30 or later, with a NetworkPolicy-capable network plugin.
- **Postgres** 15 or later with the **pgvector** extension available. Zunft and Mem0 share one database; Mem0 uses its own schema `mem0`. Both create the `vector` extension if it's missing; if the database user may not create extensions, a DBA runs `CREATE EXTENSION vector;` once. **Or** let the chart create the database as a CloudNativePG cluster (below).
- **An OIDC client** at your identity provider: confidential, standard flow, redirect URI `<baseURL>/auth/oidc/callback`, scopes `openid profile email`, and a `groups` claim if groups should show.
- **LiteLLM** (or any OpenAI-compatible gateway) with a chat model and an embedding model. Internal models only ([Choose a model](model.md)). Set `llm.embeddingDims` to the size of the embedding model's vectors (e.g. 768 for `jina-embeddings-v2-base-de`); Mem0 creates its vector table with it on the first start and doesn't resize it. If it was wrong, drop `mem0.facts` and restart Mem0.
- **An ingress** for the UI, MCP and the model endpoint for people's harnesses (`/v1`). Only the server's port 8070 goes through it; the internal port 8071 never does. Model calls stream for minutes: set the ingress's read timeout accordingly, and don't let it buffer responses. MCP sessions stay on the replica that answered their first request (D129): the Service pins each client to one replica, and the requests must keep arriving from addresses the affinity can see ([see below](#mcp-sessions-and-server-replicas)).
- **The images,** from GitHub's container registry: `ghcr.io/zunft-org/zunft`, `zunft-mem0` and `zunft-runner` ([images and tags](#images-and-tags)). If you mirror them to a private registry, set `image.repository`, `mem0.image.repository` and `runs.image.repository`, and create an image pull secret in Zunft's namespace and in the runs' namespace, where the run Jobs pull the runner image:

  ```sh
  for ns in zunft zunft-runs; do
    kubectl -n $ns create secret docker-registry registry --docker-server=<registry> \
      --docker-username=<user> --docker-password=<token>
  done
  ```

  The chart creates `zunft-runs` on the first install, so create its secret right after that, or create the namespace beforehand and set `runs.createNamespace: false`. Name the secret in both places; the runs' list takes names only:

  ```yaml
  imagePullSecrets: [{ name: registry }]
  runs:
    imagePullSecrets: [registry]
  ```


## Install

A values file, e.g. `zunft-values.yaml`:

```yaml
image:
  tag: main               # or sha-<commit>, or a released version such as 0.1.0
baseURL: https://zunft.example.com
timeZone: Europe/Berlin
oidc:
  issuer: https://sso.example.com/realms/example
  clientID: zunft
llm:
  url: https://litellm.example.com/v1
  model: qwen-27b
  embeddingModel: qwen3-embedding
  embeddingDims: 1024
  # When the chat gateway serves no embedding model, send embeddings to a second one:
  # embeddingURL: https://embeddings.example.com/v1
  # embeddingAPIKey: <its key>          # only when it differs from the litellm one
existingSecret: zunft      # see below
ingress:
  enabled: true
  className: nginx
  host: zunft.example.com
  tls: [{ secretName: zunft-tls, hosts: [zunft.example.com] }]
```

```sh
helm upgrade --install zunft deploy/helm/zunft -n zunft --create-namespace -f zunft-values.yaml
```

Every setting is in `deploy/helm/zunft/values.yaml`; Zunft's own settings are in [Configuration](../reference/configuration.md) and can be added under `env`. To connect repositories, the GitHub App and Jira, see [Connect repositories and Jira](sources.md).


### MCP sessions and server replicas

The server keeps each editor's MCP session in the process that answered its first request, so every request of a session must reach the same replica (D129). Its Service pins each client to one pod by address (`service.sessionAffinity: ClientIP`, the default), which covers direct access and local clusters. The affinity sees the address the request arrives from, so the routing *up to* the Service decides how well it holds:

- Through the ingress, the requests reach the Service from the ingress controller's address. With a single controller replica for the host, or a load balancer that hashes by the client's address, one client always arrives from the same address and stays on one server pod.
- With several controller replicas, requests of one session can arrive from different addresses and reach different server replicas — the first such request ends the session, and the editor shows *MCP server session expired* until its client reconnects. Keep one controller address for the MCP path (one controller replica or source-address hashing in front).
- Cookie affinity on the ingress does **not** do this: OpenCode's MCP client holds no cookies and never sends one back.

A broken-off session reconnects on the editor's next call, so no data is lost — only the failed call has to be repeated. `service.sessionAffinity: None` turns the pinning off again (for a single `server.replicas`, where there is nothing to pin).


## Secrets

Either let the chart create the Secret from `secrets.*` in the values, or create one yourself and name it in `existingSecret`. It holds:

| Key | What |
|---|---|
| `ZUNFT_DATABASE_URL` | `postgres://user:password@host:5432/zunft` |
| `ZUNFT_OIDC_CLIENT_SECRET` | The OIDC client's secret |
| `ZUNFT_LLM_API_KEY` | The LiteLLM key |
| `ZUNFT_LLM_EMBEDDING_API_KEY` | Optional: the second gateway's key, when `llm.embeddingURL` is set with its own key |
| `ZUNFT_MEM0_TOKEN` | Between Zunft and Mem0; any long random string |
| `ZUNFT_LLM_MEM0_TOKEN` | Mem0's token for Zunft's model proxy; any long random string |
| `SEARXNG_SECRET` | SearXNG's secret key; any long random string |
| `ZUNFT_SECRET_KEY` | Encrypts git servers' tokens in the database. Generated once if empty and kept on upgrades; **back it up** with the database, or the tokens have to be entered again |
| `ZUNFT_BRAVE_API_KEY` | Optional: the Brave Search API instead of SearXNG |

When the chart creates the Secret, it generates the three random tokens once and keeps them on upgrades.


## The database as a CloudNativePG cluster

With the [CloudNativePG](https://cloudnative-pg.io) operator installed in the cluster, the chart can create the database itself:

```yaml
postgres:
  cnpg:
    enabled: true
    instances: 2            # a primary and a standby
    storage: { size: 20Gi, storageClass: "" }
    spec:                   # merged into the Cluster's spec
      backup: {}            # set one for production: object store or the Barman Cloud plugin
```

- The Cluster `<release>-db` uses CloudNativePG's "standard" Postgres 18 image, which includes pgvector. At bootstrap the operator creates the database `zunft`, owned by `zunft`, and the `vector` extension as superuser.
- Server, worker, migrations and Mem0 read the URL from the operator's secret `<release>-db-app` (key `uri`); `secrets.databaseURL` isn't needed.
- The Cluster carries `helm.sh/resource-policy: keep`: `helm uninstall` leaves the database and its volumes. Delete it by hand when you mean to.
- Backups, monitoring (`spec.monitoring.enablePodMonitor`), affinity and Postgres parameters go into `postgres.cnpg.spec`. Without a backup, the data lives only on the cluster's volumes.
- `helm template` needs `--api-versions postgresql.cnpg.io/v1/Cluster`; against a cluster without the operator, the chart refuses with that message.
- Locally: `make kind-up KIND_DB=cnpg` installs the operator (v1.30.2) and deploys with a one-instance cluster.


## What the chart deploys

| Part | What it is |
|---|---|
| Server | `zunft serve`, 2 replicas: UI, API, MCP for laptops, the model endpoint for people's harnesses, the model proxy, MCP and runner API for runs |
| Worker | `zunft work`, a StatefulSet with 2 replicas: the job queue, the git proxy and dependencies for runs, checks, the outbox. Each keeps its own repo cache, and reads code from it for the server's model tools |
| Migrations | A Job per release revision: `zunft migrate`. Server and worker wait for it |
| Mem0 | The memory engine, Zunft's wrapper around Mem0 (`ghcr.io/zunft-org/zunft-mem0`), 2 replicas. It calls the model through Zunft's model proxy; writes are one at a time across replicas (a Postgres advisory lock) |
| Presidio | The personal-data check for everything outbound, 2 replicas. Each holds its language models in memory: 768 MiB requested, up to 2 GiB |
| SearXNG | The web search behind `search_web`, 2 replicas |
| Database (`postgres.cnpg.enabled`) | Optionally a CloudNativePG cluster with pgvector; see below |
| Network policies | Mem0, Presidio and SearXNG take requests only from the server; the server's internal port only from Mem0, the worker and agent runs; the worker's only from the server and agent runs |
| Agent runs (`runs.backend: kubernetes`, the default) | The namespace `zunft-runs` with one Job per run: see [Agent runs in Kubernetes](runs-in-kubernetes.md) |

**High availability.** Server, worker, Mem0, Presidio and SearXNG run 2 replicas each by default (`server.replicas`, `worker.replicas`, `mem0.replicas`, `presidio.replicas`, `searxng.replicas`), spread over nodes where the cluster has several, and a PodDisruptionBudget keeps one of each up while nodes are drained. None of them holds data; everything lives in Postgres. When one is down anyway, Zunft degrades rather than breaks: without Mem0, memory can't be searched or added; without Presidio, every outbound query is refused (the checks fail closed); without SearXNG, `search_web` finds nothing. Runs, reviews and approvals go on.

**Workers and running agent runs.** Workers share nothing but Postgres: the job queue spreads jobs over them, and the git and module proxies forward to the remotes, so any worker serves any run. Each worker keeps its own repo cache and fetches a repository when it first needs it; with `worker.repoCache.persistence`, in a volume of its own. A running agent run is watched by one worker, which holds a lease on it. When that worker stops (an upgrade, a drain), it hands the run over and the run goes on; another worker, or the same one restarted, watches it to its end. When a worker dies, its lease lapses after 90 seconds and another worker takes its runs over. The run's transcript notes the handover.

**Upgrading from a chart before the worker became a StatefulSet:** the old cache volume `<release>-repo-cache` stays (it was marked to be kept); delete it once the new workers run.


## Upgrades

`helm upgrade` with a new `image.tag`. The release's migration Job runs first; server and worker wait for it, then roll over. Migrations only go forward; to go back a version, restore the database from a backup taken before the upgrade.


## Watching it

- `kubectl -n zunft get pods`, and the migration Job's log, as `helm install` prints them.
- Metrics on port 9070 of the server and the worker (`/metrics`); `metrics.serviceMonitor.enabled: true` creates a ServiceMonitor for the Prometheus Operator.
- The UI's overview page shows the worker and the memory engine; the capacity page shows the model proxy.


## Images and tags

- **CI**, on every push and pull request: Go format, vet and all tests (with Postgres in Docker); the web app's type check, lint and build; the chart's lint and rendering; and `make kind-up` on a fresh kind cluster, which checks that the deployed Zunft answers.
- **Images**, for `main` and version tags: `ghcr.io/zunft-org/zunft`, `zunft-mem0` and `zunft-runner`, tagged `main`, `sha-<commit>` and, for a tag `v0.1.0`, `0.1.0`. The chart's default tag is its `appVersion` (0.1.0), which exists once `v0.1.0` is tagged; until then, set `image.tag: main`.

Every action is pinned to a commit.

## On your laptop: kind

```sh
make kind-up     # creates the cluster "zunft", builds and loads the images, installs everything
make kind-down   # deletes it
```

Then open http://localhost:8090 and log in as `lena`, `jonas` or `mira` with the password `password`. The cluster brings its own Postgres and Keycloak (`deploy/kind/services.yaml`) and runs on the scripted fake model, so it needs no Ollama. Agent runs execute as Jobs in `zunft-runs`, as in a real cluster; the fake model only answers in text, so a run there ends without a result, which still shows the whole path (Job, git proxy, model proxy, MCP, cleanup). `make kind-up` again after a change rebuilds the images and rolls them out.

Keycloak is reached as `keycloak.localtest.me:8190` from the browser and from the server alike: the name resolves to 127.0.0.1 on your machine, where kind maps the port, and to Keycloak's service inside the cluster.

