-- name: InsertToken :one
INSERT INTO api_tokens (user_id, name, prefix, token_hash, expires_at)
VALUES (sqlc.arg(user_id), sqlc.arg(name), sqlc.arg(prefix), sqlc.arg(token_hash), sqlc.arg(expires_at))
RETURNING *;

-- name: ListTokens :many
SELECT * FROM api_tokens
WHERE user_id = sqlc.arg(user_id) AND revoked_at IS NULL
ORDER BY created_at DESC;

-- name: RevokeToken :execrows
UPDATE api_tokens SET revoked_at = now()
WHERE id = sqlc.arg(id) AND user_id = sqlc.arg(user_id) AND revoked_at IS NULL;

-- name: UseToken :one
-- Looks up a valid token by its hash and records its use.
UPDATE api_tokens SET last_used_at = now()
WHERE token_hash = sqlc.arg(token_hash) AND revoked_at IS NULL AND expires_at > now()
RETURNING *;
