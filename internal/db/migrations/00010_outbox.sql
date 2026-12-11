-- +goose Up

-- Every write outside Zunft waits here until an engineer acks it (D14); then the worker carries
-- it out as the bot. The first kind: pushing a change set's branch to the repository's remote.
-- Posting reviews and Jira writes join with their adapters.
CREATE TABLE outbox_items (
	id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
	kind          text NOT NULL CHECK (kind IN ('push_change_set')),
	-- pending: waits for an ack; acked: queued; running; done; failed: gave up after retries;
	-- rejected by an engineer; superseded by a newer proposal for the same ticket.
	status        text NOT NULL CHECK (status IN ('pending', 'acked', 'running', 'done', 'failed', 'rejected', 'superseded')),
	title         text NOT NULL,
	target        text NOT NULL,
	change_set_id uuid REFERENCES change_sets (id),
	work_item_id  uuid REFERENCES work_items (id),
	run_id        uuid REFERENCES runs (id),
	created_at    timestamptz NOT NULL DEFAULT now(),
	decided_by    uuid REFERENCES users (id),
	decided_at    timestamptz,
	reason        text NOT NULL DEFAULT '',
	result        text NOT NULL DEFAULT '',
	error         text NOT NULL DEFAULT '',
	attempts      integer NOT NULL DEFAULT 0,
	finished_at   timestamptz
);
CREATE UNIQUE INDEX outbox_items_change_set_idx ON outbox_items (change_set_id) WHERE kind = 'push_change_set';
CREATE INDEX outbox_items_status_idx ON outbox_items (status, created_at);

-- +goose Down
DROP TABLE outbox_items;
