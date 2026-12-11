-- +goose Up

-- A person's approval of a pull request on GitHub, as its webhooks tell (GitHub login), and how
-- many follow-up fixes Zunft pushed onto one of its own without an ack because of one (D98).
ALTER TABLE pull_requests ADD COLUMN approved_by text NOT NULL DEFAULT '';
ALTER TABLE pull_requests ADD COLUMN approved_at timestamptz;
ALTER TABLE pull_requests ADD COLUMN auto_pushes integer NOT NULL DEFAULT 0;

-- An item Zunft acked itself, because this person approved the pull request on GitHub (D98).
ALTER TABLE outbox_items ADD COLUMN approved_on_github text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE outbox_items DROP COLUMN approved_on_github;
ALTER TABLE pull_requests DROP COLUMN auto_pushes;
ALTER TABLE pull_requests DROP COLUMN approved_at;
ALTER TABLE pull_requests DROP COLUMN approved_by;
