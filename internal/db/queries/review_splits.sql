-- name: InsertSplit :one
INSERT INTO review_splits (kind, review_request_id, status, plan, error, created_by, finished_at)
VALUES ('review', @review_request_id, @status, @plan, @error, @created_by,
	CASE WHEN @status::text = 'running' THEN NULL ELSE now() END)
RETURNING *;

-- name: InsertPart :one
INSERT INTO review_parts (split_id, idx, kind, title, files, tokens, status)
VALUES (@split_id, @idx, @kind, @title, @files, @tokens, 'pending')
RETURNING *;

-- name: LockSplit :one
SELECT * FROM review_splits WHERE id = @id FOR UPDATE;

-- name: GetSplit :one
SELECT * FROM review_splits WHERE id = @id;

-- name: LatestSplitForRequest :one
SELECT * FROM review_splits WHERE review_request_id = @review_request_id ORDER BY created_at DESC LIMIT 1;

-- name: ListParts :many
SELECT t.*, coalesce(r.status, '')::text AS run_status, r.tokens_used AS run_tokens, r.error AS run_error
FROM review_parts t LEFT JOIN runs r ON r.id = t.run_id
WHERE t.split_id = @split_id ORDER BY t.idx;

-- name: GetPart :one
SELECT * FROM review_parts WHERE id = @id;

-- name: RunningSplits :many
SELECT id FROM review_splits WHERE status = 'running' ORDER BY created_at;

-- name: SplitTokensUsed :one
SELECT coalesce(sum(r.tokens_used), 0)::bigint FROM runs r JOIN review_parts t ON t.id = r.review_part_id WHERE t.split_id = @split_id;

-- name: StartPart :exec
UPDATE review_parts SET status = 'running', run_id = @run_id, attempts = attempts + 1, error = '' WHERE id = @id;

-- name: SettlePart :exec
UPDATE review_parts SET status = @status, error = @error WHERE id = @id;

-- name: SetPartResult :exec
UPDATE review_parts SET result = @result WHERE id = @id;

-- name: UpdateSplitSummary :exec
UPDATE review_splits SET summary = @summary WHERE id = @id;

-- name: FinishSplit :exec
UPDATE review_splits SET status = @status, error = @error, finished_at = now() WHERE id = @id AND status = 'running';

-- name: SplitStartedSince :one
-- Whether a review of the request started since a time: a run of its own, or a split.
SELECT EXISTS (SELECT 1 FROM runs r WHERE r.review_request_id = @review_request_id::uuid AND r.review_part_id IS NULL AND r.created_at >= @since::timestamptz)
	OR EXISTS (SELECT 1 FROM review_splits c WHERE c.review_request_id = @review_request_id::uuid AND c.created_at >= @since::timestamptz);

-- name: ActiveSplitRuns :many
SELECT r.id FROM runs r JOIN review_parts t ON t.id = r.review_part_id
WHERE t.split_id = @split_id AND r.status IN ('queued', 'running');
