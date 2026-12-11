-- +goose Up

-- The Go modules a run may fetch from Zunft's module proxy: the module graph of its
-- repository at the change, downloaded by the worker before the run (D65).
ALTER TABLE runs ADD COLUMN go_modules text[] NOT NULL DEFAULT '{}';

-- +goose Down
ALTER TABLE runs DROP COLUMN go_modules;
