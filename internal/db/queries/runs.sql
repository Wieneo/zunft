-- name: InsertRepo :one
INSERT INTO repos (name, remote, default_branch, created_by)
VALUES (@name, @remote, @default_branch, @created_by)
RETURNING *;

-- name: UpdateRepo :one
UPDATE repos SET default_branch = @default_branch
WHERE id = @id
RETURNING *;

-- name: ListRepos :many
SELECT * FROM repos ORDER BY name;

-- name: GetRepo :one
SELECT * FROM repos WHERE id = @id;

-- name: GetRepoByName :one
SELECT * FROM repos WHERE name = @name;

-- name: DeleteRepo :execrows
-- Only repos that nothing refers to yet.
DELETE FROM repos r WHERE r.id = @id
  AND NOT EXISTS (SELECT 1 FROM review_requests rr WHERE rr.repo_id = r.id)
  AND NOT EXISTS (SELECT 1 FROM work_items wi WHERE wi.repo_id = r.id)
  AND NOT EXISTS (SELECT 1 FROM runs ru WHERE ru.repo_id = r.id);

-- name: InsertReviewRequest :one
INSERT INTO review_requests (repo_id, title, description, base, head, created_by, case_id)
VALUES (@repo_id, @title, @description, @base, @head, @created_by, @case_id)
RETURNING *;

-- name: GetReviewRequest :one
SELECT * FROM review_requests WHERE id = @id;

-- name: ListReviewRequests :many
SELECT * FROM review_requests ORDER BY created_at DESC LIMIT @max_rows;

-- name: InsertRun :one
-- The deadline is set again when the run starts; until then it bounds nothing.
INSERT INTO runs (role, status, repo_id, review_request_id, work_item_id, review_part_id, change_set_id, design_id, finding_check_id,
  token_budget, backend, harness, created_by, time_limit_seconds, deadline, reason, continues_run_id)
VALUES (@role, 'queued', @repo_id, @review_request_id, @work_item_id, @review_part_id, sqlc.narg(change_set_id), sqlc.narg(design_id),
  sqlc.narg(finding_check_id), @token_budget, @backend, @harness, @created_by, @time_limit_seconds,
  now() + make_interval(secs => @time_limit_seconds::integer), @reason, sqlc.narg(continues_run_id))
RETURNING *;

-- name: GetRun :one
SELECT * FROM runs WHERE id = @id;

-- name: GetRunByTokenHash :one
SELECT * FROM runs WHERE token_hash = @token_hash;

-- name: ListRuns :many
SELECT * FROM runs ORDER BY created_at DESC LIMIT @max_rows;

-- name: RunsForReviewRequest :many
-- The request's own runs, not those of a split's parts.
SELECT * FROM runs WHERE review_request_id = @review_request_id AND review_part_id IS NULL ORDER BY created_at DESC;

-- name: StartRun :one
-- The time limit counts from the start, not from when the run was queued.
UPDATE runs SET status = 'running', started_at = now(), token_hash = @token_hash,
  deadline = now() + make_interval(secs => time_limit_seconds)
WHERE id = @id AND status = 'queued'
RETURNING *;

-- name: ExtendRunDeadline :one
-- A model call waited for a slot: the deadline moves by that long, up to three times the run's
-- time limit after its start.
UPDATE runs SET deadline = least(deadline + make_interval(secs => @seconds::double precision),
  started_at + make_interval(secs => time_limit_seconds * 3))
WHERE id = @id AND status = 'running'
RETURNING deadline;

-- name: CancelRun :one
UPDATE runs SET status = 'cancelled', finished_at = now(), error = @error
WHERE id = @id AND status IN ('queued', 'running')
RETURNING *;

-- name: FinishRun :one
-- Ends an active run; a run that already ended keeps its outcome.
UPDATE runs SET status = @status, finished_at = now(), error = @error
WHERE id = @id AND status IN ('queued', 'running')
RETURNING *;

-- name: MarkRunSubmitted :execrows
UPDATE runs SET submitted_at = now() WHERE id = @id AND submitted_at IS NULL;

-- name: ChargeRunTokens :one
UPDATE runs SET tokens_used = tokens_used + @tokens WHERE id = @id RETURNING tokens_used, token_budget;

-- name: InsertRunEvent :exec
INSERT INTO run_events (run_id, kind, data) VALUES (@run_id, @kind, @data);

-- name: ListRunEvents :many
SELECT * FROM run_events WHERE run_id = @run_id AND id > @after ORDER BY id LIMIT @max_rows;

-- name: DeleteRunEventsBefore :execrows
-- Transcripts older than their retention (D25), a batch at a time, so no delete holds its locks
-- for long.
DELETE FROM run_events WHERE id IN (SELECT e.id FROM run_events e WHERE e.at < @before LIMIT @max_rows);

-- name: InsertReview :one
INSERT INTO reviews (run_id, review_request_id, change_set_id, verdict, summary, comments, missing_tests, split_id, uncovered)
VALUES (@run_id, sqlc.narg(review_request_id), sqlc.narg(change_set_id), @verdict, @summary, @comments, @missing_tests, @split_id, @uncovered)
RETURNING *;

-- name: ReviewForRun :one
SELECT * FROM reviews WHERE run_id = @run_id;

-- name: LatestReviewForRequest :one
SELECT * FROM reviews WHERE review_request_id = @review_request_id ORDER BY created_at DESC LIMIT 1;

-- name: ExpireRunsPastDeadline :many
-- Runs that outlived their deadline, e.g. because a worker died while running them, and runs that
-- waited a day without starting.
UPDATE runs SET status = 'timed_out', finished_at = now(),
  error = CASE WHEN status = 'queued' THEN 'The run waited a day without starting.' ELSE 'The run passed its deadline.' END
WHERE (status = 'running' AND deadline < now()) OR (status = 'queued' AND created_at < now() - interval '24 hours')
RETURNING id;

-- name: InsertWorkItem :one
INSERT INTO work_items (repo_id, title, description, base, created_by, finding_id, case_id)
VALUES (@repo_id, @title, @description, @base, @created_by, @finding_id, @case_id)
RETURNING *;

-- name: SetWorkItemDependsOn :exec
-- The ticket a work item's change builds on (D144): it is checked before the work item starts.
UPDATE work_items SET depends_on = @depends_on WHERE id = @id;

-- name: DependentsToStart :many
-- Work items whose dependency's change is checked by now and which haven't started: their
-- Engineer run can begin, against the dependency's change head (D144). A checked change is
-- ready, reviewing while QA reviews it before the ack, or empty (the task needed no change);
-- one that was checked and rejected doesn't count, so the design's order is honored even when
-- an earlier change failed.
SELECT wi.id FROM work_items wi
JOIN work_items dep ON dep.id = wi.depends_on
WHERE NOT EXISTS (SELECT 1 FROM runs r WHERE r.work_item_id = wi.id AND r.status IN ('queued', 'running'))
  AND EXISTS (SELECT 1 FROM change_sets cs WHERE cs.work_item_id = dep.id AND cs.status IN ('ready', 'reviewing', 'empty'));

-- name: GetWorkItem :one
SELECT * FROM work_items WHERE id = @id;

-- name: ListWorkItems :many
SELECT * FROM work_items ORDER BY created_at DESC LIMIT @max_rows;

-- name: ReviewRunning :one
-- Whether a run of the request is still to end, a part's included.
SELECT EXISTS (SELECT 1 FROM runs WHERE review_request_id = @review_request_id AND status IN ('queued', 'running'));

-- name: AllRunsForReviewRequest :many
-- All the request's runs, its split's parts included, for a case's timeline.
SELECT * FROM runs WHERE review_request_id = @review_request_id ORDER BY created_at DESC;

-- name: RunsForWorkItem :many
SELECT * FROM runs WHERE work_item_id = @work_item_id ORDER BY created_at DESC;

-- name: LatestRunForWorkItem :one
SELECT * FROM runs WHERE work_item_id = @work_item_id ORDER BY created_at DESC LIMIT 1;

-- name: InsertChangeSet :one
INSERT INTO change_sets (run_id, work_item_id, status, summary, question, qa_rounds, pr_title, pr_body)
VALUES (@run_id, @work_item_id, @status, @summary, @question, @qa_rounds, @pr_title, @pr_body)
RETURNING *;

-- name: GetChangeSet :one
SELECT * FROM change_sets WHERE id = @id;

-- name: ChangeSetForRun :one
SELECT * FROM change_sets WHERE run_id = @run_id;

-- name: LatestChangeSetForWorkItem :one
SELECT * FROM change_sets WHERE work_item_id = @work_item_id ORDER BY created_at DESC LIMIT 1;

-- name: UploadChangeSet :one
-- The runner's upload, once, while the change set waits for it: a pending one, and a paused change
-- (its run's dependencies wait for a person, D99) or a question (D100), whose commits are kept
-- for the run that continues them. A pending one's status moves on with MoveChangeSet.
UPDATE change_sets SET branch = @branch, base_sha = @base_sha, head_sha = @head_sha, bundle_size = @bundle_size, uploaded_at = now()
WHERE run_id = @run_id AND uploaded_at IS NULL AND status IN ('pending', 'paused', 'question')
RETURNING *;

-- name: RecordChangeSetCheck :one
-- What Zunft's checks found. The status moves with MoveChangeSet.
UPDATE change_sets SET files = @files, checks = @checks, checked_at = now() WHERE id = @id
RETURNING *;

-- name: InsertChangeSetBundle :exec
INSERT INTO change_set_bundles (change_set_id, bundle) VALUES (@change_set_id, @bundle);

-- name: GetChangeSetBundle :one
SELECT bundle FROM change_set_bundles WHERE change_set_id = @change_set_id;

-- name: RecordRepoSync :exec
UPDATE repos SET synced_at = CASE WHEN @error::text = '' THEN now() ELSE synced_at END,
  head_sha = CASE WHEN @error::text = '' THEN @head_sha ELSE head_sha END,
  sync_error = @error
WHERE id = @id;

-- name: DeleteRepoDocs :exec
DELETE FROM repo_docs WHERE repo_id = @repo_id;

-- name: InsertRepoDoc :exec
INSERT INTO repo_docs (repo_id, path, content, commit_sha) VALUES (@repo_id, @path, @content, @commit_sha);

-- name: ListRepoDocs :many
SELECT * FROM repo_docs WHERE repo_id = @repo_id ORDER BY path;

-- name: DBNow :one
-- The database's time, for comparing with its timestamps: its clock, not ours.
SELECT now()::timestamptz;

-- name: ClaimRunSupervision :execrows
-- A worker takes or renews the lease on watching a running run: its own, a lapsed one, or one
-- nobody holds yet.
UPDATE runs SET supervisor = @supervisor, supervised_until = now() + @lease::interval
WHERE id = @id AND status = 'running'
	AND (supervisor = @supervisor OR supervised_until IS NULL OR supervised_until < now());

-- name: ReleaseRunSupervision :exec
-- A stopping worker hands the run over: the lease lapses at once.
UPDATE runs SET supervised_until = now() - interval '1 second' WHERE id = @id AND supervisor = @supervisor;

-- name: RunsToAdopt :many
-- Running runs on a backend that outlives its worker (Kubernetes) whose watcher's lease lapsed.
SELECT id FROM runs
WHERE status = 'running' AND backend = 'kubernetes' AND supervised_until < now()
ORDER BY supervised_until
LIMIT @max_rows;

-- name: ClaimRepoAnalysis :execrows
-- The worker that fetched a new head first analyses it; the others skip it.
UPDATE repos SET analysed_sha = @head WHERE id = @id AND analysed_sha <> @head;

-- name: ResetRepoAnalysis :exec
-- An analysis that failed is tried again after the next fetch.
UPDATE repos SET analysed_sha = '' WHERE id = @id AND analysed_sha = @head;

-- name: ReviewsToRetry :many
-- Review requests whose newest review failed at least @retry_after ago, after at most @retries
-- failures in a row (D86). A review is a QA run of the whole change or a review in parts. One a
-- person cancelled, or one refused before it started (a split without parts), ends the retries.
WITH reviews AS (
	SELECT r.review_request_id AS id, r.created_by, r.created_at, coalesce(r.finished_at, r.created_at) AS ended,
		r.status IN ('failed', 'timed_out') AS failed
	FROM runs r WHERE r.role = 'qa' AND r.review_part_id IS NULL AND r.review_request_id IS NOT NULL
	UNION ALL
	SELECT c.review_request_id, c.created_by, c.created_at, coalesce(c.finished_at, c.created_at),
		c.status = 'failed' AND EXISTS (SELECT 1 FROM review_parts t WHERE t.split_id = c.id)
	FROM review_splits c WHERE c.review_request_id IS NOT NULL
), marked AS (
	SELECT reviews.*, row_number() OVER w AS n, count(*) FILTER (WHERE NOT failed) OVER w AS ok_since
	FROM reviews WINDOW w AS (PARTITION BY id ORDER BY created_at DESC)
), streaks AS (
	SELECT id, count(*) AS failures FROM marked WHERE ok_since = 0 GROUP BY id
)
SELECT m.id::uuid AS review_request_id, coalesce(m.created_by, rr.created_by)::uuid AS user_id, s.failures::integer AS failures
FROM marked m JOIN streaks s ON s.id = m.id JOIN review_requests rr ON rr.id = m.id
WHERE m.n = 1 AND m.failed AND m.ended < now() - @retry_after::interval AND s.failures <= @retries::integer
	AND coalesce(m.created_by, rr.created_by) IS NOT NULL
	-- Not again while the retry asked for is planned: the worker plans a review before its run starts.
	AND NOT EXISTS (SELECT 1 FROM audit_log a WHERE a.at > now() - @retry_after::interval AND a.at > m.ended
		AND a.action = 'review_request.retry' AND a.target = m.id::text)
ORDER BY m.ended;

-- name: WorkItemsToRetry :many
-- Tickets whose newest Engineer run failed at least @retry_after ago, after at most @retries
-- failures in a row (D86). A run a person cancelled ends the retries.
WITH marked AS (
	SELECT r.work_item_id AS id, r.created_by, coalesce(r.finished_at, r.created_at) AS ended,
		r.status IN ('failed', 'timed_out') AS failed,
		row_number() OVER w AS n,
		count(*) FILTER (WHERE r.status NOT IN ('failed', 'timed_out')) OVER w AS ok_since
	FROM runs r WHERE r.role = 'engineer' AND r.work_item_id IS NOT NULL
	WINDOW w AS (PARTITION BY r.work_item_id ORDER BY r.created_at DESC)
), streaks AS (
	SELECT id, count(*) AS failures FROM marked WHERE ok_since = 0 GROUP BY id
)
SELECT m.id::uuid AS work_item_id, m.created_by AS run_by, wi.created_by AS ticket_by, s.failures::integer AS failures
FROM marked m JOIN streaks s ON s.id = m.id JOIN work_items wi ON wi.id = m.id
WHERE m.n = 1 AND m.failed AND m.ended < now() - @retry_after::interval AND s.failures <= @retries::integer
ORDER BY m.ended;

-- name: UpdateReviewRequestHead :one
UPDATE review_requests SET title = @title, description = @description, base = @base, head = @head
WHERE id = @id RETURNING *;

-- name: GetReview :one
SELECT * FROM reviews WHERE id = @id;

-- name: UpdateReviewDraft :one
-- An engineer's change to QA's draft before it's posted (D31).
UPDATE reviews SET verdict = @verdict, summary = @summary, comments = @comments, missing_tests = @missing_tests,
	edited_by = @edited_by, edited_at = now()
WHERE id = @id RETURNING *;

-- QA before the ack (D102)

-- name: RunsForChangeSet :many
-- QA's runs on a change set, newest first.
SELECT * FROM runs WHERE change_set_id = @change_set_id ORDER BY created_at DESC;

-- name: ReviewRunsForWorkItem :many
-- QA's runs on the ticket's change sets, newest first.
SELECT r.* FROM runs r JOIN change_sets cs ON cs.id = r.change_set_id
WHERE cs.work_item_id = @work_item_id ORDER BY r.created_at DESC;

-- name: ReviewForChangeSet :one
SELECT * FROM reviews WHERE change_set_id = @change_set_id ORDER BY created_at DESC LIMIT 1;

-- name: MoveChangeSet :one
-- The one statement that changes a change set's status: from the status it must be in to the next.
-- Which moves there are is engineer's to say (its changeSetMoves); no row: it wasn't in that
-- status, e.g. because something else moved it first.
UPDATE change_sets SET status = @status WHERE id = @id AND status = @was
RETURNING *;

-- name: ChangeSetsReviewed :many
-- Change sets in review whose QA runs all ended: the worker moves them on.
SELECT cs.id FROM change_sets cs
WHERE cs.status = 'reviewing'
  AND NOT EXISTS (SELECT 1 FROM runs r WHERE r.change_set_id = cs.id AND r.status IN ('queued', 'running'));

-- A change set's diff, kept apart from its row: only the view of one change set reads it.

-- name: SetChangeSetDiff :exec
INSERT INTO change_set_diffs (change_set_id, diff) VALUES (@change_set_id, @diff)
ON CONFLICT (change_set_id) DO UPDATE SET diff = EXCLUDED.diff;

-- name: ChangeSetDiff :one
SELECT diff FROM change_set_diffs WHERE change_set_id = @change_set_id;

-- name: CaseChangeSetByRepoHead :one
-- A case's checked change of one repository at its head, with its bundle, for a run of the
-- same case to read (D143): the sibling change isn't pushed anywhere, so it travels as its
-- bundle. A change under review or ready is checked.
SELECT cs.head_sha, cs.branch, b.bundle FROM change_sets cs
JOIN work_items wi ON wi.id = cs.work_item_id
JOIN change_set_bundles b ON b.change_set_id = cs.id
WHERE wi.case_id = @case_id AND wi.repo_id = @repo_id AND cs.head_sha = @head_sha
  AND cs.status IN ('ready', 'reviewing')
LIMIT 1;

-- Handover (D142): what a run that ended without its work being ready was doing and got stuck on.
-- Zunft writes it when the run ends; a run that continues or retries the work is told it.

-- name: GetRunHandover :one
SELECT handover FROM runs WHERE id = @id;

-- name: SetRunHandover :exec
UPDATE runs SET handover = @handover WHERE id = @id;
