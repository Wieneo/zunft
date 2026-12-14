---
title: Agent runs in Kubernetes
description: The runs' namespace, what the chart creates in it, DNS, network policies, limits, and how to check that runs can't reach the internet.
---

By default (`runs.backend: kubernetes`), the worker starts each [agent run](../concepts/runs.md) as a Job in a namespace of its own, `zunft-runs`. Zunft itself stays in its namespace, e.g. `zunft`. Installing therefore needs the right to create that namespace and a Role and RoleBinding in it; without it, set `runs.createNamespace: false` and have someone who may create the namespace, or turn runs off with `runs.backend: none` (reviews and Engineer runs are then refused; everything else works):

## What the chart creates

| In `zunft-runs` | What it does |
|---|---|
| Namespace | Pod Security level `restricted`. Off with `runs.createNamespace: false` if the namespace is managed elsewhere |
| A Job per run | The runner image (`ghcr.io/zunft-org/zunft-runner`), as user 10001 without capabilities, with no service account token, `runs.cpus`, `runs.memoryMB` and `runs.storageGB` as limits, and the run's time limit as the Job's deadline. Deleted when the run ends |
| A Secret per run | The run's token, which the pod reads as an environment variable. It isn't written into the Job, which more people may read than Secrets. It belongs to the Job and goes with it |
| ServiceAccount `zunft-run` | The run pods' account: no API access, no token |
| Role and RoleBinding | The worker's account (`zunft-worker`, in Zunft's namespace) may create, watch and delete Jobs, read pods and their logs, and create, hand over and delete the runs' Secrets without being able to read any, only here |
| NetworkPolicy | Run pods take no connections and reach only DNS and the internal port (8071) of Zunft's server and worker: no internet, nothing else in the cluster |

## DNS

Run pods may resolve names only through the cluster's DNS, as `runs.dns` describes it. The default fits CoreDNS (`k8s-app: kube-dns` in `kube-system`) and NodeLocal DNSCache (`169.254.20.10`). If runs fail with `lookup zunft.<namespace>.svc: i/o timeout`, the cluster's DNS is elsewhere. Find it with `kubectl get pods -A -l k8s-app=kube-dns` and the `nameserver` in any pod's `/etc/resolv.conf`, and set `runs.dns` to match, e.g. on OpenShift:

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

## Isolation

**The cluster must enforce NetworkPolicies** (Calico, Cilium and most managed CNIs do; plain flannel doesn't). Without that, run pods have the internet. For a stronger sandbox than containers, set `runs.runtimeClass` to the cluster's gVisor or Kata runtime class.

**Fetch sandboxes,** which install the dependencies a run asked for ([how](../concepts/runs.md#dependencies-on-request)), run in the same namespace, labelled `app.kubernetes.io/name=zunft-fetch`. They may reach the internet, but not the cluster's own networks or the cloud's metadata address (`runs.fetch.egressExcept`).

Agent runs only propose: they hold no credentials for GitHub, Jira or anything else, and every write waits for an engineer's ack in the outbox.

**The runner checks its sandbox too.** Before anything else, it tries to connect to a public address (`ZUNFT_RUN_ISOLATION_PROBE`, `1.1.1.1:443`; nothing is sent). It goes on only once that fails, and refuses the run if the internet is still reachable after 30 seconds: "the sandbox reaches the internet … the run doesn't start". So a cluster that doesn't enforce the policy shows up as failed runs, not as runs with the internet. The wait matters too: some policy engines (kind's among them) let a new pod's first connections through until they know the pod.

To check the isolation by hand once after installing, run `deploy/kind/check-runs.sh` with access to the cluster. It starts a pod labelled like a run pod in the runs' namespace, waits a moment, and tries the internet, Mem0 and Zunft's internal port:

```sh
KUBE_CONTEXT=my-cluster RUNS_NAMESPACE=zunft-runs ZUNFT_NAMESPACE=zunft RELEASE=zunft sh deploy/kind/check-runs.sh
```

It ends with "OK: run pods reach only Zunft", or names what's wrong. CI runs it on kind for every change.

## Limits, budgets and retries

`runs.timeLimits` sets each kind of run's working time (Indexer 30m, Auditor 45m, Compactor 45m, Architect 45m, QA 60m, Engineer 90m); time its model calls wait for a slot is added, up to three times the limit (D84). `runs.tokenBudgets` sets the model tokens a run may use (2,000,000 each; 10,000,000 for all runs of a review in parts together); a run is charged each answer and the new part of each prompt (D85). `runs.contextWindow` tells the harness the model's context window, in tokens, for when it compacts a run's history (120,000 by default); set it to the server's real context length. `runs.retry` starts failed runs again on their own: an hour after they ended, at most three times in a row (D86). The same settings in `env` win over these.

```yaml
runs:
  timeLimits: { indexer: 60m, auditor: 90m }
  tokenBudgets: { auditor: 3000000 }
  retry: { after: 30m, times: 5 }
  contextWindow: 131072
```

## Without Kubernetes Jobs

`runs.backend: none` turns runs off: starting a review or a change is refused, and memory, approvals and everything else work. Outside Kubernetes, `ZUNFT_RUN_BACKEND=docker` starts each run as a container on a Docker network without internet, as on a laptop ([configuration](../reference/configuration.md#agent-runs)).
