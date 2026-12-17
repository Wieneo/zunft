-- name: InsertSource :one
INSERT INTO sources (kind, url, scope, token, token_hint, includes, excludes, created_by)
VALUES (@kind, @url, @scope, @token, @token_hint, @includes, @excludes, @created_by)
RETURNING *;

-- name: ListSources :many
SELECT s.*,
	(SELECT count(*) FROM repos r WHERE r.source_id = s.id AND r.archived_at IS NULL)::int AS repo_count,
	(SELECT count(*) FROM repos r WHERE r.source_id = s.id AND r.archived_at IS NOT NULL)::int AS archived_count
FROM sources s ORDER BY s.created_at;

-- name: GetSource :one
SELECT * FROM sources WHERE id = @id;

-- name: UpdateSourceToken :exec
UPDATE sources SET token = @token, token_hint = @token_hint WHERE id = @id;

-- name: UpdateSourceFilters :exec
UPDATE sources SET includes = @includes, excludes = @excludes WHERE id = @id;

-- name: DeleteSource :execrows
DELETE FROM sources WHERE id = @id;

-- name: RecordSourceSync :exec
UPDATE sources SET synced_at = now(), sync_error = @sync_error WHERE id = @id;

-- name: SourceRepos :many
SELECT * FROM repos WHERE source_id = @source_id;

-- name: InsertSourceRepo :one
INSERT INTO repos (name, remote, default_branch, source_id, external_id)
VALUES (@name, @remote, @default_branch, @source_id, @external_id)
RETURNING *;

-- name: UpdateSourceRepo :exec
UPDATE repos SET name = @name, remote = @remote, default_branch = @default_branch,
	archived_at = NULL, archived_reason = ''
WHERE id = @id;

-- name: ArchiveRepo :exec
UPDATE repos SET archived_at = now(), archived_reason = @archived_reason WHERE id = @id AND archived_at IS NULL;

-- name: ArchiveSourceRepos :exec
UPDATE repos SET archived_at = now(), archived_reason = @archived_reason WHERE source_id = @source_id AND archived_at IS NULL;

-- name: RepoNameTaken :one
SELECT EXISTS (SELECT 1 FROM repos WHERE name = @name);

-- name: RepoSourceToken :one
-- The credential a repository is fetched with: its source's kind and token.
SELECT s.kind, s.token FROM repos r JOIN sources s ON s.id = r.source_id WHERE r.id = @repo_id;

-- name: RepoOwnToken :one
-- A repository added by hand is fetched with its own token; NULL when it has none.
SELECT token FROM repos WHERE id = @repo_id;

-- name: SetRepoToken :exec
-- A repository's own token, encrypted; a repository that has a source keeps the source's token.
UPDATE repos SET token = @token, token_hint = @token_hint WHERE id = @id AND source_id IS NULL;

-- name: UpsertAppStatus :exec
-- The GitHub App's listing of its installations (D128), for Settings.
INSERT INTO github_app_status (id, server, synced_at, error, installations)
VALUES (true, @server, now(), @error, @installations::jsonb)
ON CONFLICT (id) DO UPDATE SET
	server = EXCLUDED.server, synced_at = EXCLUDED.synced_at,
	error = EXCLUDED.error, installations = EXCLUDED.installations;

-- name: GetAppStatus :one
SELECT * FROM github_app_status WHERE id = true;
