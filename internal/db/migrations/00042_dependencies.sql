-- +goose Up

-- Dependencies for runs, on request (D99). Runs have no internet. An agent asks for a command to
-- run with the dependency files it names (go mod download with go.mod and go.sum, npm ci with
-- package.json and package-lock.json); the worker runs it in a fetch sandbox that reaches the
-- internet but holds none of the code, and the runner unpacks what the command wrote into the
-- run. A request goes through on its own when a person approved its command for the repository
-- before and its files are the run's base commit's, or contents a person approved; otherwise a
-- person decides in the Inbox, whenever they get to it, and an Engineer task waiting for the
-- decision goes on in a new run.
CREATE TABLE dependency_requests (
	id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
	run_id           uuid NOT NULL REFERENCES runs (id),
	repo_id          uuid NOT NULL REFERENCES repos (id),
	command          text NOT NULL,
	paths            text[] NOT NULL,
	reason           text NOT NULL DEFAULT '',
	-- Repeated by the runner before the agent started: never waits for a person.
	replay           boolean NOT NULL DEFAULT false,
	-- files: waiting for the runner to upload the files; checking: the worker compares them with
	-- the base commit; waiting: for a person; approved: the fetch is queued; fetching; ready: the
	-- result waits on the worker that keeps it; delivered: the run unpacked it; failed; rejected;
	-- skipped: a repeat that would need a person; cancelled: the run ended before the files came.
	status           text NOT NULL DEFAULT 'files' CHECK (status IN ('files', 'checking', 'waiting', 'approved',
	                   'fetching', 'ready', 'delivered', 'failed', 'rejected', 'skipped', 'cancelled')),
	-- [{path, content}] as the runner read them, and [{path, change, diff}] against the base.
	files            jsonb NOT NULL DEFAULT '[]',
	changes          jsonb NOT NULL DEFAULT '[]',
	base_sha         text NOT NULL DEFAULT '',
	-- What is asked for (repository, command, files), and the name of its result in the workers'
	-- caches (that, and the runner image the command ran in).
	content_key      text NOT NULL DEFAULT '',
	cache_key        text NOT NULL DEFAULT '',
	-- Went through without a person; only these are unpacked into the run that asked.
	automatic        boolean NOT NULL DEFAULT false,
	decided_by       uuid REFERENCES users (id),
	decided_at       timestamptz,
	decision_reason  text NOT NULL DEFAULT '',
	fetch_token_hash bytea UNIQUE,
	fetch_started_at timestamptz,
	-- The worker that keeps the result, and its address as sandboxes reach it.
	holder           text NOT NULL DEFAULT '',
	holder_url       text NOT NULL DEFAULT '',
	result_bytes     bigint NOT NULL DEFAULT 0,
	exit_code        integer,
	output           text NOT NULL DEFAULT '',
	error            text NOT NULL DEFAULT '',
	created_at       timestamptz NOT NULL DEFAULT now(),
	updated_at       timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX dependency_requests_run_idx ON dependency_requests (run_id, created_at);
CREATE INDEX dependency_requests_repo_idx ON dependency_requests (repo_id, created_at DESC);
CREATE INDEX dependency_requests_waiting_idx ON dependency_requests (created_at) WHERE status = 'waiting';
CREATE INDEX dependency_requests_content_idx ON dependency_requests (repo_id, content_key);
CREATE INDEX dependency_requests_cache_idx ON dependency_requests (cache_key, holder);
CREATE TRIGGER dependency_requests_notify AFTER INSERT OR UPDATE OR DELETE OR TRUNCATE ON dependency_requests
	FOR EACH STATEMENT EXECUTE FUNCTION zunft_notify_change();

-- Commands a person approved for a repository: asked for again with the base commit's files,
-- they need no one.
CREATE TABLE dependency_commands (
	repo_id     uuid NOT NULL REFERENCES repos (id) ON DELETE CASCADE,
	command     text NOT NULL,
	approved_by uuid REFERENCES users (id),
	approved_at timestamptz NOT NULL DEFAULT now(),
	PRIMARY KEY (repo_id, command)
);

-- An Engineer run whose dependencies wait for a person ends with its change paused; once they
-- decided, a new run continues it from there.
ALTER TABLE change_sets DROP CONSTRAINT change_sets_status_check;
ALTER TABLE change_sets ADD CONSTRAINT change_sets_status_check
	CHECK (status IN ('pending', 'checking', 'ready', 'rejected', 'question', 'empty', 'missing', 'paused', 'continued'));
ALTER TABLE runs ADD COLUMN continues_run_id uuid REFERENCES runs (id);

-- The module proxy is gone: D99 supersedes D65.
ALTER TABLE runs DROP COLUMN go_modules;

-- +goose Down
ALTER TABLE runs ADD COLUMN go_modules text[] NOT NULL DEFAULT '{}';
ALTER TABLE runs DROP COLUMN continues_run_id;
UPDATE change_sets SET status = 'missing' WHERE status IN ('paused', 'continued');
ALTER TABLE change_sets DROP CONSTRAINT change_sets_status_check;
ALTER TABLE change_sets ADD CONSTRAINT change_sets_status_check
	CHECK (status IN ('pending', 'checking', 'ready', 'rejected', 'question', 'empty', 'missing'));
DROP TABLE dependency_commands;
DROP TABLE dependency_requests;
