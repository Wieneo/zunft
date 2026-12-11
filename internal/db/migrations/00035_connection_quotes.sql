-- +goose Up

-- The text the Indexer quoted for a connection or reference (D93): Zunft found the line by it.
ALTER TABLE repo_connections ADD COLUMN quote text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE repo_connections DROP COLUMN quote;
