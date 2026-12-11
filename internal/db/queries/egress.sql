-- name: ListBlocklistTerms :many
SELECT * FROM blocklist_terms ORDER BY lower(term);

-- name: InsertBlocklistTerm :one
INSERT INTO blocklist_terms (term, created_by) VALUES (@term, @created_by) RETURNING *;

-- name: DeleteBlocklistTerm :execrows
DELETE FROM blocklist_terms WHERE id = @id;

-- name: ListUserNames :many
SELECT display_name, email FROM users;

-- name: TakeWebRequest :one
-- One more web tool call for a run, if its budget allows.
UPDATE runs SET web_requests = web_requests + 1
WHERE id = @id AND web_requests < @budget
RETURNING web_requests;

-- name: AddRunWebURL :exec
INSERT INTO run_web_urls (run_id, url, source) VALUES (@run_id, @url, @source)
ON CONFLICT DO NOTHING;

-- name: RunWebURLSource :one
SELECT source FROM run_web_urls WHERE run_id = @run_id AND url = @url;

-- name: CountRunWebURLs :one
SELECT count(*) FROM run_web_urls WHERE run_id = @run_id AND source = @source;

-- name: ListServiceNames :many
SELECT name FROM services ORDER BY name;

-- name: ListImageNames :many
SELECT DISTINCT value FROM service_facts WHERE kind = 'image' AND status <> 'rejected' ORDER BY value;

-- name: ListNameKinds :many
SELECT name, ordinary FROM name_kinds;

-- name: SetNameKind :exec
INSERT INTO name_kinds (name, ordinary, set_by) VALUES (@name, @ordinary, @set_by)
ON CONFLICT (name) DO UPDATE SET ordinary = excluded.ordinary, set_by = excluded.set_by, set_at = now();

-- name: DeleteNameKind :exec
DELETE FROM name_kinds WHERE name = @name;
