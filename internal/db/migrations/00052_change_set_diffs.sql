-- +goose Up
-- A change set's diffs are kept apart from its row, like its bundle (00008): reading change sets,
-- as every listing of tickets and cases does for each ticket, no longer loads the diffs it doesn't
-- show. One row per repository the change set changes: the ticket's own, and the others its change
-- spans (D92).
CREATE TABLE change_set_diffs (
	change_set_id uuid NOT NULL REFERENCES change_sets (id) ON DELETE CASCADE,
	repo_id       uuid NOT NULL REFERENCES repos (id),
	diff          text NOT NULL,
	PRIMARY KEY (change_set_id, repo_id)
);
INSERT INTO change_set_diffs (change_set_id, repo_id, diff)
SELECT cs.id, wi.repo_id, cs.diff FROM change_sets cs JOIN work_items wi ON wi.id = cs.work_item_id WHERE cs.diff <> '';
INSERT INTO change_set_diffs (change_set_id, repo_id, diff)
SELECT change_set_id, repo_id, diff FROM change_set_repos WHERE diff <> ''
ON CONFLICT DO NOTHING;
ALTER TABLE change_sets DROP COLUMN diff;
ALTER TABLE change_set_repos DROP COLUMN diff;

-- +goose Down
ALTER TABLE change_sets ADD COLUMN diff text NOT NULL DEFAULT '';
ALTER TABLE change_set_repos ADD COLUMN diff text NOT NULL DEFAULT '';
UPDATE change_set_repos csr SET diff = d.diff FROM change_set_diffs d
WHERE d.change_set_id = csr.change_set_id AND d.repo_id = csr.repo_id;
UPDATE change_sets cs SET diff = d.diff FROM change_set_diffs d, work_items wi
WHERE d.change_set_id = cs.id AND wi.id = cs.work_item_id AND d.repo_id = wi.repo_id;
DROP TABLE change_set_diffs;
