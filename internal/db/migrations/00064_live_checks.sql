-- +goose Up
-- What CI says about a commit changes: a check is run again and passes, a slower one fails later.
-- Zunft now looks at the checks of a task's open pull request again and again and keeps what it
-- knows of the head commit up to date, instead of writing it once (D127). pending: nothing
-- failed, and some commit statuses haven't reported; failures then says what failed before the
-- checks were run again, as it does for passed.
ALTER TABLE pull_request_checks DROP CONSTRAINT pull_request_checks_status_check;
ALTER TABLE pull_request_checks ADD CONSTRAINT pull_request_checks_status_check CHECK (status IN ('passed', 'failed', 'pending'));
ALTER TABLE pull_request_checks ADD COLUMN updated_at timestamptz NOT NULL DEFAULT now();
UPDATE pull_request_checks SET updated_at = created_at;

-- When Zunft last looked at a pull request's checks, and since when they are as they are: the
-- longer a commit has been quiet, the less often Zunft looks. Not on pull_requests, whose
-- changes are announced to open browsers.
CREATE TABLE pull_request_check_looks (
	pull_request_id uuid PRIMARY KEY REFERENCES pull_requests (id) ON DELETE CASCADE,
	head_sha        text NOT NULL,
	looked_at       timestamptz NOT NULL DEFAULT now(),
	changed_at      timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE pull_request_check_looks;
ALTER TABLE pull_request_checks DROP COLUMN updated_at;
DELETE FROM pull_request_checks WHERE status = 'pending';
ALTER TABLE pull_request_checks DROP CONSTRAINT pull_request_checks_status_check;
ALTER TABLE pull_request_checks ADD CONSTRAINT pull_request_checks_status_check CHECK (status IN ('passed', 'failed'));
