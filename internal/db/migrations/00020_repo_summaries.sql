-- +goose Up

-- Repository summaries (context-layer.md, D77): an Indexer run reads a repository at a commit of
-- its default branch and writes a structured summary for engineers and agents who haven't seen
-- it. Derived state: written again when the branch has moved on.
ALTER TABLE runs DROP CONSTRAINT runs_role_check;
ALTER TABLE runs ADD CONSTRAINT runs_role_check CHECK (role IN ('qa', 'engineer', 'indexer'));

CREATE TABLE repo_summaries (
	id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
	repo_id     uuid NOT NULL REFERENCES repos (id) ON DELETE CASCADE,
	-- The commit of the default branch the summary describes.
	commit_sha  text NOT NULL,
	run_id      uuid REFERENCES runs (id),
	status      text NOT NULL CHECK (status IN ('running', 'done', 'failed')),
	-- The structured summary the run submitted, and the same as text for briefings and search.
	summary     jsonb,
	text        text NOT NULL DEFAULT '',
	error       text NOT NULL DEFAULT '',
	created_at  timestamptz NOT NULL DEFAULT now(),
	finished_at timestamptz,
	search      tsvector GENERATED ALWAYS AS (to_tsvector('english', text)) STORED
);
CREATE INDEX repo_summaries_repo_idx ON repo_summaries (repo_id, created_at DESC);
CREATE INDEX repo_summaries_run_idx ON repo_summaries (run_id);
CREATE INDEX repo_summaries_search_idx ON repo_summaries USING gin (search);

-- +goose Down
DROP TABLE repo_summaries;
DELETE FROM runs WHERE role = 'indexer';
ALTER TABLE runs DROP CONSTRAINT runs_role_check;
ALTER TABLE runs ADD CONSTRAINT runs_role_check CHECK (role IN ('qa', 'engineer'));
