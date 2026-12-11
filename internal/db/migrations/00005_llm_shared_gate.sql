-- +goose Up

-- The model proxy runs in every server replica; they share one gate here (D61). A row per
-- chat call that waits for a slot or holds one. Slots are handed out under an advisory lock,
-- highest priority first. A replica touches its rows while it lives; rows it stops touching
-- (it died) expire. Unlogged: the rows only matter while the calls run.
CREATE UNLOGGED TABLE llm_slots (
	id          bigserial PRIMARY KEY,
	priority    integer NOT NULL,
	-- The replica that waits for the slot or holds it.
	owner       text NOT NULL,
	enqueued_at timestamptz NOT NULL DEFAULT now(),
	granted_at  timestamptz,
	seen_at     timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX llm_slots_waiting_idx ON llm_slots (priority, id) WHERE granted_at IS NULL;

-- The shared adaptive limit, and the hard cap last applied.
CREATE TABLE llm_gate (
	id             integer PRIMARY KEY CHECK (id = 1),
	adaptive_limit integer NOT NULL,
	hard_cap       integer NOT NULL,
	night          boolean NOT NULL,
	updated_at     timestamptz NOT NULL
);

-- Replaced by llm_gate and llm_slots.
DROP TABLE llm_gate_status;

ALTER TABLE llm_limit_changes ALTER COLUMN at SET DEFAULT now();

-- +goose Down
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
DROP TABLE llm_gate;
DROP TABLE llm_slots;
