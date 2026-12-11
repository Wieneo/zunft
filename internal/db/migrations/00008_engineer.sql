-- +goose Up

-- What the Engineer implements: created in the UI, from Jira later (D42).
CREATE TABLE work_items (
	id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
	repo_id     uuid NOT NULL REFERENCES repos (id),
	title       text NOT NULL,
	description text NOT NULL DEFAULT '',
	base        text NOT NULL,
	created_by  uuid REFERENCES users (id),
	created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX work_items_created_idx ON work_items (created_at DESC);

-- The command the runner reruns after an Engineer run, as evidence, e.g. go test ./...
ALTER TABLE repos ADD COLUMN test_command text NOT NULL DEFAULT '';

ALTER TABLE runs DROP CONSTRAINT runs_role_check;
ALTER TABLE runs ADD CONSTRAINT runs_role_check CHECK (role IN ('qa', 'engineer'));
ALTER TABLE runs ADD COLUMN work_item_id uuid REFERENCES work_items (id);
CREATE INDEX runs_work_item_idx ON runs (work_item_id);

-- The result of an Engineer run: its summary, and the new commits as a git bundle with the
-- test output. Zunft checks the bundle before anyone sees it; pushing it is an outbox item
-- after an ack (step 5).
CREATE TABLE change_sets (
	id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
	run_id       uuid NOT NULL UNIQUE REFERENCES runs (id),
	work_item_id uuid NOT NULL REFERENCES work_items (id),
	-- pending: submitted, waiting for the runner's upload; checking; ready; rejected: a check
	-- failed; question: the agent asks instead of changing; empty: no commits; missing: the
	-- run ended without uploading.
	status       text NOT NULL CHECK (status IN ('pending', 'checking', 'ready', 'rejected', 'question', 'empty', 'missing')),
	summary      text NOT NULL,
	question     text NOT NULL DEFAULT '',
	branch       text NOT NULL DEFAULT '',
	base_sha     text NOT NULL DEFAULT '',
	head_sha     text NOT NULL DEFAULT '',
	bundle_size  integer NOT NULL DEFAULT 0,
	test_command text NOT NULL DEFAULT '',
	test_exit    integer,
	test_output  text NOT NULL DEFAULT '',
	diff         text NOT NULL DEFAULT '',
	-- [{path, added, deleted}] and [{name, ok, detail}]
	files        jsonb NOT NULL DEFAULT '[]',
	checks       jsonb NOT NULL DEFAULT '[]',
	created_at   timestamptz NOT NULL DEFAULT now(),
	uploaded_at  timestamptz,
	checked_at   timestamptz
);
CREATE INDEX change_sets_work_item_idx ON change_sets (work_item_id, created_at DESC);

-- The git bundle itself, apart, so reading change sets doesn't load it.
CREATE TABLE change_set_bundles (
	change_set_id uuid PRIMARY KEY REFERENCES change_sets (id) ON DELETE CASCADE,
	bundle        bytea NOT NULL
);

-- +goose Down
DROP TABLE change_set_bundles;
DROP TABLE change_sets;
DROP INDEX runs_work_item_idx;
ALTER TABLE runs DROP COLUMN work_item_id;
ALTER TABLE runs DROP CONSTRAINT runs_role_check;
ALTER TABLE runs ADD CONSTRAINT runs_role_check CHECK (role IN ('qa'));
ALTER TABLE repos DROP COLUMN test_command;
DROP TABLE work_items;
