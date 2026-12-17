-- +goose Up

-- Whether one of Zunft's pull requests still merges into the repository's default branch, and
-- which files get in the way (D133). The conflicts sweep looks at each open pull request of a
-- task, once for its head commit against the default branch's head, and records what `git
-- merge-tree` says: clean, or conflicting with the files both sides changed in the same place.
-- A branch that conflicts starts the Engineer run that rebases it onto the default branch: the
-- record's run, like the run of a failed check (D97). The fix is only ever started and stopped
-- here; the change set it makes goes through the checks and the ack like any other.
CREATE TABLE pull_request_conflicts (
	id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
	pull_request_id uuid NOT NULL REFERENCES pull_requests (id) ON DELETE CASCADE,
	head_sha        text NOT NULL,
	-- The default branch's head the merge was tried against.
	base_sha        text NOT NULL,
	-- true: the head doesn't merge into the base; files names what's in the way.
	conflicts       boolean NOT NULL DEFAULT false,
	-- The conflicting files, e.g. ["internal/handler.go"].
	files           jsonb NOT NULL DEFAULT '[]',
	-- The Engineer's rebase of the branch (a conflict fix).
	run_id          uuid REFERENCES runs (id),
	-- Why no fix started, e.g. someone else pushed to the branch.
	note            text NOT NULL DEFAULT '',
	created_at      timestamptz NOT NULL DEFAULT now(),
	updated_at      timestamptz NOT NULL DEFAULT now(),
	UNIQUE (pull_request_id, head_sha)
);
CREATE UNIQUE INDEX pull_request_conflicts_run_idx ON pull_request_conflicts (run_id) WHERE run_id IS NOT NULL;
CREATE TRIGGER pull_request_conflicts_notify AFTER INSERT OR UPDATE OR DELETE OR TRUNCATE ON pull_request_conflicts
	FOR EACH STATEMENT EXECUTE FUNCTION zunft_notify_change();

-- +goose Down
DROP TABLE pull_request_conflicts;
