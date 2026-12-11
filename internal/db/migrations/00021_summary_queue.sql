-- +goose Up

-- "Summarise now" queues a summary first in line instead of starting it beside the others, so
-- ZUNFT_SUMMARY_PARALLEL holds for every Indexer run. A queued summary has no run yet; it starts
-- when a slot is free, at the branch's commit of that moment.
ALTER TABLE repo_summaries DROP CONSTRAINT repo_summaries_status_check;
ALTER TABLE repo_summaries ADD CONSTRAINT repo_summaries_status_check
	CHECK (status IN ('queued', 'running', 'done', 'failed'));
ALTER TABLE repo_summaries ADD COLUMN requested_by uuid REFERENCES users (id) ON DELETE SET NULL;
CREATE INDEX repo_summaries_queued_idx ON repo_summaries (created_at) WHERE status = 'queued';

-- +goose Down
DELETE FROM repo_summaries WHERE status = 'queued';
DROP INDEX repo_summaries_queued_idx;
ALTER TABLE repo_summaries DROP COLUMN requested_by;
ALTER TABLE repo_summaries DROP CONSTRAINT repo_summaries_status_check;
ALTER TABLE repo_summaries ADD CONSTRAINT repo_summaries_status_check
	CHECK (status IN ('running', 'done', 'failed'));
