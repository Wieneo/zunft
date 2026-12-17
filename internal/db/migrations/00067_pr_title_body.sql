-- +goose Up

-- What a person opens the pull request with (D124): the title and description the Engineer
-- drafted from the repository's pull request template. Empty where the run drafted none; the
-- outbox then fills the template itself (the task, what the Engineer did, its tests).
ALTER TABLE change_sets ADD COLUMN pr_title text NOT NULL DEFAULT '';
ALTER TABLE change_sets ADD COLUMN pr_body text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE change_sets DROP COLUMN pr_body;
ALTER TABLE change_sets DROP COLUMN pr_title;
