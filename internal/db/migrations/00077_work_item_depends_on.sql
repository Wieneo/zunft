-- +goose Up

-- A design's ticket that builds on an earlier one (D144): its Engineer run starts only once the
-- earlier ticket's change is checked (ready or under review), and reads that repository at the
-- change's head, so the dependent work builds against the new code, not the old.
ALTER TABLE work_items ADD COLUMN depends_on uuid REFERENCES work_items (id) ON DELETE SET NULL;
CREATE INDEX work_items_depends_on_idx ON work_items (depends_on) WHERE depends_on IS NOT NULL;

-- +goose Down
DROP INDEX work_items_depends_on_idx;
ALTER TABLE work_items DROP COLUMN depends_on;
