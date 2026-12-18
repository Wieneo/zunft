-- +goose Up

-- Zunft acks a few pushes onto a task's pull request itself: fixes for its failing checks, and
-- rebases of a branch only Zunft pushed to (D140). A person's approval on GitHub is no longer
-- what lets one go (D98), so the item says that Zunft acked it, not who approved.
ALTER TABLE outbox_items ADD COLUMN auto_acked boolean NOT NULL DEFAULT false;
UPDATE outbox_items SET auto_acked = true WHERE approved_on_github <> '';
ALTER TABLE outbox_items DROP COLUMN approved_on_github;

-- +goose Down
ALTER TABLE outbox_items ADD COLUMN approved_on_github text NOT NULL DEFAULT '';
ALTER TABLE outbox_items DROP COLUMN auto_acked;
