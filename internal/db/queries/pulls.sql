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

-- name: SetPostedReview :exec
-- QA's review as it is on GitHub now: which review, of which commit, and its text (D146).
UPDATE pull_requests SET review_id = @review_id, review_head = @head, review_body = @body, review_shown = @shown WHERE id = @id;

-- name: SetReviewNoticeComment :exec
-- The id of the one comment that tells people of a review Zunft rewrote (D148); 0 for none.
UPDATE pull_requests SET review_notice_comment_id = @comment_id WHERE id = @id;

-- name: SetReviewShown :exec
-- What the review on GitHub says right now about a newer review that is under way (D146).
UPDATE pull_requests SET review_shown = @shown WHERE id = @id;

-- name: PullRequestsBehindTheirReview :many
-- The open pull requests whose head isn't the commit QA reviews or reviewed last, or isn't the
-- commit the review on GitHub is of: new commits came since (D146).
SELECT p.* FROM pull_requests p JOIN review_requests rr ON rr.id = p.review_request_id
WHERE p.state = 'open' AND p.head_sha <> ''
	AND (p.head_sha <> rr.head OR (p.review_id <> 0 AND (p.head_sha <> p.review_head OR p.review_shown <> 'done')))
ORDER BY p.updated_at;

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

-- name: PullRequestCheckAt :one
-- What Zunft knows of a pull request's checks at a commit, locked for the look that updates it.
SELECT * FROM pull_request_checks WHERE pull_request_id = @pull_request_id AND head_sha = @head_sha FOR UPDATE;

-- name: UpsertPullRequestCheck :one
-- What CI says about a pull request at a commit now, over what it said before (D127). The fix's
-- run and the note stay.
INSERT INTO pull_request_checks (pull_request_id, head_sha, status, failures, pending)
VALUES (@pull_request_id, @head_sha, @status, @failures, @pending)
ON CONFLICT (pull_request_id, head_sha) DO UPDATE SET
	status = EXCLUDED.status, failures = EXCLUDED.failures, pending = EXCLUDED.pending, updated_at = now()
RETURNING *;

-- name: ClearPullRequestCheckFix :exec
-- The failure is gone: so is the note on why no fix started, and a fix that was stopped.
UPDATE pull_request_checks SET note = '', run_id = CASE WHEN @keep_run::bool THEN run_id ELSE NULL END WHERE id = @id;

-- name: MarkChecksLooked :exec
-- Zunft looked at a pull request's checks. changed: they aren't as they were, or check runs
-- still run; a new head commit counts as a change too.
INSERT INTO pull_request_check_looks (pull_request_id, head_sha) VALUES (@pull_request_id, @head_sha)
ON CONFLICT (pull_request_id) DO UPDATE SET
	looked_at = now(), head_sha = EXCLUDED.head_sha,
	changed_at = CASE WHEN @changed::bool OR pull_request_check_looks.head_sha <> EXCLUDED.head_sha THEN now() ELSE pull_request_check_looks.changed_at END;

-- name: PullRequestsToLookAt :many
-- The open pull requests of tasks, with when Zunft last looked at the checks of their head commit
-- and since when those are as they are; never looked at: no times.
SELECT p.id, p.head_sha, l.looked_at, l.changed_at
FROM pull_requests p LEFT JOIN pull_request_check_looks l ON l.pull_request_id = p.id AND l.head_sha = p.head_sha
WHERE p.state = 'open' AND p.work_item_id IS NOT NULL AND p.head_sha <> ''
ORDER BY l.looked_at NULLS FIRST;

-- name: LockPullRequestCheck :one
SELECT * FROM pull_request_checks WHERE id = @id FOR UPDATE;

-- name: SetPullRequestCheckRun :exec
UPDATE pull_request_checks SET run_id = @run_id, note = '' WHERE id = @id;

-- name: SetPullRequestCheckNote :exec
UPDATE pull_request_checks SET note = @note WHERE id = @id;

-- name: CheckForRun :one
SELECT * FROM pull_request_checks WHERE run_id = @run_id;

-- name: LatestPullRequestCheck :one
SELECT * FROM pull_request_checks WHERE pull_request_id = @pull_request_id ORDER BY updated_at DESC LIMIT 1;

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

-- name: ReviewedChangeAt :one
-- Whether a commit is the head of a change of a task that QA reviewed: a pull request at it
-- carries what QA saw before the ack, also while the push's own record isn't finished (D124).
SELECT EXISTS (SELECT 1 FROM change_sets cs JOIN reviews rv ON rv.change_set_id = cs.id
	WHERE cs.work_item_id = @work_item_id AND cs.head_sha = @head_sha::text);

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

-- name: OpenOwnPullRequests :many
-- The open pull requests of tasks, whose heads the conflicts sweep merges into their
-- repositories' default branches (D133).
SELECT * FROM pull_requests WHERE state = 'open' AND work_item_id IS NOT NULL AND head_sha <> '';

-- name: UpsertPullRequestConflict :one
-- Does a pull request's head merge into the default branch's head (D133)? What Zunft recorded
-- for the head stays when it merges differently now: the run of a fix that went, and the note.
INSERT INTO pull_request_conflicts (pull_request_id, head_sha, base_sha, conflicts, files)
VALUES (@pull_request_id, @head_sha, @base_sha, @conflicts, @files)
ON CONFLICT (pull_request_id, head_sha) DO UPDATE SET
	base_sha = EXCLUDED.base_sha, conflicts = EXCLUDED.conflicts, files = EXCLUDED.files, updated_at = now()
RETURNING *;

-- name: LockPullRequestConflict :one
SELECT * FROM pull_request_conflicts WHERE id = @id FOR UPDATE;

-- name: LatestPullRequestConflict :one
-- What Zunft last found about merging a pull request's head into the default branch.
SELECT * FROM pull_request_conflicts WHERE pull_request_id = @pull_request_id ORDER BY updated_at DESC LIMIT 1;

-- name: SetPullRequestConflictRun :exec
-- The Engineer's rebase of the branch started for the conflict.
UPDATE pull_request_conflicts SET run_id = @run_id, note = '' WHERE id = @id;

-- name: SetPullRequestConflictNote :exec
-- Why no rebase starts for the conflict.
UPDATE pull_request_conflicts SET note = @note WHERE id = @id;

-- name: ConflictForRun :one
SELECT * FROM pull_request_conflicts WHERE run_id = @run_id;

-- name: SetCheckNoticeComment :exec
-- The id of the one comment the checks look keeps on the pull request (D133).
UPDATE pull_requests SET check_notice_comment_id = @comment_id WHERE id = @id;

-- name: SetConflictNoticeComment :exec
-- The id of the one comment the conflicts sweep keeps on the pull request (D133).
UPDATE pull_requests SET conflict_notice_comment_id = @comment_id WHERE id = @id;
