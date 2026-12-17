-- +goose Up

-- A pushed change whose pull request a person opens (D124): where they open it, the code host's
-- form filled in with the task's title and what the Engineer did. Empty where Zunft opened the
-- pull request itself, where one was open already, and where there is none to open.
ALTER TABLE outbox_items ADD COLUMN open_pull_url text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE outbox_items DROP COLUMN open_pull_url;
