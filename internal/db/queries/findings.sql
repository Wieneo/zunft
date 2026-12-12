-- name: UpsertFinding :one
-- A detector saw an issue. Known ones are updated; a resolved one that's back opens again, as
-- new: without the note and the name of whoever resolved it. A dismissed one stays dismissed.
INSERT INTO findings (detector, fingerprint, domain, severity, title, explanation, fix, services, repo_id, evidence)
VALUES (@detector, @fingerprint, @domain, @severity, @title, @explanation, @fix, @services, @repo_id, @evidence)
ON CONFLICT (fingerprint) DO UPDATE SET
  last_seen = now(), severity = excluded.severity, title = excluded.title, explanation = excluded.explanation,
  fix = excluded.fix, services = excluded.services, evidence = excluded.evidence,
  status = CASE WHEN findings.status = 'resolved' THEN 'new' ELSE findings.status END,
  resolved_at = CASE WHEN findings.status = 'resolved' THEN NULL ELSE findings.resolved_at END,
  reason = CASE WHEN findings.status = 'resolved' THEN '' ELSE findings.reason END,
  decided_by = CASE WHEN findings.status = 'resolved' THEN NULL ELSE findings.decided_by END
RETURNING (xmax = 0)::boolean AS inserted, status;

-- name: ResolveUnseenFindings :execrows
-- Open findings of these detectors (in one repository, or over the catalog) that this pass
-- didn't see again: run in the pass's transaction, whose now() the seen ones carry. Nobody
-- decided that, so a note someone set it aside with, and their name, don't stay on it.
UPDATE findings SET status = 'resolved', resolved_at = now(), reason = '', decided_by = NULL
WHERE detector = ANY(@detectors::text[]) AND status IN ('new', 'acknowledged') AND last_seen < now()
  AND (CASE WHEN sqlc.narg(repo_id)::uuid IS NULL THEN repo_id IS NULL ELSE repo_id = sqlc.narg(repo_id)::uuid END);

-- name: ListFindings :many
SELECT f.*, coalesce(r.name, '')::text AS repo_name
FROM findings f LEFT JOIN repos r ON r.id = f.repo_id
WHERE (sqlc.narg(status)::text IS NULL OR f.status = sqlc.narg(status))
ORDER BY CASE f.severity WHEN 'high' THEN 0 WHEN 'medium' THEN 1 ELSE 2 END, f.last_seen DESC
LIMIT @max_rows;

-- name: GetFinding :one
SELECT f.*, coalesce(r.name, '')::text AS repo_name
FROM findings f LEFT JOIN repos r ON r.id = f.repo_id WHERE f.id = @id;

-- name: AcknowledgeNewFinding :execrows
-- Someone took a new finding on, e.g. as a task: it leaves Work's new findings, and stays open
-- until the detector no longer sees it.
UPDATE findings SET status = 'acknowledged', decided_by = @decided_by WHERE id = @id AND status = 'new';

-- name: DecideFinding :one
UPDATE findings SET status = @status, reason = @reason, decided_by = @decided_by,
  resolved_at = CASE WHEN @status::text = 'resolved' THEN now() ELSE resolved_at END
WHERE id = @id
RETURNING *;

-- name: FindingStats :many
-- Per detector: how its findings fared, so a detector most people dismiss gets fixed or removed.
SELECT detector, count(*) FILTER (WHERE status IN ('new', 'acknowledged'))::int AS open,
  count(*) FILTER (WHERE status = 'resolved')::int AS resolved,
  count(*) FILTER (WHERE status = 'dismissed')::int AS dismissed
FROM findings GROUP BY detector ORDER BY detector;

-- name: CountOpenFindings :one
SELECT count(*) FROM findings WHERE status = 'new';

-- name: OpenFindingsPerRepo :many
SELECT repo_id, count(*)::int AS total, (count(*) FILTER (WHERE severity IN ('medium', 'high')))::int AS serious,
	(count(*) FILTER (WHERE severity = 'high'))::int AS high
FROM findings WHERE status IN ('new', 'acknowledged') AND repo_id IS NOT NULL GROUP BY repo_id;

-- name: SetFindingRun :exec
UPDATE findings SET run_id = @run_id WHERE fingerprint = @fingerprint;

-- name: ResolveFinding :execrows
-- The Auditor saw an open finding of this repository fixed, or its file is gone. The reason is
-- the Auditor's, so the name of whoever set the finding aside before doesn't stay on it.
UPDATE findings SET status = 'resolved', resolved_at = now(), reason = @reason, run_id = @run_id, decided_by = NULL
WHERE id = @id AND repo_id = @repo_id AND status IN ('new', 'acknowledged');

-- name: OpenRepoFindings :many
SELECT * FROM findings WHERE repo_id = @repo_id AND status IN ('new', 'acknowledged') ORDER BY first_seen;

-- name: DismissedRepoFindings :many
-- What engineers dismissed in a repository, with their reasons, the latest first.
SELECT * FROM findings WHERE repo_id = @repo_id AND status = 'dismissed' ORDER BY last_seen DESC LIMIT @max_rows;
