-- +goose Up
-- The test command is gone (D83): CI in GitHub and GitLab checks the pushed branch, and the
-- Engineer runs the tests it finds while it works. Change sets keep the results runs recorded
-- before.
ALTER TABLE repos DROP COLUMN test_command;

-- +goose Down
ALTER TABLE repos ADD COLUMN test_command text NOT NULL DEFAULT '';
