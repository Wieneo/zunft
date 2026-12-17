-- +goose Up
-- What people decided on a repository's dependencies can be taken back (D123). A remembered
-- rejection (D120) answered the same command with the same files for good, and an approved
-- command stayed approved. forgotten_at marks a rejection an engineer took back: the next such
-- request waits for a person again. Approved commands are removed from dependency_commands, whose
-- changes are announced now, so the repository's page stays current in every open browser.
ALTER TABLE dependency_requests ADD COLUMN forgotten_at timestamptz;
CREATE TRIGGER dependency_commands_notify AFTER INSERT OR UPDATE OR DELETE OR TRUNCATE ON dependency_commands
	FOR EACH STATEMENT EXECUTE FUNCTION zunft_notify_change();

-- +goose Down
DROP TRIGGER dependency_commands_notify ON dependency_commands;
ALTER TABLE dependency_requests DROP COLUMN forgotten_at;
