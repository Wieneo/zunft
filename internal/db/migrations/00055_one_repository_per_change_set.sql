-- +goose Up
-- A task changes one repository (D112, which replaces D92): a change set has no parts in other
-- repositories any more. The parts go, and their diffs with them; change_set_diffs keeps one row
-- per change set.
DELETE FROM change_set_diffs d USING change_sets cs, work_items wi
WHERE d.change_set_id = cs.id AND wi.id = cs.work_item_id AND d.repo_id <> wi.repo_id;
ALTER TABLE change_set_diffs DROP CONSTRAINT change_set_diffs_pkey;
ALTER TABLE change_set_diffs DROP COLUMN repo_id;
ALTER TABLE change_set_diffs ADD PRIMARY KEY (change_set_id);
DROP TABLE change_set_repos;

-- +goose Down
-- The tables as they were; the parts themselves don't come back.
CREATE TABLE change_set_repos (
	change_set_id uuid NOT NULL REFERENCES change_sets (id),
	repo_id       uuid NOT NULL REFERENCES repos (id),
	branch        text NOT NULL,
	base_sha      text NOT NULL,
	head_sha      text NOT NULL,
	bundle        bytea NOT NULL,
	bundle_size   integer NOT NULL,
	files         jsonb NOT NULL DEFAULT '[]',
	checks        jsonb NOT NULL DEFAULT '[]',
	created_at    timestamptz NOT NULL DEFAULT now(),
	PRIMARY KEY (change_set_id, repo_id)
);
ALTER TABLE change_set_diffs ADD COLUMN repo_id uuid REFERENCES repos (id);
UPDATE change_set_diffs d SET repo_id = wi.repo_id FROM change_sets cs, work_items wi
WHERE cs.id = d.change_set_id AND wi.id = cs.work_item_id;
ALTER TABLE change_set_diffs ALTER COLUMN repo_id SET NOT NULL;
ALTER TABLE change_set_diffs DROP CONSTRAINT change_set_diffs_pkey;
ALTER TABLE change_set_diffs ADD PRIMARY KEY (change_set_id, repo_id);
