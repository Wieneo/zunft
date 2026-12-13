# Deployment

Zunft runs in Kubernetes from one Helm chart (`deploy/helm/zunft`). Try it first on a local kind cluster; the same chart and images go to a real cluster.

> Zunft has not been tested in production ([README](../README.md)). Start with a test cluster, test repositories and a test GitHub organisation.

## What the chart deploys

| Part | What it is |
|---|---|
| Server | `zunft serve`, 2 replicas: UI, API, MCP for laptops, the model endpoint for people's harnesses, the model proxy, MCP and runner API for runs |
| Worker | `zunft work`, a StatefulSet with 2 replicas: the job queue, the git proxy and dependencies for runs (fetch sandboxes, D99), checks, the outbox. Each keeps its own repo cache, and reads code from it for the server (D116) |
| Migrations | A Job per release revision: `zunft migrate`. Server and worker wait for it |
| Mem0 | The memory engine, Zunft's wrapper around Mem0 (`ghcr.io/wieneo/zunft-mem0`), 2 replicas. It calls the model through Zunft's model proxy; writes are one at a time across replicas (a Postgres advisory lock) |
| Presidio | The personal-data check for everything outbound, 2 replicas. Each holds its language models in memory: 768 MiB requested, up to 2 GiB |
| SearXNG | The web search behind `search_web` (D70), 2 replicas |
| Database (`postgres.cnpg.enabled`) | Optionally a CloudNativePG cluster with pgvector; see below |
| Network policies | Mem0, Presidio and SearXNG take requests only from the server; the server's internal port only from Mem0, the worker and agent runs; the worker's only from the server and agent runs |
| Agent runs (`runs.backend: kubernetes`, the default) | The namespace `zunft-runs` with one Job per run; see below |

**High availability.** Server, worker, Mem0, Presidio and SearXNG run 2 replicas each by default (`server.replicas`, `worker.replicas`, `mem0.replicas`, `presidio.replicas`, `searxng.replicas`), spread over nodes where the cluster has several, and a PodDisruptionBudget keeps one of each up while nodes are drained. None of them holds data; everything lives in Postgres. When one is down anyway, Zunft degrades rather than breaks: without Mem0, memory can't be searched or added; without Presidio, every outbound query is refused (the checks fail closed); without SearXNG, `search_web` finds nothing. Runs, reviews and approvals go on.

**Workers and running agent runs.** Workers share nothing but Postgres: the job queue spreads jobs over them, and the git and module proxies forward to the remotes, so any worker serves any run. Each worker keeps its own repo cache and fetches a repository when it first needs it; with `worker.repoCache.persistence`, in a volume of its own. A running agent run is watched by one worker, which holds a lease on it. When that worker stops (an upgrade, a drain), it hands the run over and the run goes on; another worker, or the same one restarted, watches it to its end. When a worker dies, its lease lapses after 90 seconds and another worker takes its runs over. The run's transcript notes the handover.

**Upgrading from a chart before the worker became a StatefulSet:** the old cache volume `<release>-repo-cache` stays (it was marked to be kept); delete it once the new workers run.

## Agent runs

By default (`runs.backend: kubernetes`), the worker starts each run as a Job in a namespace of its own, `zunft-runs` (D76). Zunft itself stays in its namespace, e.g. `zunft`. Installing therefore needs the right to create that namespace and a Role and RoleBinding in it; without it, set `runs.createNamespace: false` and have someone who may create the namespace, or turn runs off with `runs.backend: none` (reviews and Engineer runs are then refused; everything else works):

| In `zunft-runs` | What it does |
|---|---|
| Namespace | Pod Security level `restricted`. Off with `runs.createNamespace: false` if the namespace is managed elsewhere |
| A Job per run | The runner image (`ghcr.io/wieneo/zunft-runner`), as user 10001 without capabilities, with no service account token, `runs.cpus`, `runs.memoryMB` and `runs.storageGB` as limits, and the run's time limit as the Job's deadline. Deleted when the run ends |
| A Secret per run | The run's token, which the pod reads as an environment variable. It isn't written into the Job, which more people may read than Secrets. It belongs to the Job and goes with it |
| ServiceAccount `zunft-run` | The run pods' account: no API access, no token |
| Role and RoleBinding | The worker's account (`zunft-worker`, in Zunft's namespace) may create, watch and delete Jobs, read pods and their logs, and create, hand over and delete the runs' Secrets without being able to read any, only here |
| NetworkPolicy | Run pods take no connections and reach only DNS and the internal port (8071) of Zunft's server and worker: no internet, nothing else in the cluster |

**DNS for runs.** Run pods may resolve names only through the cluster's DNS, as `runs.dns` describes it. The default fits CoreDNS (`k8s-app: kube-dns` in `kube-system`) and NodeLocal DNSCache (`169.254.20.10`). If runs fail with `lookup zunft.<namespace>.svc: i/o timeout`, the cluster's DNS is elsewhere. Find it with `kubectl get pods -A -l k8s-app=kube-dns` and the `nameserver` in any pod's `/etc/resolv.conf`, and set `runs.dns` to match, e.g. on OpenShift:

```yaml
runs:
  dns:
    to:
      - namespaceSelector: { matchLabels: { kubernetes.io/metadata.name: openshift-dns } }
        podSelector: { matchLabels: { dns.operator.openshift.io/daemonset-dns: default } }
    ports:
      - { port: 5353, protocol: UDP }
      - { port: 5353, protocol: TCP }
```

**The cluster must enforce NetworkPolicies** (Calico, Cilium and most managed CNIs do; plain flannel doesn't). Without that, run pods have the internet. Check it once after installing, see below. For a stronger sandbox than containers, set `runs.runtimeClass` to the cluster's gVisor or Kata runtime class.

Agent runs only propose: they hold no credentials for GitHub, Jira or anything else, and every write waits for an engineer's ack in the outbox.

**Time limits, token budgets and retries.** `runs.timeLimits` sets each kind of run's working time (Indexer 30m, Auditor 45m, Compactor 45m, QA 60m, Engineer 90m); time its model calls wait for a slot is added, up to three times the limit (D84). `runs.tokenBudgets` sets the model tokens a run may use (2,000,000 each; 10,000,000 for all runs of a review in parts together); a run is charged each answer and the new part of each prompt (D85). `runs.retry` starts failed runs again on their own: an hour after they ended, at most three times in a row (D86). The same settings in `env` win over these.

```yaml
runs:
  timeLimits: { indexer: 60m, auditor: 90m }
  tokenBudgets: { auditor: 3000000 }
  retry: { after: 30m, times: 5 }
```

**The runner checks its sandbox too.** Before anything else, it tries to connect to a public address (`ZUNFT_RUN_ISOLATION_PROBE`, `1.1.1.1:443`; nothing is sent). It goes on only once that fails, and refuses the run if the internet is still reachable after 30 seconds: "the sandbox reaches the internet … the run doesn't start". So a cluster that doesn't enforce the policy shows up as failed runs, not as runs with the internet. The wait matters too: some policy engines (kind's among them) let a new pod's first connections through until they know the pod.

To check the isolation by hand once after installing, run `deploy/kind/check-runs.sh` with access to the cluster. It starts a pod labelled like a run pod in the runs' namespace, waits a moment, and tries the internet, Mem0 and Zunft's internal port:

```sh
KUBE_CONTEXT=my-cluster RUNS_NAMESPACE=zunft-runs ZUNFT_NAMESPACE=zunft RELEASE=zunft sh deploy/kind/check-runs.sh
```

It ends with "OK: run pods reach only Zunft", or names what's wrong. CI runs it on kind for every change.

## What you bring

- **Kubernetes** 1.30 or later, with a NetworkPolicy-capable network plugin.
- **Postgres** 15 or later with the **pgvector** extension available. Zunft and Mem0 share one database; Mem0 uses its own schema `mem0`. Both create the `vector` extension if it's missing; if the database user may not create extensions, a DBA runs `CREATE EXTENSION vector;` once. **Or** let the chart create the database as a CloudNativePG cluster (below).
- **An OIDC client** at your identity provider: confidential, standard flow, redirect URI `<baseURL>/auth/oidc/callback`, scopes `openid profile email`, and a `groups` claim if groups should show.
- **LiteLLM** (or any OpenAI-compatible gateway) with a chat model and an embedding model. Internal models only (D4). Set `llm.embeddingDims` to the size of the embedding model's vectors (e.g. 768 for `jina-embeddings-v2-base-de`); Mem0 creates its vector table with it on the first start and doesn't resize it. If it was wrong, drop `mem0.facts` and restart Mem0.
- **An ingress** for the UI, MCP and the model endpoint for people's harnesses (`/v1`). Only the server's port 8070 goes through it; the internal port 8071 never does. Model calls stream for minutes: set the ingress's read timeout accordingly, and don't let it buffer responses.
- **The images,** from GitHub's container registry: `ghcr.io/wieneo/zunft`, `zunft-mem0` and `zunft-runner` ([CI and images](#ci-and-images)). If you mirror them to a private registry, set `image.repository`, `mem0.image.repository` and `runs.image.repository`, and create an image pull secret in Zunft's namespace and in the runs' namespace, where the run Jobs pull the runner image:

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

Every setting is in `deploy/helm/zunft/values.yaml`; Zunft's own settings are in [configuration](configuration.md) and can be added under `env`.

## Secrets

Either let the chart create the Secret from `secrets.*` in the values, or create one yourself and name it in `existingSecret`. It holds:

| Key | What |
|---|---|
| `ZUNFT_DATABASE_URL` | `postgres://user:password@host:5432/zunft` |
| `ZUNFT_OIDC_CLIENT_SECRET` | The OIDC client's secret |
| `ZUNFT_LLM_API_KEY` | The LiteLLM key |
| `ZUNFT_MEM0_TOKEN` | Between Zunft and Mem0; any long random string |
| `ZUNFT_LLM_MEM0_TOKEN` | Mem0's token for Zunft's model proxy; any long random string |
| `SEARXNG_SECRET` | SearXNG's secret key; any long random string |
| `ZUNFT_SECRET_KEY` | Encrypts git servers' tokens in the database. Generated once if empty and kept on upgrades; **back it up** with the database, or the tokens have to be entered again |
| `ZUNFT_BRAVE_API_KEY` | Optional (D70) |

When the chart creates the Secret, it generates the three random tokens once and keeps them on upgrades.

## Upgrades

`helm upgrade` with a new `image.tag`. The release's migration Job runs first; server and worker wait for it, then roll over. Migrations only go forward; to go back a version, restore the database from a backup taken before the upgrade.

## Watching it

- `kubectl -n zunft get pods`, and the migration Job's log, as `helm install` prints them.
- Metrics on port 9070 of the server and the worker (`/metrics`); `metrics.serviceMonitor.enabled: true` creates a ServiceMonitor for the Prometheus Operator.
- The UI's overview page shows the worker and the memory engine; the capacity page shows the model proxy.

## On your laptop: kind

```sh
make kind-up     # creates the cluster "zunft", builds and loads the images, installs everything
make kind-down   # deletes it
```

Then open http://localhost:8090 and log in as `lena`, `jonas` or `mira` with the password `password`. The cluster brings its own Postgres and Keycloak (`deploy/kind/services.yaml`) and runs on the scripted fake model, so it needs no Ollama. Agent runs execute as Jobs in `zunft-runs`, as in a real cluster; the fake model only answers in text, so a run there ends without a result, which still shows the whole path (Job, git proxy, model proxy, MCP, cleanup). `make kind-up` again after a change rebuilds the images and rolls them out.

Keycloak is reached as `keycloak.localtest.me:8190` from the browser and from the server alike: the name resolves to 127.0.0.1 on your machine, where kind maps the port, and to Keycloak's service inside the cluster.

## CI and images

GitHub Actions (`.github/workflows`):

- **CI**, on every push and pull request: Go format, vet and all tests (with Postgres in Docker); the web app's type check, lint and build; the chart's lint and rendering; and `make kind-up` on a fresh kind cluster, which checks that the deployed Zunft answers.
- **Images**, for `main` and version tags: `ghcr.io/wieneo/zunft`, `zunft-mem0` and `zunft-runner`, tagged `main`, `sha-<commit>` and, for a tag `v0.1.0`, `0.1.0`. The chart's default tag is its `appVersion` (0.1.0), which exists once `v0.1.0` is tagged; until then, set `image.tag: main`.

Every action is pinned to a commit.
