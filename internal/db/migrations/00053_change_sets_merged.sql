-- +goose Up
-- A change pushed as a branch, without a pull request, isn't on the default branch until someone
-- merges it. The worker notes here when it sees the pushed commit on the default branch after a
-- fetch, or a person says it was merged (D111); until then the change's task waits for the merge.
ALTER TABLE change_sets ADD COLUMN merged_at timestamptz;

-- +goose Down
ALTER TABLE change_sets DROP COLUMN merged_at;
