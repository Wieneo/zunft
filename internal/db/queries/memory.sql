-- name: InsertMemory :one
INSERT INTO memory_entries (
    engine_id, content, scope, scope_ref, owner_id, status, source, source_links,
    proposed_by_kind, proposed_by_id, proposed_by_name, shared_from, expires_at
) VALUES (
    sqlc.arg(engine_id), sqlc.arg(content), sqlc.arg(scope), sqlc.arg(scope_ref), sqlc.narg(owner_id),
    sqlc.arg(status), sqlc.arg(source), sqlc.arg(source_links), sqlc.arg(proposed_by_kind),
    sqlc.arg(proposed_by_id), sqlc.arg(proposed_by_name), sqlc.narg(shared_from), sqlc.narg(expires_at)
)
RETURNING *;

-- name: GetMemory :one
SELECT * FROM memory_entries WHERE id = sqlc.arg(id);

-- name: ListMemoryByStatusScope :many
-- Shared entries in one status, optionally one scope, newest first.
SELECT * FROM memory_entries
WHERE status = sqlc.arg(status)
  AND scope <> 'personal'
  AND (sqlc.narg(scope)::text IS NULL OR scope = sqlc.narg(scope)::text)
ORDER BY created_at DESC
LIMIT sqlc.arg(max_rows);

-- name: ListPersonalMemory :many
SELECT * FROM memory_entries
WHERE owner_id = sqlc.arg(owner_id) AND status = 'confirmed'
ORDER BY created_at DESC
LIMIT sqlc.arg(max_rows);

-- name: MemoryByEngineIDs :many
SELECT * FROM memory_entries WHERE engine_id = ANY(sqlc.arg(engine_ids)::text[]);

-- name: SetMemoryReview :one
UPDATE memory_entries
SET status = sqlc.arg(status), reviewed_by = sqlc.arg(reviewed_by), reviewed_by_name = sqlc.arg(reviewed_by_name), reviewed_at = now(),
    review_note = sqlc.arg(review_note), expires_at = sqlc.narg(expires_at), updated_at = now()
WHERE id = sqlc.arg(id)
RETURNING *;

-- name: UpdateMemoryContent :one
UPDATE memory_entries
SET content = sqlc.arg(content), scope = sqlc.arg(scope), scope_ref = sqlc.arg(scope_ref), updated_at = now()
WHERE id = sqlc.arg(id)
RETURNING *;

-- name: DeleteMemory :exec
DELETE FROM memory_entries WHERE id = sqlc.arg(id);

-- name: ExpireMemory :many
UPDATE memory_entries SET status = 'expired', updated_at = now()
WHERE status = 'confirmed' AND expires_at IS NOT NULL AND expires_at < now()
RETURNING id;

-- name: CountProposedMemory :one
SELECT count(*) FROM memory_entries WHERE status = 'proposed';
