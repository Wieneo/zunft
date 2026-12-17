-- +goose Up

-- The ids of the one comment the checks look and the conflicts sweep keep on a pull request
-- (D97, D133): the first notice posts the comment and remembers its id; later ones edit it in
-- place, so a new failure or a new conflict never adds a comment. 0: none posted yet.
ALTER TABLE pull_requests
	ADD COLUMN check_notice_comment_id   bigint NOT NULL DEFAULT 0,
	ADD COLUMN conflict_notice_comment_id bigint NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE pull_requests
	DROP COLUMN check_notice_comment_id,
	DROP COLUMN conflict_notice_comment_id;
