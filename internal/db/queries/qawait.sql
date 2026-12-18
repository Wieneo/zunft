-- QA starts on a case's changes together (D113): a checked change waits until no task of its
-- case is still being implemented, and a reviewed one's push until none still waits to ship.
-- Whether a task does is not asked here: internal/pipeline says where a task stands, for these
-- decisions and for the board alike.

-- name: LockCase :one
-- One at a time per case decides whether its reviews start.
SELECT id FROM cases WHERE id = @id FOR UPDATE;

-- name: ChangeSetsAwaitingReview :many
-- A case's checked changes QA hasn't started on. A closed case's stay as they are.
SELECT cs.id FROM change_sets cs
JOIN work_items wi ON wi.id = cs.work_item_id
JOIN cases c ON c.id = wi.case_id AND c.status <> 'closed'
WHERE wi.case_id = @case_id AND cs.status = 'reviewing'
	AND NOT EXISTS (SELECT 1 FROM runs r WHERE r.change_set_id = cs.id)
ORDER BY cs.created_at;

-- name: CasesAwaitingReview :many
-- The cases with a checked change QA hasn't started on: the worker's backstop looks at each.
SELECT DISTINCT wi.case_id FROM change_sets cs
JOIN work_items wi ON wi.id = cs.work_item_id
JOIN cases c ON c.id = wi.case_id AND c.status <> 'closed'
WHERE cs.status = 'reviewing' AND NOT EXISTS (SELECT 1 FROM runs r WHERE r.change_set_id = cs.id);

-- name: ChangeSetsAwaitingPush :many
-- A case's ready changes whose push isn't proposed yet, so the case's decisions come together.
-- A closed case's stay as they are.
SELECT cs.id FROM change_sets cs
JOIN work_items wi ON wi.id = cs.work_item_id
JOIN cases c ON c.id = wi.case_id AND c.status <> 'closed'
WHERE wi.case_id = @case_id AND cs.status = 'ready'
	AND NOT EXISTS (SELECT 1 FROM outbox_items o WHERE o.change_set_id = cs.id)
ORDER BY cs.created_at;

-- name: CasesAwaitingPush :many
-- The cases with a ready change whose push isn't proposed: the worker's backstop looks at each.
SELECT DISTINCT wi.case_id FROM change_sets cs
JOIN work_items wi ON wi.id = cs.work_item_id
JOIN cases c ON c.id = wi.case_id AND c.status <> 'closed'
WHERE cs.status = 'ready' AND NOT EXISTS (SELECT 1 FROM outbox_items o WHERE o.change_set_id = cs.id);
