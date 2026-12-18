-- +goose Up
-- Consults were removed: the feature never produced a draft, and the egress checks it used
-- live on for the web tools (internal/egress). Decisions D73-D75 stay on record.
DROP TABLE consults;

-- +goose Down
-- The consults table, as 00018_consults.sql created it.
CREATE TABLE consults (
	id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
	question       text NOT NULL,
	context        text NOT NULL DEFAULT '',
	status         text NOT NULL CHECK (status IN ('blocked', 'waiting', 'approved', 'answered', 'rejected', 'withdrawn')),
	checks         jsonb NOT NULL DEFAULT '{}',
	drafted_by     uuid REFERENCES users (id),
	drafted_by_run uuid REFERENCES runs (id),
	source         text NOT NULL DEFAULT '',
	approved_by    uuid REFERENCES users (id),
	approved_at    timestamptz,
	answer         text NOT NULL DEFAULT '',
	answer_model   text NOT NULL DEFAULT '',
	answered_by    uuid REFERENCES users (id),
	answered_at    timestamptz,
	reason         text NOT NULL DEFAULT '',
	decided_by     uuid REFERENCES users (id),
	created_at     timestamptz NOT NULL DEFAULT now(),
	updated_at     timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX consults_status_idx ON consults (status, created_at DESC);
CREATE INDEX consults_approved_idx ON consults (approved_at) WHERE approved_at IS NOT NULL;
