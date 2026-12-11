-- +goose Up

-- Guideline files of each repository at its default branch (AGENTS.md, CONTRIBUTING.md, the
-- README), copied from the repo cache for briefings, which the server builds without the cache.
CREATE TABLE repo_docs (
	repo_id    uuid NOT NULL REFERENCES repos (id) ON DELETE CASCADE,
	path       text NOT NULL,
	content    text NOT NULL,
	commit_sha text NOT NULL,
	PRIMARY KEY (repo_id, path)
);

-- +goose Down
DROP TABLE repo_docs;
