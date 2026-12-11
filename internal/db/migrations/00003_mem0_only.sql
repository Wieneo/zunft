-- Mem0 is the only memory engine: full-text search over memory_entries is no longer used.
-- Mem0 keeps its facts and vectors in its own schema (mem0), which it creates itself.

-- +goose Up
DROP INDEX IF EXISTS memory_entries_search_idx;

-- +goose Down
CREATE INDEX memory_entries_search_idx ON memory_entries USING gin (to_tsvector('english', content));
