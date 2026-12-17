-- QA starts on a case's changes together (D113): a checked change waits until no task of its
-- case is still being implemented.

-- name: LockCase :one
-- One at a time per case decides whether its reviews start.
SELECT id FROM cases WHERE id = @id FOR UPDATE;

-- name: CaseImplementing :one
-- How many of a case's tasks are still being implemented: not started, or their latest run has
-- handed in nothing yet (queued, at work, or ended without a change), or a change that isn't
-- checked yet, failed its checks, waits for an answer or a decision, or is being revised. The
-- same tasks the case shows in Implement, but for one moment: a run that handed in its result is
-- through here even while it still winds down, so the checks that follow can start the reviews.
-- A task with an open pull request is past that: its change was pushed before.
SELECT count(*)::int FROM work_items wi
LEFT JOIN LATERAL (
	SELECT r.id FROM runs r WHERE r.work_item_id = wi.id ORDER BY r.created_at DESC LIMIT 1
) run ON true
LEFT JOIN change_sets cs ON cs.run_id = run.id
WHERE wi.case_id = @case_id
	AND NOT EXISTS (SELECT 1 FROM pull_requests p WHERE p.work_item_id = wi.id AND p.state = 'open')
	AND (run.id IS NULL OR cs.id IS NULL OR cs.status NOT IN ('reviewing', 'ready', 'empty'));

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

-- name: CaseStillToShip :one
-- How many of a case's tasks still wait for their push to be decided: not started, or their
-- latest run has handed in nothing yet (queued, at work, or ended without a change), or a
-- change that isn't checked, isn't ready, failed its checks, waits for an answer or a decision,
-- is being revised, or is still being reviewed. A task with an open pull request is past that:
-- its change was pushed before. The same for the case's pushes as CaseImplementing for its
-- reviews (D113), but a change in review still waits for the push it must be decided with.
SELECT count(*)::int FROM work_items wi
LEFT JOIN LATERAL (
	SELECT r.id FROM runs r WHERE r.work_item_id = wi.id ORDER BY r.created_at DESC LIMIT 1
) run ON true
LEFT JOIN change_sets cs ON cs.run_id = run.id
WHERE wi.case_id = @case_id
	AND NOT EXISTS (SELECT 1 FROM pull_requests p WHERE p.work_item_id = wi.id AND p.state = 'open')
	AND (run.id IS NULL OR cs.id IS NULL OR cs.status NOT IN ('ready', 'empty'));

-- name: WorkItemHasOpenPull :one
-- Whether the change's own ticket has a pull request open: its change was pushed before, so a
-- follow-up fix proposes regardless of the case's other tasks (D98, D127).
SELECT EXISTS (SELECT 1 FROM pull_requests p WHERE p.work_item_id = @work_item_id AND p.state = 'open');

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
