# Zunft's memory engine

A small HTTP service around the [mem0ai](https://pypi.org/project/mem0ai/) library, pinned to one version. Zunft calls it to turn text into facts, and to find them again. Everything else (scopes, review, expiry, who may see what) lives in Zunft ([memory](https://zunft-org.github.io/zunft/concepts/memory/)).

- **Storage:** Zunft's Postgres, in its own schema (`mem0`, table `facts`), with pgvector. The service creates the schema and the `vector` extension if they're missing.
- **Models:** through Zunft's model proxy (`/llm/v1` on the server's internal port), which picks the model and counts the calls against Zunft's share. Mem0 holds only the proxy's token, no model credentials. One model call per add with extraction, plus embeddings.
- **Only Zunft calls it:** every request except `/healthz` needs the bearer token.
- **Nothing leaves the organisation:** Mem0's telemetry and its notice downloads are forced off before Mem0 is loaded, and the service refuses to start if they aren't. The model URLs are required, so Mem0 can't fall back to api.openai.com. spaCy isn't installed: Mem0 would download a language model at runtime.

## API

| Request | What it does |
|---|---|
| `POST /v1/facts` `{text, group, verbatim}` | Stores text. The model extracts facts from it (none, one or several); with `verbatim` the text is stored as it is. New text is compared only with facts of the same `group` (Zunft uses one group per scope, and per person for personal memory). Returns `{facts: [{id, text}]}`. |
| `POST /v1/search` `{query, limit, threshold?}` | Semantic and keyword search over all facts. Returns `{hits: [{id, score}]}`, best first; hits below `threshold` are left out (default: `MEM0_SEARCH_THRESHOLD`). Zunft filters the hits by its own table and its own minimum score. |
| `PUT /v1/facts/{id}` `{text}` | Replaces a fact's text. `404` for unknown facts. |
| `DELETE /v1/facts/{id}` | Deletes a fact; unknown facts are fine. |
| `GET /healthz` | `{ok: true}`, no token needed. |

In the pinned version, Mem0 only **adds** facts: extraction never changes or deletes existing ones, so nothing is rewritten behind a reviewer's back. If an upgrade brings back updates or deletes, the service logs an error and ignores them.

## Settings

| Variable | Meaning |
|---|---|
| `MEM0_SERVICE_TOKEN` (or `_FILE`) | The token Zunft sends (`ZUNFT_MEM0_TOKEN` on Zunft's side). Required. |
| `MEM0_DATABASE_URL` | Postgres, e.g. `postgresql://zunft:…@postgres:5432/zunft`. Required. |
| `MEM0_DATABASE_SCHEMA` | Schema for Mem0's tables. Default `mem0`. |
| `MEM0_LLM_URL`, `MEM0_LLM_MODEL`, `MEM0_LLM_API_KEY` | Zunft's model proxy, e.g. `http://zunft-internal:8071/llm/v1`, and its token (`ZUNFT_LLM_MEM0_TOKEN` on Zunft's side). The proxy sets the model, but Mem0 requires a name. |
| `MEM0_LLM_REASONING_EFFORT` | e.g. `medium` or `none`. Empty: the model's default. |
| `MEM0_EMBEDDING_URL`, `MEM0_EMBEDDING_MODEL`, `MEM0_EMBEDDING_API_KEY` | The embedding model. The URL and key default to the LLM's. The model is required. |
| `MEM0_EMBEDDING_DIMS` | The embedding model's dimensions, e.g. `1024` for `qwen3-embedding:0.6b`. Required. Changing it means a new table. |
| `MEM0_SEARCH_THRESHOLD` | The lowest score a hit needs for `search` to return it, `0.1` by default (Mem0's own threshold; `search` doesn't return below it). Zunft gates again by `ZUNFT_MEMORY_MIN_SCORE`: this setting only trims what Mem0 already ranks below it. Only raise it when the [live test](../internal/memory/mem0_live_test.go) shows a gap between relevant hits and unrelated ones. |
| `MEM0_LOG_LEVEL` | Default `INFO`. |

In development, `make dev-services` builds and starts it on `http://localhost:8072`. It calls the model through Zunft's proxy on the host, so memory can only be added while `make dev-api` runs ([the tour](https://zunft-org.github.io/zunft/start/tour/)).

## Upgrading Mem0

1. Change the version in `requirements.txt`.
2. Read the new version's `mem0/memory/telemetry.py`, `notices.py` and the `add` path in `memory/main.py`: telemetry must still be switched off by `MEM0_TELEMETRY`, and `add` must still only add.
3. Regenerate the pins: build the image, then `docker run --rm --entrypoint pip <image> freeze --exclude pip` into `constraints.txt` (keep the two comment lines).
4. Run `go test ./internal/memory -run Mem0Live` against it (see the test for the variables), and try the [walkthrough](https://zunft-org.github.io/zunft/start/tour/).
