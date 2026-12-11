-- name: UpsertUserByOIDC :one
INSERT INTO users (oidc_subject, email, display_name, groups, last_login_at)
VALUES (sqlc.arg(oidc_subject), sqlc.arg(email), sqlc.arg(display_name), sqlc.arg(groups), now())
ON CONFLICT (oidc_subject) DO UPDATE
SET email = EXCLUDED.email,
    display_name = EXCLUDED.display_name,
    groups = EXCLUDED.groups,
    last_login_at = now()
RETURNING *;

-- name: GetUser :one
SELECT * FROM users WHERE id = sqlc.arg(id);

-- name: InsertAudit :exec
INSERT INTO audit_log (actor_kind, actor_id, actor_name, action, target, details)
VALUES (sqlc.arg(actor_kind), sqlc.arg(actor_id), sqlc.arg(actor_name), sqlc.arg(action), sqlc.arg(target), sqlc.arg(details));

-- name: ListAudit :many
-- Newest first; pass the last id seen as before_id to get the next page.
SELECT * FROM audit_log
WHERE sqlc.narg(before_id)::bigint IS NULL OR id < sqlc.narg(before_id)::bigint
ORDER BY id DESC
LIMIT sqlc.arg(max_rows);

-- name: UpsertHeartbeat :exec
INSERT INTO worker_heartbeats (worker_id, version, started_at, seen_at)
VALUES (sqlc.arg(worker_id), sqlc.arg(version), sqlc.arg(started_at), now())
ON CONFLICT (worker_id) DO UPDATE
SET version = EXCLUDED.version, started_at = EXCLUDED.started_at, seen_at = now();

-- name: LatestHeartbeat :one
SELECT * FROM worker_heartbeats ORDER BY seen_at DESC LIMIT 1;

-- name: CountAliveWorkers :one
SELECT count(*) FROM worker_heartbeats WHERE seen_at > now() - @within::interval;

-- name: DeleteHeartbeat :exec
DELETE FROM worker_heartbeats WHERE worker_id = @worker_id;
