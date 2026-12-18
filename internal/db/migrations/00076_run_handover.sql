-- +goose Up

-- What a run that ended without its work being ready was doing and got stuck on (D142):
-- Zunft writes it when the run ends, from the run's own record, so the run that continues or
-- retries the work is told where the last one got to, and not only that it ended.
ALTER TABLE runs ADD COLUMN handover text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE runs DROP COLUMN handover;
