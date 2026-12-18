-- name: InsertWorkItemInput :one
INSERT INTO work_item_inputs (work_item_id, run_id, text, created_by, outbox_item_id, head_sha)
VALUES (@work_item_id, @run_id, @text, @created_by, @outbox_item_id, @head_sha)
RETURNING *;

-- name: InputForRun :one
SELECT * FROM work_item_inputs WHERE run_id = @run_id;

-- name: InputsForWorkItem :many
-- A task's inputs, oldest first, with who gave each.
SELECT sqlc.embed(i), coalesce(u.display_name, '') AS by_name
FROM work_item_inputs i LEFT JOIN users u ON u.id = i.created_by
WHERE i.work_item_id = @work_item_id ORDER BY i.created_at, i.id;

-- name: OpenInputsForRun :many
-- What a run on a person's input has to do: its own input, and before it the task's earlier ones
-- that no run has handed anything in for since (the run on it was stopped by the next input, or
-- failed), oldest first.
SELECT sqlc.embed(i), coalesce(u.display_name, '') AS by_name
FROM work_item_inputs i LEFT JOIN users u ON u.id = i.created_by
JOIN work_item_inputs mine ON mine.run_id = @run_id AND mine.work_item_id = i.work_item_id
WHERE i.created_at <= mine.created_at
  AND (i.id = mine.id OR NOT EXISTS (
    SELECT 1 FROM change_sets cs WHERE cs.work_item_id = i.work_item_id AND cs.created_at > i.created_at))
ORDER BY i.created_at, i.id;

-- name: MoveInputToRun :execrows
-- The run that tries a failed run's input again takes it over.
UPDATE work_item_inputs SET run_id = @to_run WHERE run_id = @from_run;

-- name: LatestChangeSetWithCommits :one
-- The task's latest commits: its newest change set a run uploaded commits for.
SELECT * FROM change_sets WHERE work_item_id = @work_item_id AND bundle_size > 0 ORDER BY created_at DESC LIMIT 1;

-- name: ActiveRunsOnWorkItem :many
-- The runs at work on a task, or waiting to be: the Engineer's on it, and QA's on its changes.
SELECT r.* FROM runs r
WHERE r.status IN ('queued', 'running')
  AND (r.work_item_id = @work_item_id::uuid
    OR r.change_set_id IN (SELECT cs.id FROM change_sets cs WHERE cs.work_item_id = @work_item_id::uuid))
ORDER BY r.created_at;
