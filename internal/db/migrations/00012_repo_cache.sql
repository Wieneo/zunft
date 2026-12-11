-- +goose Up

-- The worker's clone of each repository (the repo cache): when it was last fetched, the default
-- branch's commit then, and the error if the last fetch failed.
ALTER TABLE repos ADD COLUMN synced_at timestamptz;
ALTER TABLE repos ADD COLUMN head_sha text NOT NULL DEFAULT '';
ALTER TABLE repos ADD COLUMN sync_error text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE repos DROP COLUMN sync_error;
ALTER TABLE repos DROP COLUMN head_sha;
ALTER TABLE repos DROP COLUMN synced_at;
