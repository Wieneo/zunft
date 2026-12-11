-- +goose Up

-- Each repository's fingerprint at its default branch, for the code check of text that leaves
-- the company (egress.md): the sorted hashes of every run of 12 words, 8 bytes each.
CREATE TABLE code_prints (
	repo_id    uuid PRIMARY KEY REFERENCES repos (id) ON DELETE CASCADE,
	commit_sha text NOT NULL,
	shingles   bytea NOT NULL,
	count      integer NOT NULL,
	built_at   timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE code_prints;
