-- +goose Up

-- GitHub's webhooks (D36), stored by the server when the signature checks out and handled by the
-- worker. Kept 30 days, for looking into what GitHub sent.
CREATE TABLE github_events (
	id          bigserial PRIMARY KEY,
	-- GitHub's X-GitHub-Delivery: a redelivery is stored once.
	delivery    text NOT NULL UNIQUE,
	event       text NOT NULL,
	action      text NOT NULL DEFAULT '',
	payload     jsonb NOT NULL,
	received_at timestamptz NOT NULL DEFAULT now(),
	handled_at  timestamptz,
	-- What the worker did with it, e.g. "not a repository in Zunft".
	note        text NOT NULL DEFAULT ''
);
CREATE INDEX github_events_received_idx ON github_events (received_at);

-- A person's pull request that QA reviews: its review request.
ALTER TABLE pull_requests ADD COLUMN review_request_id uuid REFERENCES review_requests (id);
CREATE UNIQUE INDEX pull_requests_review_request_idx ON pull_requests (review_request_id) WHERE review_request_id IS NOT NULL;

-- Posting QA's review on the pull request is an outbox item too (D31): the review, editable
-- until the ack, and the request it belongs to, whose older proposals a newer review supersedes.
ALTER TABLE outbox_items DROP CONSTRAINT outbox_items_kind_check;
ALTER TABLE outbox_items ADD CONSTRAINT outbox_items_kind_check CHECK (kind IN ('push_change_set', 'post_review'));
ALTER TABLE outbox_items ADD COLUMN review_id uuid REFERENCES reviews (id);
ALTER TABLE outbox_items ADD COLUMN review_request_id uuid REFERENCES review_requests (id);
CREATE UNIQUE INDEX outbox_items_review_idx ON outbox_items (review_id) WHERE kind = 'post_review';

-- Who changed QA's draft before it was posted.
ALTER TABLE reviews ADD COLUMN edited_by uuid REFERENCES users (id);
ALTER TABLE reviews ADD COLUMN edited_at timestamptz;

-- +goose Down
ALTER TABLE reviews DROP COLUMN edited_at;
ALTER TABLE reviews DROP COLUMN edited_by;
DELETE FROM outbox_items WHERE kind = 'post_review';
DROP INDEX outbox_items_review_idx;
ALTER TABLE outbox_items DROP COLUMN review_request_id;
ALTER TABLE outbox_items DROP COLUMN review_id;
ALTER TABLE outbox_items DROP CONSTRAINT outbox_items_kind_check;
ALTER TABLE outbox_items ADD CONSTRAINT outbox_items_kind_check CHECK (kind IN ('push_change_set'));
DROP INDEX pull_requests_review_request_idx;
ALTER TABLE pull_requests DROP COLUMN review_request_id;
DROP TABLE github_events;
