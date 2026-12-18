-- +goose Up

-- A push that is refused because someone else pushed to the branch after the commit its change
-- starts from (D137): the item says where the branch was found instead. The Engineer then puts
-- the change on top of that commit, in a run started for that reason.
ALTER TABLE outbox_items ADD COLUMN moved_to text NOT NULL DEFAULT '';

ALTER TABLE runs DROP CONSTRAINT runs_reason_check;
ALTER TABLE runs ADD CONSTRAINT runs_reason_check
	CHECK (reason IN ('start', 'checks', 'conflict', 'dependencies', 'answer', 'revision', 'input', 'moved'));

-- +goose Down
UPDATE runs SET reason = 'start' WHERE reason = 'moved';
ALTER TABLE runs DROP CONSTRAINT runs_reason_check;
ALTER TABLE runs ADD CONSTRAINT runs_reason_check
	CHECK (reason IN ('start', 'checks', 'conflict', 'dependencies', 'answer', 'revision', 'input'));
ALTER TABLE outbox_items DROP COLUMN moved_to;
