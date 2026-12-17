-- +goose Up

-- The GitHub App's discovery state (D128): its installations, as the worker last listed them, so
-- Settings › Sources can show the App (it has no key here). One row: the App's server and the
-- installations JSON.
CREATE TABLE github_app_status (
	id            boolean PRIMARY KEY DEFAULT true CONSTRAINT github_app_status_one_row CHECK (id),
	server        text NOT NULL DEFAULT '',
	synced_at     timestamptz,
	error         text NOT NULL DEFAULT '',
	-- Each installation the App has: org, kind, repository selection, html url, repositories the
	-- App listed there, and why listing that one failed.
	installations jsonb NOT NULL DEFAULT '[]'
);

-- +goose Down
DROP TABLE github_app_status;
