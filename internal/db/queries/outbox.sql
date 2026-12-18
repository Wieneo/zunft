-- name: InsertOutboxItem :one
INSERT INTO outbox_items (kind, status, title, target, change_set_id, work_item_id, run_id)
VALUES (@kind, 'pending', @title, @target, @change_set_id, @work_item_id, @run_id)
ON CONFLICT DO NOTHING
RETURNING *;

-- name: SupersedeOutboxItems :many
-- Older pending proposals for the same ticket, once a newer one exists.
UPDATE outbox_items SET status = 'superseded', finished_at = now()
WHERE work_item_id = @work_item_id AND status = 'pending' AND id <> @keep
RETURNING id;

-- name: GetOutboxItem :one
SELECT * FROM outbox_items WHERE id = @id;

-- name: OutboxItemForChangeSet :one
SELECT * FROM outbox_items WHERE change_set_id = @change_set_id;

-- name: ListOutboxItems :many
SELECT * FROM outbox_items
WHERE (sqlc.narg(status)::text IS NULL OR status = sqlc.narg(status))
ORDER BY created_at DESC LIMIT @max_rows;

-- name: PendingOutboxItems :many
-- Every item that waits for a decision, oldest first.
SELECT * FROM outbox_items WHERE status = 'pending' ORDER BY created_at;

-- name: CountPendingOutbox :one
SELECT count(*) FROM outbox_items WHERE status = 'pending';

-- name: DecideOutboxItem :one
-- An engineer's ack or rejection of a pending item; a failed one can be acked again.
UPDATE outbox_items SET status = @status, decided_by = @decided_by, decided_at = now(), reason = @reason, error = ''
WHERE id = @id AND (status = 'pending' OR (status = 'failed' AND @status::text = 'acked'))
RETURNING *;

-- name: StartOutboxItem :one
UPDATE outbox_items SET status = 'running', attempts = attempts + 1
WHERE id = @id AND status IN ('acked', 'running')
RETURNING *;

-- name: FinishOutboxItem :one
-- open_pull_url: where a person opens the pull request for what the item pushed (D124).
-- moved_to: where the branch was found when the push was refused because someone else pushed to
-- it (D137). It stays once it is known: the run that puts the change on top of it starts there.
UPDATE outbox_items SET status = @status, result = @result, error = @error, open_pull_url = @open_pull_url,
  moved_to = coalesce(nullif(@moved_to::text, ''), moved_to), finished_at = now()
WHERE id = @id AND status = 'running'
RETURNING *;

-- name: WithdrawMovedPush :one
-- Someone else pushed to the branch a push goes onto while it waited for an ack: Zunft takes the
-- push back, and notes where the branch is (D139). Not one a person decided meanwhile.
UPDATE outbox_items SET status = 'withdrawn', reason = @reason, moved_to = @moved_to, finished_at = now()
WHERE id = @id AND kind = 'push_change_set' AND status = 'pending'
RETURNING *;

-- name: IsChangeOfWorkItem :one
-- Whether a commit is the head of a change Zunft holds for a task: a branch found there was
-- pushed by Zunft, not by someone else (D139).
SELECT EXISTS (SELECT 1 FROM change_sets WHERE work_item_id = @work_item_id AND head_sha = @head_sha::text AND bundle_size > 0);

-- name: InsertReviewOutboxItem :one
INSERT INTO outbox_items (kind, status, title, target, review_id, review_request_id, run_id)
VALUES ('post_review', 'pending', @title, @target, @review_id, @review_request_id, sqlc.narg('run_id'))
ON CONFLICT DO NOTHING
RETURNING *;

-- name: SupersedeReviewOutboxItems :many
-- Older pending reviews of the same pull request, once a newer one exists.
UPDATE outbox_items SET status = 'superseded', finished_at = now()
WHERE review_request_id = @review_request_id AND kind = 'post_review' AND status = 'pending' AND id <> @keep
RETURNING id;

-- name: WithdrawReviewPosts :many
-- A pull request ended, merged or closed: its pending reviews are withdrawn (D131).
UPDATE outbox_items SET status = 'withdrawn', reason = @reason, finished_at = now()
WHERE review_request_id = @review_request_id AND kind = 'post_review' AND status = 'pending'
RETURNING id;

-- name: OutboxItemForReview :one
SELECT * FROM outbox_items WHERE review_id = @review_id AND kind = 'post_review';

-- name: LockOutboxItem :one
SELECT * FROM outbox_items WHERE id = @id FOR UPDATE;

-- name: AutoAckOutboxItem :one
-- Zunft acks a push itself: a fix for a pull request's failing checks or a rebase of its branch,
-- of the few it pushes on its own (D140).
UPDATE outbox_items SET status = 'acked', decided_at = now(), auto_acked = true
WHERE id = @id AND status = 'pending'
RETURNING *;

-- name: OwnPushesOfWorkItem :many
-- The pushes of a task's changes that Zunft acked itself and carried out, oldest first (D140).
SELECT * FROM outbox_items
WHERE work_item_id = @work_item_id AND kind = 'push_change_set' AND auto_acked AND status = 'done'
ORDER BY finished_at;

-- name: WaitingPushOfWorkItem :one
-- The push of a task's change that waits for an ack: one at most, since a newer one replaces it.
SELECT * FROM outbox_items
WHERE work_item_id = @work_item_id AND kind = 'push_change_set' AND status = 'pending'
ORDER BY created_at DESC LIMIT 1;

-- name: PushedChangeAt :one
-- The change of a task that Zunft pushed and whose head is a commit: a branch found there was
-- last pushed by Zunft.
SELECT cs.* FROM change_sets cs JOIN outbox_items o ON o.change_set_id = cs.id
WHERE cs.work_item_id = @work_item_id AND cs.head_sha = @head_sha::text AND cs.bundle_size > 0
	AND o.kind = 'push_change_set' AND o.status = 'done'
ORDER BY o.finished_at DESC LIMIT 1;

-- name: PushesForWorkItem :many
-- The pushes proposed for a task's changes, newest first.
SELECT * FROM outbox_items WHERE work_item_id = @work_item_id AND kind = 'push_change_set' ORDER BY created_at DESC;

-- name: WithdrawPushes :many
-- A person sent the task back to the Engineer: the pushes of its changes that wait for an ack, or
-- failed, are taken back (D136).
UPDATE outbox_items SET status = 'withdrawn', reason = @reason, finished_at = now()
WHERE work_item_id = @work_item_id AND kind = 'push_change_set' AND status IN ('pending', 'failed')
RETURNING id;
