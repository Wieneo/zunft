-- +goose Up

-- The work organizer's case file (work-organizer.md): the shared state of work split across runs.
-- For now a large review: its parts, each reviewed by a QA run, and a synthesis run that merges
-- their results into the one review an engineer checks.
CREATE TABLE cases (
	id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
	kind              text NOT NULL CHECK (kind IN ('review')),
	review_request_id uuid REFERENCES review_requests (id),
	status            text NOT NULL CHECK (status IN ('running', 'done', 'failed', 'cancelled')),
	-- What plain code counted and decided: the files, what was skipped, the parts, the limits.
	plan              jsonb NOT NULL DEFAULT '{}',
	-- The running summary: the finished parts' summaries, for the parts after them.
	summary           text NOT NULL DEFAULT '',
	error             text NOT NULL DEFAULT '',
	created_by        uuid REFERENCES users (id),
	created_at        timestamptz NOT NULL DEFAULT now(),
	finished_at       timestamptz
);
CREATE INDEX cases_review_request_idx ON cases (review_request_id, created_at DESC);
CREATE INDEX cases_running_idx ON cases (status) WHERE status = 'running';

CREATE TABLE case_tasks (
	id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
	case_id    uuid NOT NULL REFERENCES cases (id) ON DELETE CASCADE,
	idx        integer NOT NULL,
	kind       text NOT NULL CHECK (kind IN ('part', 'synthesis')),
	title      text NOT NULL,
	files      text[] NOT NULL DEFAULT '{}',
	tokens     integer NOT NULL DEFAULT 0,
	status     text NOT NULL CHECK (status IN ('pending', 'running', 'done', 'failed')),
	attempts   integer NOT NULL DEFAULT 0,
	-- The latest attempt's run.
	run_id     uuid REFERENCES runs (id),
	-- A part's structured result (its review); never a transcript.
	result     jsonb,
	error      text NOT NULL DEFAULT '',
	UNIQUE (case_id, idx)
);

ALTER TABLE runs ADD COLUMN case_task_id uuid REFERENCES case_tasks (id);

-- A review merged from parts: its case, and the files no part reviewed. Without a synthesis run
-- (it failed), the merge is plain code's and has no run.
ALTER TABLE reviews ADD COLUMN case_id uuid REFERENCES cases (id);
ALTER TABLE reviews ADD COLUMN uncovered text[] NOT NULL DEFAULT '{}';
ALTER TABLE reviews ALTER COLUMN run_id DROP NOT NULL;

-- +goose Down
DELETE FROM reviews WHERE run_id IS NULL;
ALTER TABLE reviews ALTER COLUMN run_id SET NOT NULL;
ALTER TABLE reviews DROP COLUMN uncovered;
ALTER TABLE reviews DROP COLUMN case_id;
ALTER TABLE runs DROP COLUMN case_task_id;
DROP TABLE case_tasks;
DROP TABLE cases;
