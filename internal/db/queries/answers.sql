-- name: OpenQuestions :many
-- The Engineer's questions nobody answered: the latest change set of its ticket, and no run on the
-- ticket since.
SELECT cs.id, cs.run_id, cs.work_item_id, cs.summary, cs.question, cs.bundle_size, cs.created_at,
  wi.title AS work_item_title, r.name AS repo_name
FROM change_sets cs JOIN work_items wi ON wi.id = cs.work_item_id JOIN repos r ON r.id = wi.repo_id
WHERE cs.status = 'question'
  AND cs.id = (SELECT c2.id FROM change_sets c2 WHERE c2.work_item_id = cs.work_item_id ORDER BY c2.created_at DESC LIMIT 1)
  AND NOT EXISTS (SELECT 1 FROM runs ru WHERE ru.work_item_id = cs.work_item_id AND ru.created_at > cs.created_at)
ORDER BY cs.created_at;

-- name: CountOpenQuestions :one
SELECT count(*) FROM change_sets cs
WHERE cs.status = 'question'
  AND cs.id = (SELECT c2.id FROM change_sets c2 WHERE c2.work_item_id = cs.work_item_id ORDER BY c2.created_at DESC LIMIT 1)
  AND NOT EXISTS (SELECT 1 FROM runs ru WHERE ru.work_item_id = cs.work_item_id AND ru.created_at > cs.created_at);

-- name: AnswerChangeSet :one
-- An engineer's answer; the run that continues the task starts with it.
UPDATE change_sets SET status = 'continued', answer = @answer, answered_by = @answered_by, answered_at = now()
WHERE id = @id AND status = 'question'
RETURNING *;

-- name: UserDisplayName :one
SELECT display_name FROM users WHERE id = @id;
