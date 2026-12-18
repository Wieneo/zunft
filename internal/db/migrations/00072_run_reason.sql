-- +goose Up

-- Why a run was started is stored with it. An Engineer run on a task is one of several things:
-- the task from the start, a fix of failed checks, a rebase of a branch that can't merge, the
-- continuation of a paused change or of a question, or the changes QA asked for. Zunft worked
-- that out for each briefing by looking for a row that named the run (a check, a conflict, the
-- run it continues), in a fixed order. The run says it now, and the run it continues is set when
-- it is created.
ALTER TABLE runs ADD COLUMN reason text NOT NULL DEFAULT 'start'
	CHECK (reason IN ('start', 'checks', 'conflict', 'dependencies', 'answer', 'revision'));

UPDATE runs r SET reason = 'conflict' FROM pull_request_conflicts c WHERE c.run_id = r.id;
UPDATE runs r SET reason = 'checks' FROM pull_request_checks c WHERE c.run_id = r.id AND r.reason = 'start';
UPDATE runs r SET reason = CASE WHEN cs.status = 'revised' THEN 'revision' WHEN cs.answer <> '' THEN 'answer' ELSE 'dependencies' END
FROM change_sets cs WHERE cs.run_id = r.continues_run_id AND r.reason = 'start';

-- +goose Down
ALTER TABLE runs DROP COLUMN reason;
