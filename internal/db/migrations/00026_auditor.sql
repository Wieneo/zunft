-- +goose Up

-- Findings come from agents, not fixed rules (D81). The Auditor, a read-only run per repository,
-- reads it at a commit of its default branch and reports what's wrong, with the file and line as
-- evidence; Zunft checks the evidence after the run and stores the findings.
ALTER TABLE runs DROP CONSTRAINT runs_role_check;
ALTER TABLE runs ADD CONSTRAINT runs_role_check CHECK (role IN ('qa', 'engineer', 'indexer', 'auditor'));

CREATE TABLE repo_audits (
	id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
	repo_id      uuid NOT NULL REFERENCES repos (id) ON DELETE CASCADE,
	-- The commit of the default branch it reads; for a queued one, the head when it was queued.
	commit_sha   text NOT NULL,
	run_id       uuid REFERENCES runs (id),
	status       text NOT NULL CHECK (status IN ('queued', 'running', 'done', 'failed')),
	requested_by uuid REFERENCES users (id) ON DELETE SET NULL,
	-- What the run reported, before Zunft checked it: [{category, severity, title, explanation,
	-- fix, path, line, services}], and the open findings it saw fixed: [{finding, reason}].
	reported     jsonb NOT NULL DEFAULT '[]',
	resolutions  jsonb NOT NULL DEFAULT '[]',
	-- What the run says it looked at, and what Zunft kept.
	note         text NOT NULL DEFAULT '',
	found        int NOT NULL DEFAULT 0,
	dropped      int NOT NULL DEFAULT 0,
	resolved     int NOT NULL DEFAULT 0,
	error        text NOT NULL DEFAULT '',
	created_at   timestamptz NOT NULL DEFAULT now(),
	finished_at  timestamptz
);
CREATE INDEX repo_audits_repo_idx ON repo_audits (repo_id, created_at DESC);
CREATE INDEX repo_audits_run_idx ON repo_audits (run_id);
CREATE INDEX repo_audits_queued_idx ON repo_audits (created_at) WHERE status = 'queued';

-- The run that last saw a finding, for its transcript.
ALTER TABLE findings ADD COLUMN run_id uuid REFERENCES runs (id) ON DELETE SET NULL;

-- The fixed rules are gone: their open findings are resolved.
UPDATE findings SET status = 'resolved', resolved_at = now(),
	reason = 'Its rule was removed: findings come from the Auditor now (D81).'
WHERE status IN ('new', 'acknowledged') AND detector NOT LIKE 'auditor:%';

-- +goose Down
ALTER TABLE findings DROP COLUMN run_id;
DROP TABLE repo_audits;
DELETE FROM runs WHERE role = 'auditor';
ALTER TABLE runs DROP CONSTRAINT runs_role_check;
ALTER TABLE runs ADD CONSTRAINT runs_role_check CHECK (role IN ('qa', 'engineer', 'indexer'));
