-- name: InsertFindingCheck :one
INSERT INTO finding_checks (case_id, finding_id, status, created_by)
VALUES (@case_id, @finding_id, 'checking', @created_by)
RETURNING *;

-- name: SetRunFindingCheck :exec
UPDATE runs SET finding_check_id = @finding_check_id WHERE id = @id;

-- name: LatestFindingCheck :one
SELECT * FROM finding_checks WHERE case_id = @case_id ORDER BY created_at DESC LIMIT 1;

-- name: GetFindingCheck :one
SELECT * FROM finding_checks WHERE id = @id;

-- name: RunsForFindingCheck :many
SELECT * FROM runs WHERE finding_check_id = @finding_check_id ORDER BY created_at DESC;

-- name: FindingChecksForCase :many
SELECT * FROM finding_checks WHERE case_id = @case_id ORDER BY created_at DESC;

-- name: FinishFindingCheck :one
UPDATE finding_checks SET status = @status, reason = @reason, path = @path, line = @line, quote = @quote, finished_at = now()
WHERE id = @id AND status = 'checking'
RETURNING *;

-- name: FailFindingCheck :execrows
UPDATE finding_checks SET status = 'failed', reason = @reason, finished_at = now()
WHERE id = @id AND status = 'checking';

-- name: FindingForCheck :one
SELECT id, repo_id, title, severity, domain, explanation, fix, evidence, status FROM findings WHERE id = @id;
