-- +goose Up

-- Several workers (worker HA). A running run is watched by one worker, which holds a lease and
-- renews it; when that worker stops or dies, another one watches the run on to its end.
ALTER TABLE runs ADD COLUMN supervisor text NOT NULL DEFAULT '';
ALTER TABLE runs ADD COLUMN supervised_until timestamptz;
CREATE INDEX runs_supervision_idx ON runs (supervised_until) WHERE status = 'running';

-- The default branch's head that was analysed after a fetch (catalog, checks, code index): each
-- head once, by whichever worker fetched it first.
ALTER TABLE repos ADD COLUMN analysed_sha text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE repos DROP COLUMN analysed_sha;
DROP INDEX runs_supervision_idx;
ALTER TABLE runs DROP COLUMN supervised_until;
ALTER TABLE runs DROP COLUMN supervisor;
