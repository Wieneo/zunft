-- +goose Up
-- Live updates (00028) announced every change to runs, also the ones each model call makes: its
-- tokens, the deadline it moves, the watcher's lease. Every open browser then reloaded what it
-- shows of runs, cases included, with each model call. Runs are announced now when one is
-- created, changes its status, submits or is deleted; the pages that show a run's tokens poll
-- while it's at work.
DROP TRIGGER runs_notify ON runs;
CREATE TRIGGER runs_notify AFTER INSERT OR UPDATE OF status, submitted_at OR DELETE OR TRUNCATE ON runs
	FOR EACH STATEMENT EXECUTE FUNCTION zunft_notify_change();

-- +goose Down
DROP TRIGGER runs_notify ON runs;
CREATE TRIGGER runs_notify AFTER INSERT OR UPDATE OR DELETE OR TRUNCATE ON runs
	FOR EACH STATEMENT EXECUTE FUNCTION zunft_notify_change();
