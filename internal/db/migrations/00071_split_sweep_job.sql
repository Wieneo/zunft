-- +goose Up

-- The job that advances running review splits is called split_sweep now: "case" names a piece of
-- work (D101), not a review in parts. A job of the old kind that still waits has no worker and
-- would only fail until River discards it. River's own tables come after Zunft's on a new
-- database, hence the check.
-- +goose StatementBegin
DO $$
BEGIN
    IF to_regclass('river_job') IS NOT NULL THEN
        DELETE FROM river_job WHERE kind = 'case_sweep' AND state NOT IN ('completed', 'cancelled', 'discarded');
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
-- Nothing to bring back: a job of the old kind has no worker.
