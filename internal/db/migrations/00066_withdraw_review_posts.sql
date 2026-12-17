-- +goose Up

-- A pull request that ended, merged or closed without merging, leaves nothing to post a review
-- on: the pending "Post QA's review" items are withdrawn, a terminal status like rejected, and
-- the timeline and the case say so (D131).
ALTER TABLE outbox_items DROP CONSTRAINT outbox_items_status_check;
ALTER TABLE outbox_items ADD CONSTRAINT outbox_items_status_check
	CHECK (status IN ('pending', 'acked', 'running', 'done', 'failed', 'rejected', 'superseded', 'withdrawn'));

-- +goose Down
ALTER TABLE outbox_items DROP CONSTRAINT outbox_items_status_check;
ALTER TABLE outbox_items ADD CONSTRAINT outbox_items_status_check
	CHECK (status IN ('pending', 'acked', 'running', 'done', 'failed', 'rejected', 'superseded'));
