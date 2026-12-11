-- name: InsertSummary :one
INSERT INTO repo_summaries (repo_id, commit_sha, status) VALUES (@repo_id, @commit_sha, 'running') RETURNING *;

-- name: InsertQueuedSummary :one
-- "Summarise now": first in line for the next free slot.
INSERT INTO repo_summaries (repo_id, commit_sha, status, requested_by) VALUES (@repo_id, @commit_sha, 'queued', @requested_by)
RETURNING *;

-- name: QueuedSummaries :many
SELECT * FROM repo_summaries WHERE status = 'queued' ORDER BY created_at, id LIMIT @max_rows;

-- name: StartQueuedSummary :exec
UPDATE repo_summaries SET status = 'running', commit_sha = @commit_sha, run_id = @run_id WHERE id = @id AND status = 'queued';

-- name: FailQueuedSummary :exec
UPDATE repo_summaries SET status = 'failed', error = @error, finished_at = now() WHERE id = @id AND status = 'queued';

-- name: SummariesAhead :one
-- The queued summaries that start before this one.
SELECT count(*) FROM repo_summaries WHERE status = 'queued' AND (created_at, id) < (@created_at::timestamptz, @id::uuid);

-- name: LockSummaryStarts :exec
-- Serialises starting summaries, across replicas, until the transaction ends.
SELECT pg_advisory_xact_lock(@key::bigint);

-- name: SetSummaryRun :exec
UPDATE repo_summaries SET run_id = @run_id WHERE id = @id;

-- name: SummaryForRun :one
SELECT * FROM repo_summaries WHERE run_id = @run_id;

-- name: CompleteSummary :one
UPDATE repo_summaries SET status = 'done', summary = @summary, text = @text, finished_at = now()
WHERE run_id = @run_id AND status = 'running'
RETURNING *;

-- name: FailSummary :exec
UPDATE repo_summaries SET status = 'failed', error = @error, finished_at = now()
WHERE run_id = @run_id AND status = 'running';

-- name: FailOrphanedSummaries :execrows
-- Summaries whose run ended without submitting, e.g. because its worker died.
UPDATE repo_summaries s SET status = 'failed', error = 'The run ended without a summary: ' || r.error, finished_at = now()
FROM runs r WHERE r.id = s.run_id AND s.status = 'running' AND r.status NOT IN ('queued', 'running');

-- name: LatestSummary :one
-- A repository's newest finished summary.
SELECT * FROM repo_summaries WHERE repo_id = @repo_id AND status = 'done' ORDER BY created_at DESC LIMIT 1;

-- name: RepoSummaries :many
SELECT * FROM repo_summaries WHERE repo_id = @repo_id ORDER BY created_at DESC LIMIT @max_rows;

-- name: RunningSummaries :one
SELECT count(*) FROM repo_summaries WHERE status = 'running';

-- name: ReposToSummarise :many
-- Fetched, active repositories whose default branch moved since their newest summary (and that
-- summary is older than @refresh), or that have none; not while one is queued or runs, not within
-- @retry_after of a failed one ending, and not after more than @retries failed at the commit: then
-- only a new commit or "Summarise now" summarises it again (D86). Also, at most every @refresh,
-- those whose summary names references the Indexer couldn't place, once the catalog has gained a
-- repository or a service (D93). Those without any summary first.
SELECT r.* FROM repos r
WHERE r.archived_at IS NULL AND r.head_sha <> '' AND r.sync_error = ''
	AND NOT EXISTS (SELECT 1 FROM repo_summaries s WHERE s.repo_id = r.id AND s.status IN ('queued', 'running'))
	AND NOT EXISTS (SELECT 1 FROM repo_summaries s WHERE s.repo_id = r.id AND s.status = 'failed'
		AND coalesce(s.finished_at, s.created_at) > now() - @retry_after::interval)
	AND (SELECT count(*) FROM repo_summaries s WHERE s.repo_id = r.id AND s.status = 'failed' AND s.commit_sha = r.head_sha) <= @retries::integer
	AND (
		-- A summary from before the Indexer reported connections (D93) is written again, once.
		NOT EXISTS (SELECT 1 FROM repo_summaries s WHERE s.repo_id = r.id AND s.status = 'done'
			AND s.summary->'connections' IS NOT NULL
			AND (s.commit_sha = r.head_sha OR s.created_at > now() - @refresh::interval))
		-- The newest summary has references to repositories or services the Indexer didn't know,
		-- no engineer answered, and the catalog has gained a repository or a service since (D93).
		OR EXISTS (SELECT 1 FROM repo_summaries s
			WHERE s.id = (SELECT d.id FROM repo_summaries d WHERE d.repo_id = r.id AND d.status = 'done' ORDER BY d.created_at DESC LIMIT 1)
				AND s.created_at <= now() - @refresh::interval
				AND EXISTS (SELECT 1 FROM repo_connections c
					WHERE c.summary_id = s.id AND c.to_repo IS NULL AND c.to_service = '' AND NOT c.external
						AND NOT EXISTS (SELECT 1 FROM repo_links l WHERE l.from_repo = r.id AND l.uses = c.reference))
				AND (EXISTS (SELECT 1 FROM repos o WHERE o.id <> r.id AND o.archived_at IS NULL AND o.created_at > s.created_at)
					OR EXISTS (SELECT 1 FROM services v WHERE v.created_at > s.created_at)))
	)
ORDER BY EXISTS (SELECT 1 FROM repo_summaries s WHERE s.repo_id = r.id AND s.status = 'done'), r.created_at
LIMIT @max_rows;

-- name: SearchSummaries :many
-- Repositories whose newest summary (or name) matches the words, the best matches first.
-- Repositories without a summary match by name.
WITH latest AS (
	SELECT DISTINCT ON (s.repo_id) s.* FROM repo_summaries s WHERE s.status = 'done' ORDER BY s.repo_id, s.created_at DESC
)
SELECT r.id AS repo_id, r.name AS repo_name, coalesce(l.commit_sha, '')::text AS commit_sha, l.summary,
	coalesce(ts_rank(l.search, websearch_to_tsquery('english', @query)), 0)::real AS rank
FROM repos r LEFT JOIN latest l ON l.repo_id = r.id
WHERE r.archived_at IS NULL
	AND (l.search @@ websearch_to_tsquery('english', @query) OR r.name ILIKE '%' || @query || '%')
ORDER BY rank DESC, r.name
LIMIT @max_rows;

-- name: SummaryOverview :many
-- Per repository: its newest summary's state, and its newest finished summary.
WITH latest AS (
	SELECT DISTINCT ON (repo_id) repo_id, status, commit_sha FROM repo_summaries ORDER BY repo_id, created_at DESC
), done AS (
	SELECT DISTINCT ON (repo_id) repo_id, commit_sha, summary FROM repo_summaries WHERE status = 'done' ORDER BY repo_id, created_at DESC
)
SELECT l.repo_id, l.status, d.commit_sha AS done_commit, d.summary AS done_summary
FROM latest l LEFT JOIN done d ON d.repo_id = l.repo_id;
