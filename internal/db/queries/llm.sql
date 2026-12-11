-- name: InsertLLMCall :exec
INSERT INTO llm_calls (
	started_at, client_kind, client_name, priority, endpoint, stream, status, error,
	queue_wait_ms, ttft_ms, duration_ms, prompt_tokens, output_tokens, slow, limit_at_start, run_id
) VALUES (
	@started_at, @client_kind, @client_name, @priority, @endpoint, @stream, @status, @error,
	@queue_wait_ms, @ttft_ms, @duration_ms, @prompt_tokens, @output_tokens, @slow, @limit_at_start, @run_id
);

-- name: LLMUsageByClient :many
-- Per client and endpoint since a point in time: calls, errors and slow calls, medians and
-- 95th percentiles of the waits, and token totals.
SELECT
	client_kind, client_name, endpoint,
	count(*)::int AS calls,
	count(*) FILTER (WHERE status <> 200)::int AS errors,
	count(*) FILTER (WHERE slow)::int AS slow,
	(percentile_cont(0.5) WITHIN GROUP (ORDER BY queue_wait_ms))::float8 AS wait_p50_ms,
	(percentile_cont(0.95) WITHIN GROUP (ORDER BY queue_wait_ms))::float8 AS wait_p95_ms,
	(percentile_cont(0.5) WITHIN GROUP (ORDER BY duration_ms))::float8 AS duration_p50_ms,
	(percentile_cont(0.95) WITHIN GROUP (ORDER BY duration_ms))::float8 AS duration_p95_ms,
	coalesce((percentile_cont(0.5) WITHIN GROUP (ORDER BY ttft_ms)), 0)::float8 AS ttft_p50_ms,
	coalesce((percentile_cont(0.5) WITHIN GROUP (
		ORDER BY output_tokens * 1000.0 / greatest(duration_ms - coalesce(ttft_ms, 0), 1)
	) FILTER (WHERE output_tokens >= 20)), 0)::float8 AS tokens_per_second_p50,
	coalesce(sum(prompt_tokens), 0)::bigint AS prompt_tokens,
	coalesce(sum(output_tokens), 0)::bigint AS output_tokens
FROM llm_calls
WHERE started_at >= @since
GROUP BY client_kind, client_name, endpoint
ORDER BY calls DESC;

-- name: RecentLLMCalls :many
SELECT * FROM llm_calls ORDER BY id DESC LIMIT @max_rows;

-- name: LLMLimitChangesSince :many
-- The changes since a point in time, plus the last one before it (the starting value).
SELECT c.* FROM llm_limit_changes c
WHERE c.at >= @since
   OR c.id = (SELECT p.id FROM llm_limit_changes p WHERE p.at < @since ORDER BY p.at DESC LIMIT 1)
ORDER BY c.at;

-- name: DeleteLLMCallsBefore :execrows
DELETE FROM llm_calls WHERE started_at < @before;

-- name: DeleteLLMLimitChangesBefore :execrows
DELETE FROM llm_limit_changes WHERE at < @before;

-- name: InsertLLMLimitChange :exec
INSERT INTO llm_limit_changes (limit_value, hard_cap, reason) VALUES (@limit_value, @hard_cap, @reason);

-- name: LockLLMGate :exec
-- Serialises everything that changes the shared gate, across replicas, until the
-- transaction ends.
SELECT pg_advisory_xact_lock(@key::bigint);

-- name: GetLLMGate :one
SELECT g.*, (now() - g.updated_at > interval '1 minute')::bool AS stale FROM llm_gate g WHERE g.id = 1;

-- name: InitLLMGate :exec
INSERT INTO llm_gate (id, adaptive_limit, hard_cap, night, updated_at)
VALUES (1, @adaptive_limit, @hard_cap, @night, now());

-- name: UpdateLLMGate :exec
UPDATE llm_gate SET adaptive_limit = @adaptive_limit, hard_cap = @hard_cap, night = @night, updated_at = now()
WHERE id = 1;

-- name: InsertLLMSlot :one
INSERT INTO llm_slots (priority, owner) VALUES (@priority, @owner) RETURNING id;

-- name: DeleteLLMSlot :one
-- Removes a slot; says whether it was running (granted) or still waiting.
DELETE FROM llm_slots WHERE id = @id RETURNING (granted_at IS NOT NULL)::bool AS granted;

-- name: TouchLLMSlots :exec
UPDATE llm_slots SET seen_at = now() WHERE id = ANY(@ids::bigint[]);

-- name: ExpireLLMSlots :execrows
-- Slots of replicas that stopped touching them: they died, or lost the database.
DELETE FROM llm_slots WHERE seen_at < now() - interval '1 minute';

-- name: CountLLMSlots :one
SELECT
	count(*) FILTER (WHERE granted_at IS NOT NULL)::int AS running,
	count(*) FILTER (WHERE granted_at IS NULL)::int AS waiting
FROM llm_slots;

-- name: GrantLLMSlots :many
-- Hands free slots to the waiting calls with the highest priority, oldest first. A waiting
-- call moves up one priority class for every @age_seconds it has waited, so no call starves.
UPDATE llm_slots SET granted_at = now()
WHERE id IN (
	SELECT w.id FROM llm_slots w WHERE w.granted_at IS NULL
	ORDER BY w.priority - floor(extract(epoch FROM now() - w.enqueued_at) / @age_seconds::float8), w.id
	LIMIT greatest(0, @free::int)
)
RETURNING id;

-- name: GrantedLLMSlots :many
SELECT id FROM llm_slots WHERE id = ANY(@ids::bigint[]) AND granted_at IS NOT NULL;

-- name: NotifyLLMSlots :exec
-- Wakes the replicas waiting for slots (delivered when the transaction commits).
SELECT pg_notify('llm_slots', '');
