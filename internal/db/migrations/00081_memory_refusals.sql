-- +goose Up

-- Refusals (ack items): an agent run disputes a confirmed shared memory entry. A refusal is a
-- claim, not a change: the memory keeps serving until an engineer acks it (the entry is
-- corrected or retired) or rejects it (the entry stays). One open refusal per memory, so the
-- same wrong entry is disputed once and the confirmation queue isn't flooded.
CREATE TABLE memory_refusals (
	id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
	memory_id     uuid REFERENCES memory_entries (id) ON DELETE SET NULL,
	-- Why the memory is wrong, and, optionally, the fact that should replace it.
	claim         text NOT NULL,
	correction    text NOT NULL DEFAULT '',
	status        text NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'acked', 'rejected')),
	refuter_kind  text NOT NULL CHECK (refuter_kind IN ('user', 'agent', 'system')),
	refuter_id    text NOT NULL DEFAULT '',
	refuter_name  text NOT NULL,
	created_at    timestamptz NOT NULL DEFAULT now(),
	decided_by    uuid REFERENCES users (id) ON DELETE SET NULL,
	decided_at    timestamptz,
	decision_note text NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX memory_refusals_open_idx ON memory_refusals (memory_id) WHERE status = 'open';
CREATE INDEX memory_refusals_queue_idx ON memory_refusals (status, created_at DESC);

-- +goose Down
DROP TABLE memory_refusals;
