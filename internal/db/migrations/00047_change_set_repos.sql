-- +goose Up
-- One Engineer task may change several repositories (D92): the task repository's change stays on
-- change_sets; each related repository the run changed too gets a part here, with its own
-- branch, commits, checks and diff. One ack pushes them all.
CREATE TABLE change_set_repos (
	change_set_id uuid NOT NULL REFERENCES change_sets (id),
	repo_id       uuid NOT NULL REFERENCES repos (id),
	branch        text NOT NULL,
	base_sha      text NOT NULL,
	head_sha      text NOT NULL,
	bundle        bytea NOT NULL,
	bundle_size   integer NOT NULL,
	files         jsonb NOT NULL DEFAULT '[]',
	checks        jsonb NOT NULL DEFAULT '[]',
	diff          text NOT NULL DEFAULT '',
	created_at    timestamptz NOT NULL DEFAULT now(),
	PRIMARY KEY (change_set_id, repo_id)
);

-- +goose Down
DROP TABLE change_set_repos;
