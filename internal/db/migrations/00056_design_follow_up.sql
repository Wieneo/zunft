-- +goose Up
-- A design that plans what a ticket needs in another repository (D112) knows the ticket it
-- came from: such a follow-up holds one ticket, in its own repository.
ALTER TABLE designs ADD COLUMN follow_up_of uuid REFERENCES work_items (id);

-- +goose Down
ALTER TABLE designs DROP COLUMN follow_up_of;
