-- name: InsertCase :one
INSERT INTO cases (kind, review_request_id, status, plan, error, created_by, finished_at)
VALUES ('review', @review_request_id, @status, @plan, @error, @created_by,
	CASE WHEN @status::text = 'running' THEN NULL ELSE now() END)
RETURNING *;

-- name: InsertCaseTask :one
INSERT INTO case_tasks (case_id, idx, kind, title, files, tokens, status)
VALUES (@case_id, @idx, @kind, @title, @files, @tokens, 'pending')
RETURNING *;

-- name: LockCase :one
SELECT * FROM cases WHERE id = @id FOR UPDATE;

-- name: GetCase :one
SELECT * FROM cases WHERE id = @id;

-- name: LatestCaseForRequest :one
SELECT * FROM cases WHERE review_request_id = @review_request_id ORDER BY created_at DESC LIMIT 1;

-- name: ListCaseTasks :many
SELECT t.*, r.status AS run_status, r.tokens_used AS run_tokens, r.error AS run_error
FROM case_tasks t LEFT JOIN runs r ON r.id = t.run_id
WHERE t.case_id = @case_id ORDER BY t.idx;

-- name: GetCaseTask :one
SELECT * FROM case_tasks WHERE id = @id;

-- name: RunningCases :many
SELECT id FROM cases WHERE status = 'running' ORDER BY created_at;

-- name: CaseTokensUsed :one
SELECT coalesce(sum(r.tokens_used), 0)::bigint FROM runs r JOIN case_tasks t ON t.id = r.case_task_id WHERE t.case_id = @case_id;

-- name: StartCaseTask :exec
UPDATE case_tasks SET status = 'running', run_id = @run_id, attempts = attempts + 1, error = '' WHERE id = @id;

-- name: SettleCaseTask :exec
UPDATE case_tasks SET status = @status, error = @error WHERE id = @id;

-- name: SetCaseTaskResult :exec
UPDATE case_tasks SET result = @result WHERE id = @id;

-- name: UpdateCaseSummary :exec
UPDATE cases SET summary = @summary WHERE id = @id;

-- name: FinishCase :exec
UPDATE cases SET status = @status, error = @error, finished_at = now() WHERE id = @id AND status = 'running';

-- name: CaseStartedSince :one
-- Whether a review of the request started since a time: a run of its own, or a case.
SELECT EXISTS (SELECT 1 FROM runs r WHERE r.review_request_id = @review_request_id::uuid AND r.case_task_id IS NULL AND r.created_at >= @since::timestamptz)
	OR EXISTS (SELECT 1 FROM cases c WHERE c.review_request_id = @review_request_id::uuid AND c.created_at >= @since::timestamptz);

-- name: ActiveCaseRuns :many
SELECT r.id FROM runs r JOIN case_tasks t ON t.id = r.case_task_id
WHERE t.case_id = @case_id AND r.status IN ('queued', 'running');
