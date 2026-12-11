-- +goose Up

-- What the sweeps flag (context-layer.md). A fixed rule (a detector) decides that something is
-- off; the fingerprint makes the same issue update its finding instead of creating another.
CREATE TABLE findings (
	id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
	detector    text NOT NULL,
	fingerprint text NOT NULL UNIQUE,
	domain      text NOT NULL CHECK (domain IN ('delivery', 'code', 'operations', 'architecture')),
	severity    text NOT NULL CHECK (severity IN ('low', 'medium', 'high')),
	title       text NOT NULL,
	explanation text NOT NULL,
	fix         text NOT NULL DEFAULT '',
	services    text[] NOT NULL DEFAULT '{}',
	-- The repository a per-repository detector found it in; none for detectors over the catalog.
	repo_id     uuid REFERENCES repos (id) ON DELETE CASCADE,
	-- [{label, repo, path, commit}]
	evidence    jsonb NOT NULL DEFAULT '[]',
	-- new -> acknowledged -> resolved, or dismissed with a reason. A detector that stops seeing
	-- the issue resolves it; a resolved finding that comes back opens again.
	status      text NOT NULL DEFAULT 'new' CHECK (status IN ('new', 'acknowledged', 'resolved', 'dismissed')),
	reason      text NOT NULL DEFAULT '',
	decided_by  uuid REFERENCES users (id),
	first_seen  timestamptz NOT NULL DEFAULT now(),
	last_seen   timestamptz NOT NULL DEFAULT now(),
	resolved_at timestamptz
);
CREATE INDEX findings_status_idx ON findings (status, last_seen DESC);
CREATE INDEX findings_repo_idx ON findings (repo_id);

-- +goose Down
DROP TABLE findings;
