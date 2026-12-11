-- +goose Up

-- One row per model call through the model proxy: who called, how long it waited and took,
-- and how many tokens it used. Feeds the capacity page. No prompts or answers: transcripts
-- belong to runs. Kept 90 days (D25).
CREATE TABLE llm_calls (
	id             bigserial PRIMARY KEY,
	started_at     timestamptz NOT NULL,
	-- service (e.g. Mem0), later run
	client_kind    text NOT NULL,
	client_name    text NOT NULL,
	priority       text NOT NULL,
	endpoint       text NOT NULL CHECK (endpoint IN ('chat', 'embeddings')),
	stream         boolean NOT NULL,
	-- HTTP status from the model, or 0 when there was no answer.
	status         integer NOT NULL,
	error          text NOT NULL DEFAULT '',
	queue_wait_ms  integer NOT NULL,
	-- Time to the first streamed token; NULL for answers that aren't streamed.
	ttft_ms        integer,
	duration_ms    integer NOT NULL,
	prompt_tokens  integer,
	output_tokens  integer,
	-- Counted against the adaptive limit: an error, a rate limit, or slower than the target.
	slow           boolean NOT NULL,
	-- The limit when the call started.
	limit_at_start integer NOT NULL
);
CREATE INDEX llm_calls_started_idx ON llm_calls (started_at);

-- Every change of the limit on model calls at once, for the capacity page.
CREATE TABLE llm_limit_changes (
	id          bigserial PRIMARY KEY,
	at          timestamptz NOT NULL DEFAULT now(),
	limit_value integer NOT NULL,
	hard_cap    integer NOT NULL,
	reason      text NOT NULL
);
CREATE INDEX llm_limit_changes_at_idx ON llm_limit_changes (at);

-- The limiter's current state, written by the worker that runs the model proxy, so every
-- server replica can show it.
CREATE TABLE llm_gate_status (
	id             integer PRIMARY KEY CHECK (id = 1),
	limit_value    integer NOT NULL,
	adaptive_limit integer NOT NULL,
	hard_cap       integer NOT NULL,
	in_flight      integer NOT NULL,
	queued         integer NOT NULL,
	night          boolean NOT NULL,
	updated_at     timestamptz NOT NULL
);

-- +goose Down
DROP TABLE llm_gate_status;
DROP TABLE llm_limit_changes;
DROP TABLE llm_calls;
