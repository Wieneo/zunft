-- +goose Up

-- Git servers Zunft reads repositories from (D77): a GitHub organisation or a group on a GitLab,
-- with a read-only token, encrypted with ZUNFT_SECRET_KEY. The worker lists their repositories
-- and keeps the repos table in step.
CREATE TABLE sources (
	id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
	kind       text NOT NULL CHECK (kind IN ('github', 'gitlab')),
	-- The server, as people know it: https://github.com, https://gitlab.example.com.
	url        text NOT NULL,
	-- The GitHub organisation or user, or the GitLab group's path.
	scope      text NOT NULL,
	-- NULL: no token, public repositories only.
	token      bytea,
	token_hint text NOT NULL DEFAULT '',
	-- Path patterns: only repositories matching one of includes (all if empty), none matching
	-- one of excludes.
	includes   text[] NOT NULL DEFAULT '{}',
	excludes   text[] NOT NULL DEFAULT '{}',
	created_by uuid REFERENCES users (id),
	created_at timestamptz NOT NULL DEFAULT now(),
	synced_at  timestamptz,
	sync_error text NOT NULL DEFAULT '',
	UNIQUE (kind, url, scope)
);

-- A repository from a source keeps its id there (stable across renames). Archived: archived on
-- the server, gone from the source, or filtered out; kept for its history, no longer fetched.
ALTER TABLE repos ADD COLUMN source_id uuid REFERENCES sources (id) ON DELETE SET NULL;
ALTER TABLE repos ADD COLUMN external_id text NOT NULL DEFAULT '';
ALTER TABLE repos ADD COLUMN archived_at timestamptz;
ALTER TABLE repos ADD COLUMN archived_reason text NOT NULL DEFAULT '';
CREATE UNIQUE INDEX repos_source_external_idx ON repos (source_id, external_id) WHERE source_id IS NOT NULL;

-- GitLab groups nest: a name may have several path segments.
ALTER TABLE repos DROP CONSTRAINT repos_name_check;
ALTER TABLE repos ADD CONSTRAINT repos_name_check CHECK (name ~ '^[A-Za-z0-9._-]+(/[A-Za-z0-9._-]+)*$');

-- +goose Down
ALTER TABLE repos DROP CONSTRAINT repos_name_check;
ALTER TABLE repos ADD CONSTRAINT repos_name_check CHECK (name ~ '^[A-Za-z0-9._-]+(/[A-Za-z0-9._-]+)?$');
DROP INDEX repos_source_external_idx;
ALTER TABLE repos DROP COLUMN archived_reason;
ALTER TABLE repos DROP COLUMN archived_at;
ALTER TABLE repos DROP COLUMN external_id;
ALTER TABLE repos DROP COLUMN source_id;
DROP TABLE sources;
