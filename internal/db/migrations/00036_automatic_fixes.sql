-- +goose Up

-- The finding a ticket is made from (D95): by a person ("Make it a task"), or by Zunft when the
-- model has room (created_by is NULL). A finding with a ticket isn't fixed automatically.
ALTER TABLE work_items ADD COLUMN finding_id uuid REFERENCES findings (id) ON DELETE SET NULL;
CREATE INDEX work_items_finding_idx ON work_items (finding_id) WHERE finding_id IS NOT NULL;

-- +goose Down
ALTER TABLE work_items DROP COLUMN finding_id;
