-- name: ListRepoLinks :many
SELECT * FROM repo_links ORDER BY created_at;

-- name: GetRepoLink :one
SELECT * FROM repo_links WHERE id = @id;

-- name: AddRepoLink :one
-- An engineer's link; it also answers a uses entry, if one is given.
INSERT INTO repo_links (from_repo, to_repo, kind, status, uses, created_by)
VALUES (@from_repo, @to_repo::uuid, @kind, 'active', @uses, @created_by)
ON CONFLICT (from_repo, to_repo, kind) WHERE to_repo IS NOT NULL DO UPDATE
SET status = 'active', uses = CASE WHEN EXCLUDED.uses <> '' THEN EXCLUDED.uses ELSE repo_links.uses END,
	created_by = EXCLUDED.created_by, created_at = now()
RETURNING *;

-- name: HideRepoLink :one
INSERT INTO repo_links (from_repo, to_repo, kind, status, created_by)
VALUES (@from_repo, @to_repo::uuid, @kind, 'hidden', @created_by)
ON CONFLICT (from_repo, to_repo, kind) WHERE to_repo IS NOT NULL DO UPDATE
SET status = 'hidden', created_by = EXCLUDED.created_by, created_at = now()
RETURNING *;

-- name: MarkUsesExternal :one
-- A uses entry that names something that isn't one of our repositories.
INSERT INTO repo_links (from_repo, to_repo, kind, status, uses, created_by)
VALUES (@from_repo, NULL, 'calls', 'active', @uses, @created_by)
ON CONFLICT (from_repo, uses) WHERE uses <> '' DO UPDATE
SET to_repo = NULL, kind = 'calls', status = 'active', created_by = EXCLUDED.created_by, created_at = now()
RETURNING *;

-- name: ClearUses :exec
-- Frees a uses entry before it's linked to a repository.
DELETE FROM repo_links WHERE from_repo = @from_repo AND uses = @uses AND to_repo IS NULL;

-- name: DeleteRepoLink :one
DELETE FROM repo_links WHERE id = @id RETURNING *;

-- name: SetRepoGoModule :exec
UPDATE repos SET go_module = @go_module, go_requires = @go_requires::text[] WHERE id = @id;

-- name: ListRepoGoModules :many
SELECT id, name, head_sha, go_module, go_requires FROM repos
WHERE archived_at IS NULL AND (go_module <> '' OR cardinality(go_requires) > 0);

-- name: SetRepoPython :exec
UPDATE repos SET python = @python WHERE id = @id;

-- name: ListRepoPython :many
SELECT id, name, head_sha, python FROM repos WHERE archived_at IS NULL AND python <> '{}'::jsonb;

-- name: DeleteRepoConnections :exec
-- What a repository's previous summary read, before its new summary's connections are stored.
DELETE FROM repo_connections WHERE repo_id = @repo_id;

-- name: InsertRepoConnection :exec
INSERT INTO repo_connections (repo_id, summary_id, commit_sha, kind, to_repo, to_service, reference, external, path, line, excerpt, quote, note)
VALUES (@repo_id, @summary_id, @commit_sha, @kind, @to_repo, @to_service, @reference, @external, @path, @line, @excerpt, @quote, @note);

-- name: ListRepoConnections :many
SELECT c.* FROM repo_connections c JOIN repos r ON r.id = c.repo_id
WHERE r.archived_at IS NULL
ORDER BY c.repo_id, c.path, c.line, c.id;
