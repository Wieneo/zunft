-- +goose Up

-- QA's review of a person's pull request stays current on GitHub (D146): after an engineer
-- acked the first one, Zunft reviews new commits on its own and rewrites the review it posted.
-- The pull request keeps which review that is, the commit it is of, its text, and what it says
-- right now about a newer review that is under way.
ALTER TABLE pull_requests
	ADD COLUMN review_id bigint NOT NULL DEFAULT 0,
	ADD COLUMN review_head text NOT NULL DEFAULT '',
	ADD COLUMN review_body text NOT NULL DEFAULT '',
	ADD COLUMN review_shown text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE pull_requests
	DROP COLUMN review_id,
	DROP COLUMN review_head,
	DROP COLUMN review_body,
	DROP COLUMN review_shown;
