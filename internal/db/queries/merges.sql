-- name: PushedUnmerged :many
-- The change sets with a part in this repository that were pushed as branches, without a pull
-- request, and aren't seen on the default branch yet (D111): what a fetch of the repository may
-- show as merged.
SELECT cs.id FROM change_sets cs
JOIN outbox_items o ON o.change_set_id = cs.id AND o.kind = 'push_change_set' AND o.status = 'done'
JOIN work_items wi ON wi.id = cs.work_item_id
WHERE cs.merged_at IS NULL
	AND NOT EXISTS (SELECT 1 FROM pull_requests p WHERE p.work_item_id = wi.id)
	AND (wi.repo_id = @repo_id OR EXISTS (SELECT 1 FROM change_set_repos p WHERE p.change_set_id = cs.id AND p.repo_id = @repo_id))
ORDER BY cs.created_at;

-- name: ChangeSetLandings :many
-- Where each part of a change set has to arrive: its repository, that repository's default
-- branch, and the commit that was pushed.
SELECT r.id AS repo_id, r.default_branch, cs.head_sha FROM change_sets cs
JOIN work_items wi ON wi.id = cs.work_item_id
JOIN repos r ON r.id = wi.repo_id
WHERE cs.id = @id AND cs.bundle_size > 0
UNION ALL
SELECT r.id AS repo_id, r.default_branch, p.head_sha FROM change_set_repos p
JOIN repos r ON r.id = p.repo_id
WHERE p.change_set_id = @id;

-- name: MarkChangeSetMerged :execrows
UPDATE change_sets SET merged_at = now() WHERE id = @id AND merged_at IS NULL;

-- name: MarkPushedMerged :execrows
-- A person says the task's pushed change was merged, e.g. squashed, which a fetch can't show.
UPDATE change_sets cs SET merged_at = now()
WHERE cs.id = (SELECT c.id FROM change_sets c WHERE c.work_item_id = @work_item_id ORDER BY c.created_at DESC LIMIT 1)
	AND cs.merged_at IS NULL
	AND EXISTS (SELECT 1 FROM outbox_items o WHERE o.change_set_id = cs.id AND o.kind = 'push_change_set' AND o.status = 'done');
