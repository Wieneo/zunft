-- name: InsertRepoAudit :one
INSERT INTO repo_audits (repo_id, commit_sha, status) VALUES (@repo_id, @commit_sha, 'running') RETURNING *;

-- name: InsertQueuedRepoAudit :one
-- "Audit now": first in line for the next free slot.
INSERT INTO repo_audits (repo_id, commit_sha, status, requested_by) VALUES (@repo_id, @commit_sha, 'queued', @requested_by)
RETURNING *;

-- name: SetRepoAuditRun :exec
UPDATE repo_audits SET run_id = @run_id WHERE id = @id;

-- name: StartQueuedRepoAudit :exec
UPDATE repo_audits SET status = 'running', commit_sha = @commit_sha, run_id = @run_id WHERE id = @id AND status = 'queued';

-- name: FailQueuedRepoAudit :exec
UPDATE repo_audits SET status = 'failed', error = @error, finished_at = now() WHERE id = @id AND status = 'queued';

-- name: QueuedRepoAudits :many
SELECT * FROM repo_audits WHERE status = 'queued' ORDER BY created_at, id LIMIT @max_rows;

-- name: RunningRepoAudits :one
SELECT count(*) FROM repo_audits WHERE status = 'running';

-- name: RepoAuditForRun :one
SELECT * FROM repo_audits WHERE run_id = @run_id;

-- name: RepoAudits :many
SELECT * FROM repo_audits WHERE repo_id = @repo_id ORDER BY created_at DESC LIMIT @max_rows;

-- name: RepoAuditsAhead :one
SELECT count(*) FROM repo_audits WHERE status = 'queued' AND (created_at, id) < (@created_at::timestamptz, @id::uuid);

-- name: AppendAuditFinding :one
-- A finding the run reports; at most @max_findings per audit.
UPDATE repo_audits SET reported = reported || jsonb_build_array(@finding::jsonb)
WHERE run_id = @run_id AND status = 'running' AND jsonb_array_length(reported) < @max_findings::int
RETURNING jsonb_array_length(reported)::int AS count;

-- name: AppendAuditResolution :exec
UPDATE repo_audits SET resolutions = resolutions || jsonb_build_array(@resolution::jsonb)
WHERE run_id = @run_id AND status = 'running';

-- name: SetAuditNote :one
-- What the Auditor looked at, while its audit is open. No row: it isn't open any more.
UPDATE repo_audits SET note = @note WHERE run_id = @run_id AND status = 'running' RETURNING id;

-- name: CompleteRepoAudit :exec
UPDATE repo_audits SET status = @status, found = @found, dropped = @dropped, resolved = @resolved, error = @error, finished_at = now()
WHERE id = @id AND status = 'running';

-- name: FailOrphanedRepoAudits :execrows
-- Audits whose run ended without the worker recording them, e.g. because a worker died.
UPDATE repo_audits a SET status = 'failed', error = 'The run ended without the audit being recorded: ' || r.error, finished_at = now()
FROM runs r WHERE r.id = a.run_id AND a.status = 'running' AND r.status NOT IN ('queued', 'running')
	AND r.finished_at < now() - interval '10 minutes';

-- name: ReposToAudit :many
-- Fetched, active repositories never audited, or whose default branch moved since their newest
-- audit and that audit is older than @refresh; not while one is queued or runs, not within
-- @retry_after of a failed one ending, and not after more than @retries failed at the commit: then
-- only a new commit or "Audit now" audits it again (D86). Those never audited first.
-- With @await_summary, a repository waits for its first summary (D110): the Auditor's briefing
-- carries it and the related repositories that follow from it. It doesn't wait where the Indexer
-- gave up: more than @retries summaries failed at the commit.
SELECT r.* FROM repos r
WHERE r.archived_at IS NULL AND r.head_sha <> '' AND r.sync_error = ''
	AND (NOT @await_summary::boolean
		OR EXISTS (SELECT 1 FROM repo_summaries s WHERE s.repo_id = r.id AND s.status = 'done')
		OR (SELECT count(*) FROM repo_summaries s WHERE s.repo_id = r.id AND s.status = 'failed' AND s.commit_sha = r.head_sha) > @retries::integer)
	AND NOT EXISTS (SELECT 1 FROM repo_audits a WHERE a.repo_id = r.id AND a.status IN ('queued', 'running'))
	AND NOT EXISTS (SELECT 1 FROM repo_audits a WHERE a.repo_id = r.id AND a.status = 'failed'
		AND coalesce(a.finished_at, a.created_at) > now() - @retry_after::interval)
	AND (SELECT count(*) FROM repo_audits a WHERE a.repo_id = r.id AND a.status = 'failed' AND a.commit_sha = r.head_sha) <= @retries::integer
	AND NOT EXISTS (SELECT 1 FROM repo_audits a WHERE a.repo_id = r.id AND a.status = 'done'
		AND (a.commit_sha = r.head_sha OR a.created_at > now() - @refresh::interval))
ORDER BY EXISTS (SELECT 1 FROM repo_audits a WHERE a.repo_id = r.id AND a.status = 'done'), r.created_at
LIMIT @max_rows;

-- name: LockAuditStarts :exec
SELECT pg_advisory_xact_lock(@key::bigint);
