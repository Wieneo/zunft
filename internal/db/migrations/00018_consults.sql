-- +goose Up

-- Consults (egress.md): generic questions for an external model. The question is checked
-- automatically, approved by an engineer other than its drafter, sent by that engineer, and the
-- answer pasted back as untrusted input; or an engineer answers it directly and nothing leaves.
CREATE TABLE consults (
	id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
	-- The outbound text, exactly as checked and approved.
	question       text NOT NULL,
	-- Why it's asked, for the team; never sent.
	context        text NOT NULL DEFAULT '',
	status         text NOT NULL CHECK (status IN ('blocked', 'waiting', 'approved', 'answered', 'rejected', 'withdrawn')),
	-- The checks' result for the current question.
	checks         jsonb NOT NULL DEFAULT '{}',
	drafted_by     uuid REFERENCES users (id),
	drafted_by_run uuid REFERENCES runs (id),
	source         text NOT NULL DEFAULT '',
	approved_by    uuid REFERENCES users (id),
	approved_at    timestamptz,
	answer         text NOT NULL DEFAULT '',
	-- Which model answered, as the approver recorded it; empty for an engineer's own answer.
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

-- +goose Down
DROP TABLE consults;
