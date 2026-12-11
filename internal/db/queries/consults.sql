-- name: InsertConsult :one
INSERT INTO consults (question, context, status, checks, drafted_by, drafted_by_run, source)
VALUES (@question, @context, @status, @checks, @drafted_by, @drafted_by_run, @source)
RETURNING *;

-- name: GetConsult :one
SELECT * FROM consults WHERE id = @id;

-- name: LockConsult :one
SELECT * FROM consults WHERE id = @id FOR UPDATE;

-- name: ListConsults :many
SELECT * FROM consults
WHERE (sqlc.narg(status)::text IS NULL OR status = sqlc.narg(status))
ORDER BY created_at DESC LIMIT @max_rows;

-- name: EditConsult :one
UPDATE consults SET question = @question, status = @status, checks = @checks, updated_at = now()
WHERE id = @id RETURNING *;

-- name: ApproveConsult :one
UPDATE consults SET status = 'approved', approved_by = @approved_by, approved_at = now(), updated_at = now()
WHERE id = @id RETURNING *;

-- name: AnswerConsult :one
UPDATE consults SET status = 'answered', answer = @answer, answer_model = @answer_model, answered_by = @answered_by,
	answered_at = now(), updated_at = now()
WHERE id = @id RETURNING *;

-- name: CloseConsult :one
UPDATE consults SET status = @status, reason = @reason, decided_by = @decided_by, updated_at = now()
WHERE id = @id RETURNING *;

-- name: CountApprovedSince :one
SELECT count(*) FROM consults WHERE approved_at >= @since::timestamptz;

-- name: ConsultsPerDay :many
-- Approved consults per day, the last 30 days: what left the company, for the aggregation risk.
SELECT date_trunc('day', approved_at)::timestamptz AS day, count(*) AS approved
FROM consults WHERE approved_at >= now() - interval '30 days'
GROUP BY 1 ORDER BY 1;

-- name: CountConsultsToHandle :one
SELECT count(*) FROM consults WHERE status IN ('waiting', 'approved');
