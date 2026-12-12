-- +goose Up
-- A finding's case ends only once the Auditor sees the finding gone (D104): when everything in the
-- case is done, a narrow Auditor run checks the one finding at the default branch's newest commit.
CREATE TABLE finding_checks (
	id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
	case_id     uuid NOT NULL REFERENCES cases (id),
	finding_id  uuid NOT NULL REFERENCES findings (id),
	status      text NOT NULL CHECK (status IN ('checking', 'resolved', 'holds', 'failed')),
	reason      text NOT NULL DEFAULT '',
	path        text NOT NULL DEFAULT '',
	line        integer NOT NULL DEFAULT 0,
	quote       text NOT NULL DEFAULT '',
	created_by  uuid REFERENCES users (id),
	created_at  timestamptz NOT NULL DEFAULT now(),
	finished_at timestamptz
);
CREATE INDEX finding_checks_case_idx ON finding_checks (case_id, created_at DESC);
CREATE TRIGGER finding_checks_notify AFTER INSERT OR UPDATE OR DELETE OR TRUNCATE ON finding_checks
	FOR EACH STATEMENT EXECUTE FUNCTION zunft_notify_change();

ALTER TABLE runs ADD COLUMN finding_check_id uuid REFERENCES finding_checks (id);

-- +goose Down
UPDATE runs SET finding_check_id = NULL;
ALTER TABLE runs DROP COLUMN finding_check_id;
DROP TABLE finding_checks;
