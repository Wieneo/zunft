---
title: Quickstart
description: Three ways to see Zunft running, from a look around without any model to agents at work on real code.
---

Pick how much you want to see. All three run on your laptop, and nothing leaves it; only the model can run elsewhere, on a machine of your own.

| | You need | You see |
|---|---|---|
| [**Look around**](#look-around-no-model-needed) | Docker, kind, kubectl, Helm | The UI and the whole Helm deployment, on a scripted fake model |
| [**Watch agents work**](#watch-agents-work-on-real-code) | Go, Node, Docker, Ollama (here or on a GPU machine) | Agents summarising, auditing and fixing two real open-source repositories |
| [**Take the tour**](tour.md) | The same, plus OpenCode or Crush | Memory, your own laptop agent, a review, a change and the chat, step by step |

To run Zunft in a real cluster, see [Deploy to Kubernetes](../guides/deploy.md).

## Look around (no model needed)

This deploys Zunft's Helm chart to a local [kind](https://kind.sigs.k8s.io) cluster, with its own Postgres and Keycloak, on a scripted fake model.

```sh
git clone https://github.com/zunft-org/zunft.git && cd zunft
make kind-up     # builds the images and installs everything; a few minutes the first time
```

Open http://localhost:8090 and log in as `lena`, `jonas` or `mira` with the password `password`. When you're done:

```sh
make kind-down   # deletes the cluster
```

The fake model answers only in text, so agent runs start as Kubernetes Jobs and end without a result. That still shows the whole path: the Job, the git proxy, the model proxy and the cleanup.

## Watch agents work on real code

This runs Zunft from source with a small local model, and hands it two upstream repositories pinned to a commit: [podinfo](https://github.com/stefanprodan/podinfo) 6.11.2, a small Go web service with four problems upstream fixed in later releases, and [Flux's kustomize-helm example](https://github.com/fluxcd/flux2-kustomize-helm-example), which deploys it.

You need Go 1.27, Node, Docker and [Ollama](https://ollama.com).

1. **Pull two small models** (about 4.5 GB):

   ```sh
   ollama pull qwen3.5:4b            # chat with tool calling
   ollama pull qwen3-embedding:0.6b  # embeddings for search
   ```

   :::tip[Ollama on a machine with a GPU?]
   Pull the models there instead, and point Zunft at it before step 2: copy `deploy/dev.local.env.example` to `deploy/dev.local.env` and set the host in it ([Ollama on another machine](../guides/model.md#ollama-on-another-machine)). A larger model there makes the agents more reliable.
   :::

2. **Start the services and build the run image** (the first time takes a few minutes):

   ```sh
   make dev-services   # Postgres, Keycloak, Mem0, Presidio and SearXNG in Docker
   make runner-image   # what agent runs execute in: Crush, git, Go, Python, language servers
   ```

3. **Start Zunft with the example repositories**, in two terminals:

   ```sh
   make dev-fresh      # terminal 1: an empty database, the server and worker, and the two repositories
   make dev-web        # terminal 2: the UI on http://localhost:5175
   ```

4. **Open http://localhost:5175** and log in as `lena` with the password `password`.

Nothing else is set up, and Zunft takes it from there. Within minutes the **Indexer** summarises both repositories and reads how they connect. Then the **Auditor** audits them, and when the model is free, the **Engineer** takes on what the Auditor found. Watch it under **Guild → Runs**, where each run shows its steps live, and on **Knowledge**, which opens on the map of the two repositories. Meanwhile, ask the **Chat** about them, e.g. *How does podinfo get deployed?*: the model reads their code to answer, and says what each answer rests on.

Each fix is a case: the Architect plans it, the Engineer implements it, Zunft checks the commits and QA reviews them. Then the change waits for you in **Work › Needs you**, with its diff, QA's review and the checks. **Ack and push** pushes the branch, but only to a local copy: Zunft's remotes are fresh bare repositories in your cache directory, so nothing goes back upstream.

:::note[A small model is enough to see the flow, not to judge it]
With `qwen3.5:4b`, agents sometimes call tools wrongly and runs fail. Zunft is designed for a larger model, such as a 27B Qwen. To use one you already run, see [Choose a model](../guides/model.md), or run it with [Ollama on another machine](../guides/model.md#ollama-on-another-machine).
:::

To start over, stop `make dev-fresh` and run it again. When you're done, stop `make dev-fresh` and `make dev-web`, then run `make dev-stop`: it stops the services in Docker and keeps their data for next time. Without Ollama, `ZUNFT_LLM_URL=fake make dev-api` runs Zunft on the scripted fake model: the UI and memory work, agent runs don't produce anything.

## Next

- [A 30-minute tour](tour.md): memory, OpenCode on your laptop, a QA review, an Engineer task and the chat, step by step.
- [Cases and Work](../concepts/cases-and-work.md): what you're looking at in Work.
- [The agents](../concepts/agents.md): what each agent does, and when.
