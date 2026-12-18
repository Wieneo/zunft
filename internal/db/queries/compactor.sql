-- name: InsertCompaction :one
INSERT INTO compactions (repo_id, status, commit_sha, context_key, findings, requested_by)
VALUES (@repo_id, @status, @commit_sha, @context_key, @findings::uuid[], @requested_by)
RETURNING *;

-- name: StartCompaction :exec
UPDATE compactions SET status = 'running', run_id = @run_id, commit_sha = @commit_sha, context_key = @context_key,
	findings = @findings::uuid[]
WHERE id = @id;

-- name: QueuedCompactions :many
SELECT * FROM compactions WHERE status = 'queued' ORDER BY created_at, id;

-- name: RunningCompactions :one
SELECT count(*) FROM compactions WHERE status = 'running';

-- name: ActiveCompactionForRepo :one
SELECT count(*) FROM compactions WHERE repo_id = @repo_id AND status IN ('queued', 'running');

-- name: CompactionForRun :one
SELECT * FROM compactions WHERE run_id = @run_id;

-- name: RepoCompactions :many
SELECT * FROM compactions WHERE repo_id = @repo_id ORDER BY created_at DESC LIMIT @max_rows;

-- name: FailedCompactions :one
-- How often checks of a repository in this neighbourhood failed, and when the last one ended.
SELECT count(*)::int AS failures, coalesce(max(coalesce(finished_at, created_at)), 'epoch'::timestamptz)::timestamptz AS last_failed
FROM compactions WHERE repo_id = @repo_id AND context_key = @context_key AND status = 'failed';

-- name: AppendCompactionJudgement :one
UPDATE compactions SET reported = reported || jsonb_build_array(@judgement::jsonb)
WHERE run_id = @run_id AND status = 'running'
RETURNING jsonb_array_length(reported)::int AS count;

-- name: SetCompactionNote :one
-- What the Compactor checked, while its check is open. No row: it isn't open any more.
UPDATE compactions SET note = @note WHERE run_id = @run_id AND status = 'running' RETURNING id;

-- name: CompleteCompaction :exec
UPDATE compactions SET status = @status, error = @error, finished_at = now() WHERE id = @id AND status IN ('queued', 'running');

-- name: FailOrphanedCompactions :execrows
-- Checks whose run ended without the worker recording them, e.g. because a worker died.
UPDATE compactions c SET status = 'failed', error = 'The run ended without the check being recorded: ' || r.error, finished_at = now()
FROM runs r WHERE r.id = c.run_id AND c.status = 'running' AND r.status NOT IN ('queued', 'running')
	AND r.finished_at < now() - interval '10 minutes';

-- name: InsertRunRepo :exec
INSERT INTO run_repos (run_id, repo_id, relation) VALUES (@run_id, @repo_id, @relation);

-- name: RunRepos :many
SELECT rr.repo_id, rr.relation, r.name, r.head_sha FROM run_repos rr JOIN repos r ON r.id = rr.repo_id
WHERE rr.run_id = @run_id ORDER BY r.name;

-- name: RunMayFetch :one
SELECT EXISTS (SELECT 1 FROM run_repos WHERE run_id = @run_id AND repo_id = @repo_id);

-- name: InsertJudgement :one
INSERT INTO finding_judgements (finding_id, compaction_id, verdict, reason, evidence, context_key, status)
VALUES (@finding_id, @compaction_id, @verdict, @reason, @evidence, @context_key, @status)
RETURNING *;

-- name: LatestJudgements :many
-- Each finding's newest judgement.
SELECT DISTINCT ON (j.finding_id) j.* FROM finding_judgements j
WHERE j.finding_id = ANY(@finding_ids::uuid[])
ORDER BY j.finding_id, j.created_at DESC;

-- name: PendingJudgements :many
SELECT j.* FROM finding_judgements j JOIN findings f ON f.id = j.finding_id
WHERE j.status = 'pending' AND f.status IN ('new', 'acknowledged')
ORDER BY j.created_at;

-- name: GetJudgement :one
SELECT * FROM finding_judgements WHERE id = @id;

-- name: DecideJudgement :many
-- Decides a judgement waiting for an engineer, and with it every other of its finding that waits.
UPDATE finding_judgements SET status = @status, decided_by = @decided_by, decided_at = now()
WHERE status = 'pending' AND finding_id = (SELECT j.finding_id FROM finding_judgements j WHERE j.id = @id AND j.status = 'pending')
RETURNING *;

-- name: KeptJudgements :many
-- The "handled elsewhere" judgements engineers rejected: they said the finding holds.
SELECT * FROM finding_judgements
WHERE finding_id = ANY(@finding_ids::uuid[]) AND status = 'kept'
ORDER BY finding_id, created_at;

-- name: FindingsByID :many
SELECT * FROM findings WHERE id = ANY(@ids::uuid[])
ORDER BY CASE severity WHEN 'high' THEN 0 WHEN 'medium' THEN 1 ELSE 2 END, first_seen;
