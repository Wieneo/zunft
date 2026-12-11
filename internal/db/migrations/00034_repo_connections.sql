-- +goose Up

-- How a repository connects to others, as the Indexer read it (D93): a connection to a repository
-- or service on the list its briefing gave, or a reference it couldn't match, each with the file
-- and line Zunft checked at the summarised commit. Replaced with each finished summary.
CREATE TABLE repo_connections (
	id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
	repo_id     uuid NOT NULL REFERENCES repos (id) ON DELETE CASCADE,
	summary_id  uuid NOT NULL REFERENCES repo_summaries (id) ON DELETE CASCADE,
	commit_sha  text NOT NULL,
	kind        text NOT NULL CHECK (kind IN ('calls', 'library', 'deploys')),
	-- Placed: the repository or the service it names. Neither: a reference it couldn't match,
	-- as written; external when it's clearly not one of ours.
	to_repo     uuid REFERENCES repos (id) ON DELETE CASCADE,
	to_service  text NOT NULL DEFAULT '',
	reference   text NOT NULL DEFAULT '',
	external    boolean NOT NULL DEFAULT false,
	path        text NOT NULL,
	line        integer NOT NULL DEFAULT 0,
	-- The line as Zunft read it, and the Indexer's sentence on it.
	excerpt     text NOT NULL DEFAULT '',
	note        text NOT NULL DEFAULT '',
	created_at  timestamptz NOT NULL DEFAULT now(),
	CHECK (to_repo IS NOT NULL OR to_service <> '' OR reference <> '')
);
CREATE INDEX repo_connections_repo_idx ON repo_connections (repo_id);
CREATE INDEX repo_connections_summary_idx ON repo_connections (summary_id);
CREATE TRIGGER repo_connections_notify AFTER INSERT OR UPDATE OR DELETE OR TRUNCATE ON repo_connections
	FOR EACH STATEMENT EXECUTE FUNCTION zunft_notify_change();

-- +goose Down
DROP TABLE repo_connections;
