-- name: UpsertPullRequest :one
INSERT INTO pull_requests (repo_id, number, url, title, head_branch, base_branch, head_sha, state, draft, author, work_item_id)
VALUES (@repo_id, @number, @url, @title, @head_branch, @base_branch, @head_sha, @state, @draft, @author, sqlc.narg('work_item_id'))
ON CONFLICT (repo_id, number) DO UPDATE SET
	url = EXCLUDED.url, title = EXCLUDED.title, head_branch = EXCLUDED.head_branch, base_branch = EXCLUDED.base_branch,
	head_sha = EXCLUDED.head_sha, state = EXCLUDED.state, draft = EXCLUDED.draft,
	work_item_id = coalesce(EXCLUDED.work_item_id, pull_requests.work_item_id), updated_at = now()
RETURNING *;

-- name: PullRequestForWorkItem :one
-- The ticket's pull request in its own repository.
SELECT p.* FROM pull_requests p JOIN work_items wi ON wi.id = p.work_item_id AND wi.repo_id = p.repo_id
WHERE p.work_item_id = @work_item_id ORDER BY p.updated_at DESC LIMIT 1;

-- name: PullRequestsForWorkItem :many
-- All of the ticket's pull requests: its repository's, and for a ticket from before a task changed
-- one repository only (D112), the other repositories' too.
SELECT DISTINCT ON (repo_id) * FROM pull_requests WHERE work_item_id = @work_item_id ORDER BY repo_id, updated_at DESC;

-- name: RepoByRemote :one
-- The repository a pull request's event is about: GitHub names its clone URL, with or without
-- .git, or its page.
SELECT * FROM repos WHERE remote = ANY(@remotes::text[]) AND archived_at IS NULL ORDER BY created_at LIMIT 1;

-- name: GetPullRequest :one
SELECT * FROM pull_requests WHERE id = @id;

-- name: PullRequestByNumber :one
SELECT * FROM pull_requests WHERE repo_id = @repo_id AND number = @number;

-- name: PullRequestForReviewRequest :one
SELECT * FROM pull_requests WHERE review_request_id = @review_request_id;

-- name: SetPullRequestReviewRequest :exec
UPDATE pull_requests SET review_request_id = @review_request_id WHERE id = @id;

-- name: InsertGitHubEvent :one
INSERT INTO github_events (delivery, event, action, payload) VALUES (@delivery, @event, @action, @payload)
ON CONFLICT (delivery) DO NOTHING
RETURNING id;

-- name: GetGitHubEvent :one
SELECT * FROM github_events WHERE id = @id;

-- name: FinishGitHubEvent :exec
UPDATE github_events SET handled_at = now(), note = @note WHERE id = @id;

-- name: DeleteOldGitHubEvents :execrows
DELETE FROM github_events WHERE received_at < now() - interval '30 days';

-- name: LockPullRequest :one
SELECT * FROM pull_requests WHERE id = @id FOR UPDATE;

-- name: OwnPullRequestsAtHead :many
-- Zunft's own open pull requests whose head is a commit.
SELECT * FROM pull_requests
WHERE repo_id = @repo_id AND head_sha = @head_sha AND state = 'open' AND work_item_id IS NOT NULL;

-- name: InsertPullRequestCheck :one
INSERT INTO pull_request_checks (pull_request_id, head_sha, status, failures, pending, note)
VALUES (@pull_request_id, @head_sha, @status, @failures, @pending, @note)
ON CONFLICT (pull_request_id, head_sha) DO NOTHING
RETURNING *;

-- name: LockPullRequestCheck :one
SELECT * FROM pull_request_checks WHERE id = @id FOR UPDATE;

-- name: SetPullRequestCheckRun :exec
UPDATE pull_request_checks SET run_id = @run_id, note = '' WHERE id = @id;

-- name: SetPullRequestCheckNote :exec
UPDATE pull_request_checks SET note = @note WHERE id = @id;

-- name: CheckForRun :one
SELECT * FROM pull_request_checks WHERE run_id = @run_id;

-- name: LatestPullRequestCheck :one
SELECT * FROM pull_request_checks WHERE pull_request_id = @pull_request_id ORDER BY created_at DESC LIMIT 1;

-- name: LastPushedHead :one
-- The commit of the ticket's change Zunft pushed last.
SELECT cs.head_sha FROM outbox_items o JOIN change_sets cs ON cs.id = o.change_set_id
WHERE o.work_item_id = @work_item_id AND o.kind = 'push_change_set' AND o.status = 'done'
ORDER BY o.finished_at DESC LIMIT 1;

-- name: OwnPushedBranch :one
-- The task whose change Zunft pushed as this branch of the repository, at its latest push: the
-- commit, and whether QA reviewed that change before the ack. A pull request a person opens from
-- the branch carries the task's change (D124).
SELECT cs.work_item_id, cs.head_sha,
	EXISTS (SELECT 1 FROM reviews rv WHERE rv.change_set_id = cs.id) AS reviewed
FROM outbox_items o
JOIN change_sets cs ON cs.id = o.change_set_id
JOIN work_items wi ON wi.id = cs.work_item_id
WHERE o.kind = 'push_change_set' AND o.status = 'done' AND wi.repo_id = @repo_id AND cs.branch = @branch
ORDER BY o.finished_at DESC LIMIT 1;

-- name: SetPullRequestApproval :exec
-- A person approved (by set) or their approval went (by empty, only if it was theirs).
UPDATE pull_requests SET
	approved_by = CASE WHEN @approved_by::text <> '' THEN @approved_by::text ELSE '' END,
	approved_at = CASE WHEN @approved_by::text <> '' THEN now() ELSE NULL END
WHERE repo_id = @repo_id AND number = @number AND (@approved_by::text <> '' OR approved_by = @login::text);

-- name: CountAutoPush :one
-- One more follow-up fix pushed without an ack, if fewer than the limit were.
UPDATE pull_requests SET auto_pushes = auto_pushes + 1
WHERE id = @id AND auto_pushes < @max_pushes::int
RETURNING auto_pushes;
