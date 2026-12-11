-- +goose Up

-- Change sets checked before the outbox existed: propose pushing each ticket's latest one, if
-- it's ready and has no outbox item yet.
INSERT INTO outbox_items (kind, status, title, target, change_set_id, work_item_id, run_id)
SELECT 'push_change_set', 'pending', 'Push ' || cs.branch || ' to ' || r.name, r.name, cs.id, cs.work_item_id, cs.run_id
FROM change_sets cs
JOIN work_items w ON w.id = cs.work_item_id
JOIN repos r ON r.id = w.repo_id
WHERE cs.status = 'ready'
  AND cs.id = (SELECT c2.id FROM change_sets c2 WHERE c2.work_item_id = cs.work_item_id ORDER BY c2.created_at DESC LIMIT 1)
  AND NOT EXISTS (SELECT 1 FROM outbox_items o WHERE o.change_set_id = cs.id);

-- +goose Down
SELECT 1;
