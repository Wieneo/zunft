-- +goose Up

-- A person's input on a task (D136). Their words send the task back to the Engineer at any time:
-- a run that is working on the task is stopped, a push that waits for an ack is taken back, and
-- a new run goes on from the task's commits with the text. The same happens when a person
-- rejects a push and sends it back with their reason.
CREATE TABLE work_item_inputs (
	id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
	work_item_id   uuid NOT NULL REFERENCES work_items (id) ON DELETE CASCADE,
	-- The run that works on it: the one it started, or the one that tries again after that failed.
	run_id         uuid NOT NULL UNIQUE REFERENCES runs (id) ON DELETE CASCADE,
	text           text NOT NULL,
	created_by     uuid REFERENCES users (id) ON DELETE SET NULL,
	-- The push the text rejects, when it is the reason for rejecting one.
	outbox_item_id uuid REFERENCES outbox_items (id) ON DELETE SET NULL,
	-- The commit on the task's pushed branch the run starts from, and the only one its change is
	-- pushed onto. Empty for a run that goes on from a change that isn't pushed, or from the
	-- task's base.
	head_sha       text NOT NULL DEFAULT '',
	created_at     timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX work_item_inputs_work_item_idx ON work_item_inputs (work_item_id, created_at);

ALTER TABLE runs DROP CONSTRAINT runs_reason_check;
ALTER TABLE runs ADD CONSTRAINT runs_reason_check
	CHECK (reason IN ('start', 'checks', 'conflict', 'dependencies', 'answer', 'revision', 'input'));

-- +goose Down
DROP TABLE work_item_inputs;
UPDATE runs SET reason = 'start' WHERE reason = 'input';
ALTER TABLE runs DROP CONSTRAINT runs_reason_check;
ALTER TABLE runs ADD CONSTRAINT runs_reason_check
	CHECK (reason IN ('start', 'checks', 'conflict', 'dependencies', 'answer', 'revision'));
