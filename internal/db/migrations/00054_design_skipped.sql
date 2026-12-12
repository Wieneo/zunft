-- +goose Up
-- A plan the Architect didn't produce (D112): after two runs without one, the Engineer works
-- from the task as written, and the design is skipped.
ALTER TABLE designs DROP CONSTRAINT designs_status_check;
ALTER TABLE designs ADD CONSTRAINT designs_status_check CHECK (status IN ('drafting', 'proposed', 'approved', 'failed', 'skipped'));

-- +goose Down
UPDATE designs SET status = 'failed' WHERE status = 'skipped';
ALTER TABLE designs DROP CONSTRAINT designs_status_check;
ALTER TABLE designs ADD CONSTRAINT designs_status_check CHECK (status IN ('drafting', 'proposed', 'approved', 'failed'));
