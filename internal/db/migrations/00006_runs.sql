-- +goose Up

-- Repositories agents work on. The remote is where the git proxy fetches from: an https URL,
-- or in development a local path. Runs never see it, nor any credential for it.
CREATE TABLE repos (
	id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
	name           text NOT NULL UNIQUE CHECK (name ~ '^[A-Za-z0-9._-]+(/[A-Za-z0-9._-]+)?$'),
	remote         text NOT NULL,
	default_branch text NOT NULL DEFAULT 'main',
	created_by     uuid REFERENCES users (id),
	created_at     timestamptz NOT NULL DEFAULT now()
);

-- A change to review: from a GitHub pull request later, or created in the UI.
CREATE TABLE review_requests (
	id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
	repo_id     uuid NOT NULL REFERENCES repos (id),
	title       text NOT NULL,
	description text NOT NULL DEFAULT '',
	base        text NOT NULL,
	head        text NOT NULL,
	created_by  uuid REFERENCES users (id),
	created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX review_requests_created_idx ON review_requests (created_at DESC);

-- One agent run. Its token (stored as a hash) is created when the run starts, works only
-- while the run is active, and only on the internal port: for the model proxy, the git proxy,
-- the runner API and MCP.
CREATE TABLE runs (
	id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
	role              text NOT NULL CHECK (role IN ('qa')),
	status            text NOT NULL CHECK (status IN ('queued', 'running', 'succeeded', 'failed', 'cancelled', 'timed_out')),
	repo_id           uuid NOT NULL REFERENCES repos (id),
	review_request_id uuid REFERENCES review_requests (id),
	token_hash        bytea UNIQUE,
	token_budget      integer NOT NULL,
	tokens_used       integer NOT NULL DEFAULT 0,
	backend           text NOT NULL,
	harness           text NOT NULL,
	created_by        uuid REFERENCES users (id),
	created_at        timestamptz NOT NULL DEFAULT now(),
	started_at        timestamptz,
	submitted_at      timestamptz,
	finished_at       timestamptz,
	deadline          timestamptz NOT NULL,
	error             text NOT NULL DEFAULT ''
);
CREATE INDEX runs_created_idx ON runs (created_at DESC);
CREATE INDEX runs_review_request_idx ON runs (review_request_id);

-- A run's transcript: what the model got and answered, the tools it called, the runner's
-- notes. Kept 90 days (D25).
CREATE TABLE run_events (
	id     bigserial PRIMARY KEY,
	run_id uuid NOT NULL REFERENCES runs (id) ON DELETE CASCADE,
	at     timestamptz NOT NULL DEFAULT now(),
	-- input: new messages to the model; output: its answer; tool: a call to Zunft's MCP
	-- tools; note: the runner or Zunft about the run.
	kind   text NOT NULL CHECK (kind IN ('input', 'output', 'tool', 'note')),
	data   jsonb NOT NULL
);
CREATE INDEX run_events_run_idx ON run_events (run_id, id);

-- The result of a QA run: a drafted review. Posting it (to GitHub) is an outbox item, later.
CREATE TABLE reviews (
	id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
	run_id            uuid NOT NULL UNIQUE REFERENCES runs (id),
	review_request_id uuid NOT NULL REFERENCES review_requests (id),
	verdict           text NOT NULL CHECK (verdict IN ('approve', 'comment', 'request_changes')),
	summary           text NOT NULL,
	comments          jsonb NOT NULL DEFAULT '[]',
	missing_tests     jsonb NOT NULL DEFAULT '[]',
	created_at        timestamptz NOT NULL DEFAULT now()
);

-- Model calls of a run count against its budget.
ALTER TABLE llm_calls ADD COLUMN run_id uuid;
CREATE INDEX llm_calls_run_idx ON llm_calls (run_id) WHERE run_id IS NOT NULL;

-- +goose Down
ALTER TABLE llm_calls DROP COLUMN run_id;
DROP TABLE reviews;
DROP TABLE run_events;
DROP TABLE runs;
DROP TABLE review_requests;
DROP TABLE repos;
