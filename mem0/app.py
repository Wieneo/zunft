"""Zunft's memory engine: a thin HTTP service around the mem0ai library.

Zunft calls it to add, search, update and delete facts. Scopes, review, expiry and access
control live in Zunft; this service only turns text into facts and finds them again. Only
Zunft may call it (bearer token), and it talks only to Postgres and the configured model.
"""

import os

# Mem0 sends telemetry to PostHog and fetches notices from GitHub unless this is off. Nothing
# may leave the company, so it is forced off before mem0 is imported, and checked below.
os.environ["MEM0_TELEMETRY"] = "false"
# Without an explicit base URL, Mem0 falls back to these variables and then to api.openai.com.
# The URLs below are required, and these are removed so nothing can redirect the calls.
for _var in ("OPENAI_BASE_URL", "OPENROUTER_API_KEY", "OPENAI_API_KEY"):
    os.environ.pop(_var, None)

import hmac  # noqa: E402
import json  # noqa: E402
import logging  # noqa: E402
import threading  # noqa: E402
from collections.abc import Iterator  # noqa: E402
from contextlib import contextmanager  # noqa: E402

import psycopg  # noqa: E402
from psycopg import sql  # noqa: E402
from fastapi import Depends, FastAPI, HTTPException, Request  # noqa: E402
from fastapi.responses import Response  # noqa: E402
from mem0 import Memory  # noqa: E402
from mem0.memory import telemetry  # noqa: E402
from psycopg.conninfo import make_conninfo  # noqa: E402
from pydantic import BaseModel, Field  # noqa: E402

if telemetry.MEM0_TELEMETRY:
    raise SystemExit("Mem0 telemetry must be off")

log = logging.getLogger("zunft-mem0")

# All facts live under one Mem0 user. Zunft decides who sees what from its own table.
NAMESPACE = "zunft"

# Guides extraction towards what Zunft stores: facts about services and ways of working,
# written so they make sense on their own.
INSTRUCTIONS = """The text comes from a software engineer or a coding agent on our team.
Extract facts about our services, repositories, tools, conventions and ways of working.
Write each fact so it makes sense on its own, in plain technical language.
Keep names, commands, paths and identifiers exactly as written.
Do not describe the speaker ("The user ..."); state the fact itself.
Skip greetings, questions and anything that is not a lasting fact.
Never keep secrets, credentials or personal data."""


def setting(name: str, default: str | None = None) -> str:
    value = os.environ.get(name, default)
    if not value:
        raise SystemExit(f"{name} is required")
    return value


def secret(name: str) -> str:
    path = os.environ.get(name + "_FILE")
    if path:
        with open(path) as f:
            return f.read().strip()
    return setting(name)


def mem0_config() -> dict:
    dims = int(setting("MEM0_EMBEDDING_DIMS"))
    llm_url = setting("MEM0_LLM_URL")
    llm = {
        "model": setting("MEM0_LLM_MODEL"),
        "openai_base_url": llm_url,
        "api_key": os.environ.get("MEM0_LLM_API_KEY") or "none",
        "temperature": 0,
    }
    effort = os.environ.get("MEM0_LLM_REASONING_EFFORT", "")
    if effort:
        # Mem0 sends reasoning_effort only for models it treats as reasoning models.
        llm |= {"is_reasoning_model": True, "reasoning_effort": effort}
    schema = setting("MEM0_DATABASE_SCHEMA", "mem0")
    return {
        "vector_store": {
            "provider": "pgvector",
            "config": {
                # Mem0's tables go into their own schema; the vector type stays in public.
                "connection_string": make_conninfo(
                    setting("MEM0_DATABASE_URL"), options=f"-c search_path={schema},public"
                ),
                "collection_name": "facts",
                "embedding_model_dims": dims,
                "hnsw": True,
            },
        },
        "llm": {"provider": "openai", "config": llm},
        "embedder": {
            "provider": "openai",
            "config": {
                "model": setting("MEM0_EMBEDDING_MODEL"),
                "openai_base_url": os.environ.get("MEM0_EMBEDDING_URL") or llm_url,
                "api_key": os.environ.get("MEM0_EMBEDDING_API_KEY")
                or os.environ.get("MEM0_LLM_API_KEY")
                or "none",
                # No embedding_dims here: with it, Mem0 asks the model for that size
                # ("dimensions"), which most embedding models refuse (jina, bge, nomic). The model
                # returns its own size; MEM0_EMBEDDING_DIMS must match it, for the vector table.
            },
        },
        # Recent messages per group, used as context for extraction. Kept in memory only:
        # Zunft has the durable record.
        "history_db_path": ":memory:",
        "custom_instructions": INSTRUCTIONS,
    }


def prepare_database() -> None:
    schema = setting("MEM0_DATABASE_SCHEMA", "mem0")
    with psycopg.connect(setting("MEM0_DATABASE_URL"), autocommit=True) as conn:
        conn.execute("CREATE EXTENSION IF NOT EXISTS vector SCHEMA public")
        conn.execute(
            sql.SQL("CREATE SCHEMA IF NOT EXISTS {}").format(sql.Identifier(schema))
        )


logging.basicConfig(level=os.environ.get("MEM0_LOG_LEVEL", "INFO").upper())
TOKEN = secret("MEM0_SERVICE_TOKEN")

# Writes are rare; one at a time keeps Mem0's extraction simple. Several replicas run behind one
# Service, so "one at a time" is a Postgres advisory lock, held on a connection of its own, with a
# thread lock in front of it for this process's threads. The same lock covers setting up the
# schema and tables at start, which replicas starting together would otherwise race on.
LOCK_KEY = 0x7A756E66746D656D  # "zunftmem"
write_lock = threading.Lock()


@contextmanager
def one_at_a_time() -> Iterator[None]:
    with write_lock, psycopg.connect(setting("MEM0_DATABASE_URL"), autocommit=True) as conn:
        conn.execute("SELECT pg_advisory_lock(%s)", (LOCK_KEY,))
        try:
            yield
        finally:
            conn.execute("SELECT pg_advisory_unlock(%s)", (LOCK_KEY,))


with one_at_a_time():
    prepare_database()
    memory = Memory.from_config(mem0_config())

app = FastAPI(title="Zunft memory engine", docs_url=None, redoc_url=None, openapi_url=None)


@app.exception_handler(Exception)
async def failed(request: Request, exc: Exception) -> Response:
    # Say why, so Zunft can show it: a bare "Internal Server Error" leaves engineers guessing
    # whether the embedding model, the vector size or the database failed. The text stays
    # inside the company; it goes only to Zunft.
    log.exception("%s %s failed", request.method, request.url.path)
    detail = f"{type(exc).__name__}: {exc}".strip()[:500]
    return Response(
        content=json.dumps({"detail": detail}), status_code=500, media_type="application/json"
    )


def authorized(request: Request) -> None:
    header = request.headers.get("authorization", "")
    if not hmac.compare_digest(header.encode(), f"Bearer {TOKEN}".encode()):
        raise HTTPException(status_code=401, detail="Invalid token.")


def search_threshold() -> float:
    """The lowest score a hit needs for Mem0 to return it: MEM0_SEARCH_THRESHOLD (0..1).
    Zunft gates search again by its own minimum score; this setting only trims what Mem0
    already ranks below it."""
    raw = setting("MEM0_SEARCH_THRESHOLD", "0.1")
    try:
        value = float(raw)
    except ValueError:
        raise SystemExit(f"MEM0_SEARCH_THRESHOLD must be a number, got {raw!r}")
    if not 0 <= value <= 1:
        raise SystemExit(f"MEM0_SEARCH_THRESHOLD must be between 0 and 1, got {value}")
    return value


# Validated when the service starts, so a bad value fails here, not on the first search.
SEARCH_THRESHOLD = search_threshold()


class AddIn(BaseModel):
    text: str = Field(min_length=1, max_length=4000)
    # Mem0 compares new text only with facts of the same group (one per Zunft scope).
    group: str = Field(min_length=1, max_length=200, pattern=r"^\S+$")
    # Store the text as it is, without extraction.
    verbatim: bool = False


class Fact(BaseModel):
    id: str
    text: str


class AddOut(BaseModel):
    facts: list[Fact]


class SearchIn(BaseModel):
    query: str = Field(min_length=1, max_length=1000)
    limit: int = Field(default=10, ge=1, le=200)
    # Leave unset to use MEM0_SEARCH_THRESHOLD; a value sent by Zunft overrides it.
    threshold: float = Field(default=SEARCH_THRESHOLD, ge=0, le=1)


class Hit(BaseModel):
    id: str
    score: float


class SearchOut(BaseModel):
    hits: list[Hit]


class UpdateIn(BaseModel):
    text: str = Field(min_length=1, max_length=4000)


@app.get("/healthz")
def healthz() -> dict:
    return {"ok": True}


@app.post("/v1/facts", dependencies=[Depends(authorized)])
def add(body: AddIn) -> AddOut:
    with one_at_a_time():
        result = memory.add(
            [{"role": "user", "content": body.text}],
            user_id=NAMESPACE,
            run_id=body.group,
            infer=not body.verbatim,
        )
    facts = []
    for r in result.get("results", []):
        if r.get("event") != "ADD":
            # Mem0 2.x only adds. A version that changes existing facts would bypass review.
            log.error("unexpected Mem0 event %s for fact %s", r.get("event"), r.get("id"))
            continue
        facts.append(Fact(id=r["id"], text=r["memory"]))
    return AddOut(facts=facts)


@app.post("/v1/search", dependencies=[Depends(authorized)])
def search(body: SearchIn) -> SearchOut:
    result = memory.search(
        body.query,
        top_k=body.limit,
        filters={"user_id": NAMESPACE},
        threshold=body.threshold,
    )
    return SearchOut(hits=[Hit(id=r["id"], score=r.get("score") or 0) for r in result.get("results", [])])


@app.put("/v1/facts/{fact_id}", status_code=204, dependencies=[Depends(authorized)])
def update(fact_id: str, body: UpdateIn) -> Response:
    if memory.get(fact_id) is None:
        raise HTTPException(status_code=404, detail="Unknown fact.")
    with one_at_a_time():
        memory.update(fact_id, text=body.text)
    return Response(status_code=204)


@app.delete("/v1/facts/{fact_id}", status_code=204, dependencies=[Depends(authorized)])
def delete(fact_id: str) -> Response:
    if memory.get(fact_id) is not None:
        with one_at_a_time():
            memory.delete(fact_id)
    return Response(status_code=204)
