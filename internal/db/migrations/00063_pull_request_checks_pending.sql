-- +goose Up
-- A commit status can stay pending for as long as it waits for people, so Zunft records a failure
-- without it after a while: the contexts that hadn't reported by then (D126).
ALTER TABLE pull_request_checks ADD COLUMN pending text[] NOT NULL DEFAULT '{}';

-- +goose Down
ALTER TABLE pull_request_checks DROP COLUMN pending;
