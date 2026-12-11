-- +goose Up
-- A run's time limit is its own working time (D84): the clock starts when the run starts, not
-- when it was queued, and time its model calls spend waiting for a slot moves the deadline, up
-- to three times the limit in all.
ALTER TABLE runs ADD COLUMN time_limit_seconds integer NOT NULL DEFAULT 0;
UPDATE runs SET time_limit_seconds = greatest(0, extract(epoch FROM deadline - coalesce(started_at, created_at)))::integer;

-- +goose Down
ALTER TABLE runs DROP COLUMN time_limit_seconds;
