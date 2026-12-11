-- +goose Up

-- An engineer's choice of an internal name's kind (D79): distinctive (refused in any spelling) or
-- ordinary words (refused as code writes it; as plain words the judge decides). Without a row,
-- Zunft decides from its word lists. Keyed by the name as the check normalises it.
CREATE TABLE name_kinds (
	name       text PRIMARY KEY,
	ordinary   boolean NOT NULL,
	set_by     uuid REFERENCES users (id),
	set_at     timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE name_kinds;
