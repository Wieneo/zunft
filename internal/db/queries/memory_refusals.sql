-- name: InsertMemoryRefusal :one
INSERT INTO memory_refusals (memory_id, claim, correction, refuter_kind, refuter_id, refuter_name)
VALUES (sqlc.arg(memory_id), sqlc.arg(claim), sqlc.arg(correction), sqlc.arg(refuter_kind), sqlc.arg(refuter_id), sqlc.arg(refuter_name))
RETURNING *;

-- name: GetMemoryRefusal :one
SELECT * FROM memory_refusals WHERE id = sqlc.arg(id);

-- name: OpenRefusalForMemory :one
SELECT * FROM memory_refusals WHERE memory_id = sqlc.arg(memory_id) AND status = 'open';

-- name: ListOpenRefusals :many
-- Refusals that wait for a person, with the memory they dispute, newest first.
SELECT mr.id, mr.memory_id, mr.claim, mr.correction, mr.status, mr.refuter_kind, mr.refuter_id,
	mr.refuter_name, mr.created_at, mr.decided_by, mr.decided_at, mr.decision_note,
	me.content, me.scope, me.scope_ref, me.proposed_by_name, me.reviewed_by_name, me.created_at AS memory_created_at
FROM memory_refusals mr
JOIN memory_entries me ON me.id = mr.memory_id
WHERE mr.status = 'open'
ORDER BY mr.created_at DESC
LIMIT sqlc.arg(max_rows);

-- name: DecideMemoryRefusal :one
UPDATE memory_refusals
SET status = sqlc.arg(status), decided_by = sqlc.arg(decided_by), decided_at = now(),
	decision_note = sqlc.arg(decision_note)
WHERE id = sqlc.arg(id) AND status = 'open'
RETURNING *;

-- name: CountOpenRefusals :one
SELECT count(*) FROM memory_refusals WHERE status = 'open';

-- name: CountOpenProposalsForRefuter :one
-- An actor's facts waiting for confirmation: its outstanding proposals.
SELECT count(*) FROM memory_entries
WHERE proposed_by_kind = sqlc.arg(kind) AND proposed_by_id = sqlc.arg(id) AND status = 'proposed';

-- name: CountOpenRefusalsForRefuter :one
-- An actor's refusals waiting for a decision.
SELECT count(*) FROM memory_refusals
WHERE refuter_kind = sqlc.arg(kind) AND refuter_id = sqlc.arg(id) AND status = 'open';
