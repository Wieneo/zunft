-- +goose Up

-- The Compactor (D90): runs that check open findings against the repositories related to theirs,
-- which they may read whole.
ALTER TABLE runs DROP CONSTRAINT runs_role_check;
ALTER TABLE runs ADD CONSTRAINT runs_role_check CHECK (role IN ('qa', 'engineer', 'indexer', 'auditor', 'compactor'));

-- Other repositories a run may fetch through the git proxy besides its own, fixed when it starts.
CREATE TABLE run_repos (
	run_id   uuid NOT NULL REFERENCES runs (id) ON DELETE CASCADE,
	repo_id  uuid NOT NULL REFERENCES repos (id) ON DELETE CASCADE,
	-- How it's related to the run's repository, for the briefing: "deploys this repository".
	relation text NOT NULL,
	PRIMARY KEY (run_id, repo_id)
);

-- One check of a repository's open findings against its neighbours. context_key names the
-- neighbourhood it was made in (the neighbours, their commits and the links): a finding is checked
-- again only when it changes.
CREATE TABLE compactions (
	id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
	repo_id      uuid NOT NULL REFERENCES repos (id) ON DELETE CASCADE,
	run_id       uuid REFERENCES runs (id) ON DELETE SET NULL,
	status       text NOT NULL CHECK (status IN ('queued', 'running', 'done', 'failed')),
	commit_sha   text NOT NULL DEFAULT '',
	context_key  text NOT NULL DEFAULT '',
	findings     uuid[] NOT NULL DEFAULT '{}',
	-- What the run judged, checked once it ended.
	reported     jsonb NOT NULL DEFAULT '[]',
	note         text NOT NULL DEFAULT '',
	error        text NOT NULL DEFAULT '',
	requested_by uuid REFERENCES users (id),
	created_at   timestamptz NOT NULL DEFAULT now(),
	finished_at  timestamptz
);
CREATE INDEX compactions_repo_idx ON compactions (repo_id, created_at DESC);
CREATE UNIQUE INDEX compactions_run_idx ON compactions (run_id);

-- The Compactor's judgement of a finding: it holds, it's handled in a related repository (with
-- the file and line, checked by Zunft), or it couldn't tell. "Handled elsewhere" waits for an
-- engineer: accepted dismisses the finding, kept says it holds.
CREATE TABLE finding_judgements (
	id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
	finding_id    uuid NOT NULL REFERENCES findings (id) ON DELETE CASCADE,
	compaction_id uuid REFERENCES compactions (id) ON DELETE SET NULL,
	verdict       text NOT NULL CHECK (verdict IN ('holds', 'elsewhere', 'unsure')),
	reason        text NOT NULL,
	evidence      jsonb,
	context_key   text NOT NULL,
	status        text NOT NULL CHECK (status IN ('pending', 'accepted', 'kept', 'noted')),
	decided_by    uuid REFERENCES users (id),
	decided_at    timestamptz,
	created_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX finding_judgements_finding_idx ON finding_judgements (finding_id, created_at DESC);
CREATE INDEX finding_judgements_pending_idx ON finding_judgements (status) WHERE status = 'pending';

CREATE TRIGGER compactions_notify AFTER INSERT OR UPDATE OR DELETE OR TRUNCATE ON compactions
	FOR EACH STATEMENT EXECUTE FUNCTION zunft_notify_change();
CREATE TRIGGER finding_judgements_notify AFTER INSERT OR UPDATE OR DELETE OR TRUNCATE ON finding_judgements
	FOR EACH STATEMENT EXECUTE FUNCTION zunft_notify_change();

-- +goose Down
DROP TABLE finding_judgements;
DROP TABLE compactions;
DROP TABLE run_repos;
DELETE FROM runs WHERE role = 'compactor';
ALTER TABLE runs DROP CONSTRAINT runs_role_check;
ALTER TABLE runs ADD CONSTRAINT runs_role_check CHECK (role IN ('qa', 'engineer', 'indexer', 'auditor'));
