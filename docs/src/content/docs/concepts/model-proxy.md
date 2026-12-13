---
title: Model capacity
description: How Zunft shares your model with your engineers - one priority queue, a concurrency limit that adapts to latency, and token budgets per run.
---

Zunft is designed for a mid-size open-weight model that the team's engineers use too, from their own OpenCode and Crush, and that may never have been load-tested. Long-context runs use a lot of GPU memory for cached context: one GPU may serve only a few near-full-context requests at once. So Zunft **starts conservatively, measures, and backs off** as soon as the model slows down. Engineers come first.

Every model call from an agent run, from Mem0 and from Zunft's own work goes through the **model proxy** in the server: an OpenAI-compatible endpoint (`/llm/v1`) on the internal port, which the ingress never routes to. It holds the only model credentials.

## What happens to a call

```
Crush in a run, or Mem0
   │  POST /llm/v1/chat/completions   (API key = run token or service token)
   ▼
Zunft's model proxy (any server replica)
   1. Identify   token → caller and priority; for a run: is it still active?
   2. Wait       priority queue, adaptive limit, hard cap
   3. Budget     does the run have tokens left?
   4. Normalise  set the configured model; ask for token usage in the stream;
                 put the thinking under the name the model's server reads
   5. Forward    ──────► your gateway (Zunft's key) ──► your model
   6. Stream     back to the caller as it arrives
   7. Record     tokens, wait, time to first token, duration, errors
```

- **Cancelling a run stops its model use at once:** the proxy refuses calls from runs that ended.
- **Callers can't pick another model:** the proxy sets the configured one on every call.
- **The model gets its thinking back.** Crush sends the model's thinking back with each answer as `reasoning_content`, which Ollama doesn't read. The proxy puts it under the name the model's server sends it by (`reasoning` for Ollama), learned from the first answer with thinking in it. gpt-oss without its thinking writes tool calls as text and gets tool names wrong (D118).
- **A looping agent can't burn the GPUs:** each run has a token budget, counted from the usage figures. A run is charged each answer and the new part of each prompt, not the history it resends.
- **Embeddings don't queue:** they're short and run on their own model.
- **People's calls don't queue either.** An engineer's harness can use the model through Zunft's model endpoint ([Connect your laptop](../guides/laptop.md#2a-with-the-model)). Those calls take no slot at the gate and don't move the limit, so engineers never wait behind the agents; when the model slows down, the agents still back off. They're recorded like every call, as one group (`person/harness`), never per person.

## Priorities

Chat calls queue by priority, highest first:

1. Mem0's fact extraction (an engineer's tool is waiting for it)
2. QA runs, including the parts of large reviews, and the egress judge
3. Architect, Engineer and Compactor runs
4. Indexer and Auditor runs, and reading finished Jira issues

A waiting call moves up one class every 30 seconds, so low-priority work is delayed by a busy model but never starved. Time a run waits for a slot doesn't use up its time limit, up to three times the limit.

## The adaptive limit

Zunft doesn't rely on one fixed number. It adjusts how many calls run at once the way TCP adjusts its sending rate, using the AIMD limit from [go-concurrency-limits](https://github.com/platform-go/go-concurrency-limits):

- start low: 2 calls at once (`ZUNFT_LLM_START_CONCURRENT`);
- add one when a call was fast while every slot was busy;
- halve when a call fails, is rate limited, or is slow: first token after more than 10 s (`ZUNFT_LLM_TARGET_TTFT`), or fewer than 15 output tokens per second (`ZUNFT_LLM_TARGET_TOKENS_PER_SECOND`);
- never go above the hard cap: 4 during working hours, 8 at night (`ZUNFT_LLM_MAX_CONCURRENT`, `ZUNFT_LLM_MAX_CONCURRENT_NIGHT`, `ZUNFT_NIGHT`).

The limit holds for all server replicas together: they share one gate in Postgres, and it is kept across restarts.

## Measuring

**Guild → Model capacity** shows the settings and every call: who made it, how long it waited, time to first token, duration and tokens. The same numbers are Prometheus metrics (`zunft_llm_*`) on the ops port. After the first weeks, tune the defaults from these numbers rather than guesses. Prompts and answers aren't kept there; a run's transcript has them.

## Why not let runs call the gateway directly?

LiteLLM can cap a key's parallel requests and spend, but it knows nothing about runs or priorities. It can't put a pull request's review ahead of a nightly audit, back off when the model slows down, stop a cancelled run, or tie a call to a run's transcript. The proxy also means runs and Mem0 hold no gateway credentials, and runs need no network destination besides Zunft.

It isn't a second gateway: your gateway still routes models. Engineers' laptops talk to it directly, or use the model through Zunft's model endpoint, which calls this proxy.

## Related

- [Choose a model](../guides/model.md): what to run, and how to connect it.
- [Configuration: Model](../reference/configuration.md#model): every setting.
