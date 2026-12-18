-- +goose Up
-- The comment that tells people of a review Zunft rewrote on GitHub (D148): GitHub notifies for
-- a new comment and never for an edit. One per pull request; 0 while there is none.
ALTER TABLE pull_requests ADD COLUMN review_notice_comment_id bigint NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE pull_requests DROP COLUMN review_notice_comment_id;
