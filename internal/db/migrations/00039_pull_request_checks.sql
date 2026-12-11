-- +goose Up

-- What CI said about one of Zunft's pull requests at a commit (step 5b): passed, or failed with
-- the failing checks and the end of their logs. When they failed on the commit Zunft pushed, the
-- Engineer tries a follow-up fix: its run.
CREATE TABLE pull_request_checks (
	id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
	pull_request_id uuid NOT NULL REFERENCES pull_requests (id) ON DELETE CASCADE,
	head_sha        text NOT NULL,
	status          text NOT NULL CHECK (status IN ('passed', 'failed')),
	-- [{name, conclusion, url, summary, log}]
	failures        jsonb NOT NULL DEFAULT '[]',
	run_id          uuid REFERENCES runs (id),
	-- Why no follow-up fix started, e.g. someone else pushed to the branch.
	note            text NOT NULL DEFAULT '',
	created_at      timestamptz NOT NULL DEFAULT now(),
	UNIQUE (pull_request_id, head_sha)
);
CREATE UNIQUE INDEX pull_request_checks_run_idx ON pull_request_checks (run_id) WHERE run_id IS NOT NULL;
CREATE TRIGGER pull_request_checks_notify AFTER INSERT OR UPDATE OR DELETE OR TRUNCATE ON pull_request_checks
	FOR EACH STATEMENT EXECUTE FUNCTION zunft_notify_change();

-- +goose Down
DROP TABLE pull_request_checks;
