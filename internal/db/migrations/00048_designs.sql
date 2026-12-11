-- +goose Up
-- The Architect in plan mode (D103): for a case, it proposes a design (options, a recommendation,
-- risks, tickets), each claim about the code with a file, line and quote Zunft checks. An engineer
-- approves an option, and the tickets start; or asks for changes, and a new run revises it.
CREATE TABLE designs (
	id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
	case_id    uuid NOT NULL REFERENCES cases (id),
	repo_id    uuid NOT NULL REFERENCES repos (id),
	title      text NOT NULL,
	ask        text NOT NULL DEFAULT '',
	finding_id uuid REFERENCES findings (id),
	status     text NOT NULL CHECK (status IN ('drafting', 'proposed', 'approved', 'failed')),
	created_by uuid REFERENCES users (id),
	created_at timestamptz NOT NULL DEFAULT now(),
	decided_by uuid REFERENCES users (id),
	decided_at timestamptz,
	chosen     integer
);
CREATE INDEX designs_case_idx ON designs (case_id);

-- Each run's proposal. feedback is what an engineer asked to change in this version.
CREATE TABLE design_versions (
	id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
	design_id   uuid NOT NULL REFERENCES designs (id),
	run_id      uuid NOT NULL UNIQUE REFERENCES runs (id),
	version     integer NOT NULL,
	summary     text NOT NULL,
	options     jsonb NOT NULL,
	recommended integer NOT NULL,
	risks       jsonb NOT NULL,
	tickets     jsonb NOT NULL,
	checked     boolean NOT NULL DEFAULT false,
	created_at  timestamptz NOT NULL DEFAULT now(),
	feedback    text NOT NULL DEFAULT '',
	feedback_by uuid REFERENCES users (id),
	feedback_at timestamptz,
	UNIQUE (design_id, version)
);

ALTER TABLE runs ADD COLUMN design_id uuid REFERENCES designs (id);
CREATE INDEX runs_design_idx ON runs (design_id) WHERE design_id IS NOT NULL;
ALTER TABLE runs DROP CONSTRAINT runs_role_check;
ALTER TABLE runs ADD CONSTRAINT runs_role_check CHECK (role IN ('qa', 'engineer', 'indexer', 'auditor', 'compactor', 'architect'));

CREATE TRIGGER designs_notify AFTER INSERT OR UPDATE OR DELETE OR TRUNCATE ON designs
	FOR EACH STATEMENT EXECUTE FUNCTION zunft_notify_change();

-- +goose Down
DROP TRIGGER designs_notify ON designs;
DELETE FROM runs WHERE role = 'architect';
ALTER TABLE runs DROP CONSTRAINT runs_role_check;
ALTER TABLE runs ADD CONSTRAINT runs_role_check CHECK (role IN ('qa', 'engineer', 'indexer', 'auditor', 'compactor'));
ALTER TABLE runs DROP COLUMN design_id;
DROP TABLE design_versions;
DROP TABLE designs;
