-- name: InsertCase :one
INSERT INTO cases (kind, title, finding_id, created_by)
VALUES (@kind, @title, @finding_id, @created_by)
RETURNING *;

-- name: GetCase :one
SELECT * FROM cases WHERE id = @id;

-- name: CaseByPrefix :one
SELECT * FROM cases WHERE id::text LIKE (@prefix::text || '%') ORDER BY created_at DESC LIMIT 1;

-- name: ListCases :many
-- Open cases, and those that ended in the last @days days, newest first.
SELECT * FROM cases
WHERE status = 'open' OR ended_at > now() - make_interval(days => @days::integer)
ORDER BY created_at DESC
LIMIT 500;

-- name: CasesToSettle :many
-- Open cases, and done ones that ended in the last @days days. A case that ended longer ago is left
-- alone: what starts something new in it (a ticket added, a run started again) opens it itself.
SELECT id FROM cases
WHERE status = 'open' OR (status = 'done' AND ended_at > now() - make_interval(days => @days::integer))
ORDER BY created_at;

-- name: WorkItemsForCase :many
SELECT * FROM work_items WHERE case_id = @case_id ORDER BY created_at;

-- name: ReviewRequestsForCase :many
SELECT * FROM review_requests WHERE case_id = @case_id ORDER BY created_at;

-- name: EndCase :execrows
-- Everything in it shipped or posted.
UPDATE cases SET status = 'done', ended_at = now() WHERE id = @id AND status = 'open';

-- name: ReopenCase :execrows
-- Something new happened in a case that was done: a ticket added, a run started again.
UPDATE cases SET status = 'open', ended_at = NULL WHERE id = @id AND status = 'done';

-- name: CloseCase :one
UPDATE cases SET status = 'closed', ended_at = now(), closed_by = @closed_by, close_reason = @close_reason
WHERE id = @id AND status IN ('open', 'done')
RETURNING *;

-- name: CaseUserName :one
SELECT display_name FROM users WHERE id = @id;
