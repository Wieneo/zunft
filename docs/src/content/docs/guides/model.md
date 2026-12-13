---
title: Choose a model
description: What model Zunft needs, how to connect it in a cluster and on a laptop, and how to run without one.
---

Zunft brings no model. It uses one you run, through any **OpenAI-compatible endpoint**: LiteLLM, vLLM, Ollama, llama.cpp's server. It needs two models there:

- **a chat model with tool calling,** for agent runs, Mem0's fact extraction and the egress judge;
- **an embedding model,** for searching memory.

:::danger[Internal models only]
Never point Zunft, or a development setup of it, at an external model provider. Agents read your code, and Zunft's rules depend on the model being yours.
:::

## What size

Zunft was designed for a mid-size open-weight model, such as a **27B Qwen with about 120k tokens of context**, behind LiteLLM. Briefings, budgets and the way large reviews are split assume a context window that size.

| Model | Good for |
|---|---|
| ~27B with long context | The design target: reviews, plans, changes, audits |
| A small local model (e.g. `qwen3.5:4b`) | Trying the flows on a laptop. Agents sometimes call tools wrongly and runs fail; extraction is rougher |
| The scripted fake (`ZUNFT_LLM_URL=fake`) | UI work and CI: no model at all, no agent results |

Before you rely on a model, check that it handles long chains of tool calls in Crush: an agent run is dozens to hundreds of them.

## In a cluster

Set the endpoint and models in the Helm values, and the key in the [secret](deploy.md#secrets) (`ZUNFT_LLM_API_KEY`):

```yaml
llm:
  url: https://litellm.example.com/v1
  model: qwen-27b
  embeddingModel: qwen3-embedding
  embeddingDims: 1024
```

`llm.embeddingDims` must be the size of the embedding model's vectors. Mem0 creates its vector table with it on the first start and doesn't resize it; if it was wrong, drop `mem0.facts` and restart Mem0.

Tell runs how large the context window is with `ZUNFT_RUN_CONTEXT_WINDOW` (120000 by default) under `env`. How many model calls Zunft makes at once is capped by `llm.maxConcurrent` (4) by day and `llm.maxConcurrentNight` (8) during `llm.night`, so engineers' own tools keep room; [Model capacity](../concepts/model-proxy.md) explains the adaptive limit below those caps.

## On a laptop

The development setup (`deploy/dev.env`) points Zunft at Ollama:

```sh
brew install ollama && brew services start ollama
ollama pull qwen3.5:4b            # chat with tool calling, about 3.4 GB
ollama pull qwen3-embedding:0.6b  # embeddings, about 0.6 GB
```

A Mac with 16 GB runs these well; the 27B model needs more memory than that. `ZUNFT_RUN_REASONING_EFFORT=none` (set in `dev.env`) turns off the small model's thinking, which otherwise makes it several times slower and sometimes ends without an answer.

**To use another endpoint,** such as your LiteLLM over VPN or [Ollama on another machine](#ollama-on-another-machine), put it in `deploy/dev.local.env`. The make targets read that file after `dev.env`, its values win, and it isn't in git:

```ini title="deploy/dev.local.env"
ZUNFT_LLM_URL=https://litellm.example.com/v1
ZUNFT_LLM_API_KEY=…
ZUNFT_LLM_MODEL=qwen-27b
ZUNFT_LLM_EMBEDDING_MODEL=qwen3-embedding
MEM0_EMBEDDING_DIMS=1024
```

`make dev-api` logs `model endpoint ready` when it reaches both models, or what's wrong: an endpoint that doesn't answer, or a model it doesn't list.

**Without any model,** `ZUNFT_LLM_URL=fake make dev-api` runs on the scripted fake: memory works (stored as written), agent runs don't produce anything. Run `make reset-db` when switching between the fake and a real model, or to another embedding model, since their embeddings don't mix.

## Ollama on another machine

When the laptop is too small for the model you want, run Ollama on a machine with a GPU and point the development setup at it. Only Zunft's process calls the model: Mem0 and agent runs go through Zunft's model proxy, so the laptop is the only machine that needs to reach Ollama.

On the GPU machine, pull the models as above and give Ollama these settings:

| Setting | Why |
|---|---|
| `OLLAMA_HOST=0.0.0.0:11434` | Ollama listens only on 127.0.0.1 otherwise. Not needed with an SSH tunnel |
| `OLLAMA_CONTEXT_LENGTH=131072` | At least `ZUNFT_RUN_CONTEXT_WINDOW`. Zunft calls Ollama's OpenAI-compatible endpoint, which can't set the context size per call, so the server's setting applies. Its default depends on the GPU's memory and can be as small as 4k |
| `OLLAMA_NUM_PARALLEL=2` | Calls it answers at once. Each needs the memory of a whole context |
| `OLLAMA_KEEP_ALIVE=-1` | Keeps the models loaded instead of unloading them after 5 idle minutes |

On Linux, add them to Ollama's service with `sudo systemctl edit ollama.service`:

```ini
[Service]
Environment="OLLAMA_HOST=0.0.0.0:11434"
Environment="OLLAMA_CONTEXT_LENGTH=131072"
Environment="OLLAMA_NUM_PARALLEL=2"
Environment="OLLAMA_KEEP_ALIVE=-1"
```

Then restart it:

```sh
sudo systemctl daemon-reload && sudo systemctl restart ollama
```

With the macOS app, set them for the app and then quit and reopen it:

```sh
launchctl setenv OLLAMA_HOST 0.0.0.0:11434
launchctl setenv OLLAMA_CONTEXT_LENGTH 131072
launchctl setenv OLLAMA_NUM_PARALLEL 2
launchctl setenv OLLAMA_KEEP_ALIVE -1
```

:::caution[No login]
Ollama doesn't ask who calls it, and the prompts carry your code. Reach it over a VPN (WireGuard, Tailscale) or an SSH tunnel, never through an open port.
:::

With a tunnel, Zunft keeps calling `http://localhost:11434/v1`, so leave `ZUNFT_LLM_URL` on localhost. Stop the laptop's own Ollama first (`brew services stop ollama`), since both want port 11434:

```sh
ssh -N -L 11434:localhost:11434 gpu-box
```

On the laptop, copy the example and set the host and the models in it:

```sh
cp deploy/dev.local.env.example deploy/dev.local.env
```

It holds the larger model's settings too, commented out: the context window, thinking, and how many runs and model calls go at once. Then `make dev-services` and `make dev-api` as usual. With the same embedding model as before, memory carries over; with another one, run `make reset-db`. To go back to the laptop's Ollama, delete `deploy/dev.local.env`.

## Your own tool against a local model

The easiest way is through Zunft: point OpenCode's or Crush's model at Zunft's model endpoint, which calls the local model and puts Zunft's tools in its reach ([Connect your laptop](laptop.md#2a-with-the-model)); the [tour](../start/tour.md) walks through it.

To try your tool against Ollama directly instead, add a provider and pin the tool to it, so it never falls back to an external provider. **OpenCode** (`opencode.json`):

```json
{
  "$schema": "https://opencode.ai/config.json",
  "share": "disabled",
  "providers": {
    "ollama": {
      "name": "Ollama",
      "package": "@opencode/ai/providers/openai-compatible",
      "settings": { "baseURL": "http://localhost:11434/v1", "apiKey": "ollama" },
      "models": {
        "qwen3.5:4b": {
          "modelID": "qwen3.5:4b",
          "name": "Qwen 3.5 4B",
          "capabilities": { "tools": true },
          "body": { "reasoning_effort": "none" },
          "limit": { "context": 32000, "output": 4096 }
        }
      }
    }
  },
  "model": "ollama/qwen3.5:4b"
}
```

**Crush** (`crush.json`):

```json
{
  "$schema": "https://charm.land/crush.json",
  "options": { "disable_metrics": true },
  "providers": {
    "ollama": {
      "name": "Ollama",
      "type": "openai-compat",
      "base_url": "http://localhost:11434/v1",
      "api_key": "ollama",
      "extra_body": { "reasoning_effort": "none" },
      "models": [
        { "id": "qwen3.5:4b", "name": "Qwen 3.5 4B", "context_window": 32000, "default_max_tokens": 4096 }
      ]
    }
  },
  "models": {
    "large": { "model": "qwen3.5:4b", "provider": "ollama" },
    "small": { "model": "qwen3.5:4b", "provider": "ollama" }
  }
}
```

Add Zunft's MCP server to the same file to give it Zunft's tools ([Connect your laptop](laptop.md#2b-tools-only-zunft-as-an-mcp-server)). The Crush configuration is tested with Crush v0.105; the OpenCode one follows OpenCode's current schema.
