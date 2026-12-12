-- name: FixCandidates :many
-- Open findings Zunft may fix on its own (D95): new, high or medium, from the Auditor, in an
-- active repository, with no ticket and no design made from them and no "handled elsewhere"
-- waiting; the most severe and oldest first. judgement is the newest judgement's status, empty
-- without one.
SELECT f.id, f.repo_id::uuid AS repo_id, f.detector, f.severity, f.title, f.explanation, f.fix, f.evidence,
	coalesce(j.status, '')::text AS judgement
FROM findings f
JOIN repos r ON r.id = f.repo_id AND r.archived_at IS NULL
LEFT JOIN LATERAL (
	SELECT fj.status FROM finding_judgements fj WHERE fj.finding_id = f.id ORDER BY fj.created_at DESC LIMIT 1
) j ON true
WHERE f.status = 'new' AND f.severity IN ('high', 'medium') AND f.detector LIKE 'auditor:%'
	AND NOT EXISTS (SELECT 1 FROM work_items wi WHERE wi.finding_id = f.id)
	AND NOT EXISTS (SELECT 1 FROM designs d WHERE d.finding_id = f.id)
	AND coalesce(j.status, '') <> 'pending'
ORDER BY CASE f.severity WHEN 'high' THEN 0 ELSE 1 END, f.first_seen
LIMIT @max_rows;

-- name: RunningFixes :one
-- The automatic fixes at work: the Architect's runs on designs Zunft made from findings, and the
-- Engineer's on their tickets, queued or running. A design that waits for an engineer isn't one.
SELECT (
	(SELECT count(*) FROM runs r JOIN work_items wi ON wi.id = r.work_item_id
		WHERE r.role = 'engineer' AND r.status IN ('queued', 'running') AND wi.finding_id IS NOT NULL AND wi.created_by IS NULL)
	+ (SELECT count(*) FROM runs r JOIN designs d ON d.id = r.design_id
		WHERE r.status IN ('queued', 'running') AND d.finding_id IS NOT NULL AND d.created_by IS NULL)
)::int;

-- name: FindingHasWorkItem :one
-- Whether a finding is taken on: a ticket or a design was made from it.
SELECT (EXISTS (SELECT 1 FROM work_items wi WHERE wi.finding_id = @finding_id)
	OR EXISTS (SELECT 1 FROM designs d WHERE d.finding_id = @finding_id))::bool;

-- name: FindingTasks :many
-- Each finding's newest ticket, how its newest run is doing (empty before one starts), and
-- whether a change from it waits for an ack.
SELECT DISTINCT ON (wi.finding_id) wi.finding_id::uuid AS finding_id, wi.id, wi.title,
	(wi.created_by IS NULL)::bool AS automatic,
	coalesce((SELECT r.status FROM runs r WHERE r.work_item_id = wi.id ORDER BY r.created_at DESC LIMIT 1), '')::text AS run_status,
	EXISTS (SELECT 1 FROM outbox_items o WHERE o.work_item_id = wi.id AND o.status = 'pending')::bool AS change_waits
FROM work_items wi
WHERE wi.finding_id = ANY(@finding_ids::uuid[])
ORDER BY wi.finding_id, wi.created_at DESC;
