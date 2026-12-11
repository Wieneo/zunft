-- name: UpsertService :one
INSERT INTO services (name) VALUES (@name)
ON CONFLICT (name) DO UPDATE SET name = excluded.name
RETURNING *;

-- name: GetServiceByName :one
SELECT * FROM services WHERE name = @name;

-- name: ListServices :many
SELECT * FROM services ORDER BY name;

-- name: UpdateService :one
UPDATE services SET team = @team, tier = sqlc.narg(tier), description = @description, updated_at = now()
WHERE id = @id
RETURNING *;

-- name: ListServiceFacts :many
SELECT f.*, coalesce(r.name, '')::text AS repo_name
FROM service_facts f LEFT JOIN repos r ON r.id = f.repo_id
ORDER BY f.kind, f.value;

-- name: UpsertDiscoveredFact :one
-- A fact discovery found. If it's known already, discovery only notes that it saw it again: the
-- status an engineer gave it stays, and an engineer's own fact isn't touched.
INSERT INTO service_facts (service_id, kind, value, origin, status, repo_id, path, commit_sha, rule)
VALUES (@service_id, @kind, @value, @origin, @status, @repo_id, @path, @commit_sha, @rule)
ON CONFLICT (service_id, kind, value) DO UPDATE SET
  seen_at = now(),
  origin = CASE WHEN service_facts.origin = 'human' THEN 'human' ELSE excluded.origin END,
  rule = CASE WHEN service_facts.origin = 'human' THEN service_facts.rule ELSE excluded.rule END,
  repo_id = CASE WHEN service_facts.origin = 'human' THEN service_facts.repo_id ELSE excluded.repo_id END,
  path = CASE WHEN service_facts.origin = 'human' THEN service_facts.path ELSE excluded.path END,
  commit_sha = CASE WHEN service_facts.origin = 'human' THEN service_facts.commit_sha ELSE excluded.commit_sha END
RETURNING id, (xmax = 0)::boolean AS inserted;

-- name: DeleteStaleFacts :execrows
-- Facts from a repository that its latest discovery pass didn't see again: run in the pass's
-- transaction, whose now() every fact it touched carries. Rejections stay, so discovery doesn't
-- propose them again; an engineer's facts stay.
DELETE FROM service_facts
WHERE repo_id = @repo_id AND origin <> 'human' AND status <> 'rejected' AND seen_at < now();

-- name: DeleteEmptyServices :execrows
-- Services discovery created and nothing points to any more.
DELETE FROM services s
WHERE s.team = '' AND s.description = '' AND s.tier IS NULL
  AND NOT EXISTS (SELECT 1 FROM service_facts f WHERE f.service_id = s.id AND f.status <> 'rejected');

-- name: DecideServiceFact :one
-- A guess waits for a decision; a fact an agent reported can be rejected (D81), and stays rejected
-- when the Indexer reports it again.
UPDATE service_facts SET status = @status, decided_by = @decided_by
WHERE id = @id AND (status = 'unconfirmed' OR (origin = 'agent' AND status = 'active' AND @status::text = 'rejected'))
RETURNING *;

-- name: AddHumanFact :one
INSERT INTO service_facts (service_id, kind, value, origin, status, decided_by)
VALUES (@service_id, @kind, @value, 'human', 'active', @decided_by)
ON CONFLICT (service_id, kind, value) DO UPDATE SET origin = 'human', status = 'active', decided_by = @decided_by
RETURNING *;

-- name: DeleteHumanFact :execrows
DELETE FROM service_facts WHERE id = @id AND origin = 'human';

-- name: CountUnconfirmedFacts :one
SELECT count(*) FROM service_facts WHERE status = 'unconfirmed';
