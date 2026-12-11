-- +goose Up

-- How repositories hang together (D87). Most links come from the service catalog when they're
-- read; this table holds what engineers decided: links they added, links from the catalog they
-- hid, and entries of a summary's uses list that aren't one of our repositories.
CREATE TABLE repo_links (
	id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
	from_repo   uuid NOT NULL REFERENCES repos (id) ON DELETE CASCADE,
	-- NULL: the uses entry names something that isn't one of our repositories.
	to_repo     uuid REFERENCES repos (id) ON DELETE CASCADE,
	kind        text NOT NULL CHECK (kind IN ('calls', 'library', 'deploys')),
	-- active: an engineer's link; hidden: an engineer hid a link the catalog shows.
	status      text NOT NULL CHECK (status IN ('active', 'hidden')),
	-- The entry of from_repo's summary (what it uses) this answers, if any.
	uses        text NOT NULL DEFAULT '',
	created_by  uuid REFERENCES users (id),
	created_at  timestamptz NOT NULL DEFAULT now(),
	CHECK (to_repo IS NOT NULL OR uses <> ''),
	CHECK (to_repo IS DISTINCT FROM from_repo)
);
CREATE UNIQUE INDEX repo_links_pair_idx ON repo_links (from_repo, to_repo, kind) WHERE to_repo IS NOT NULL;
CREATE UNIQUE INDEX repo_links_uses_idx ON repo_links (from_repo, uses) WHERE uses <> '';
CREATE TRIGGER repo_links_notify AFTER INSERT OR UPDATE OR DELETE OR TRUNCATE ON repo_links
	FOR EACH STATEMENT EXECUTE FUNCTION zunft_notify_change();

-- The Go module a repository is, and the modules its go.mod requires directly, read after each
-- fetch: one repository using another as a library.
ALTER TABLE repos ADD COLUMN go_module text NOT NULL DEFAULT '';
ALTER TABLE repos ADD COLUMN go_requires text[] NOT NULL DEFAULT '{}';

-- +goose Down
ALTER TABLE repos DROP COLUMN go_requires;
ALTER TABLE repos DROP COLUMN go_module;
DROP TABLE repo_links;
