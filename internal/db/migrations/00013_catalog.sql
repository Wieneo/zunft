-- +goose Up

-- The service catalog (context-layer.md): our services, and how each shows up in every system.
CREATE TABLE services (
	id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
	name        text NOT NULL UNIQUE CHECK (name ~ '^[a-z0-9][a-z0-9-]*$'),
	team        text NOT NULL DEFAULT '',
	tier        integer CHECK (tier BETWEEN 1 AND 3),
	description text NOT NULL DEFAULT '',
	created_at  timestamptz NOT NULL DEFAULT now(),
	updated_at  timestamptz NOT NULL DEFAULT now()
);

-- One fact about a service, and where it came from. Facts found by fixed rules are used at
-- once; guesses wait for an engineer. An engineer's facts and rejections are never overwritten.
CREATE TABLE service_facts (
	id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
	service_id  uuid NOT NULL REFERENCES services (id) ON DELETE CASCADE,
	kind        text NOT NULL CHECK (kind IN ('repo', 'workload', 'image', 'chart', 'program', 'owner', 'depends_on', 'alert_rule')),
	value       text NOT NULL,
	-- rule: found by a fixed rule; guess: inferred; human: entered by an engineer.
	origin      text NOT NULL CHECK (origin IN ('rule', 'guess', 'human')),
	-- active: used; unconfirmed: a guess waiting for an engineer; rejected: an engineer said no.
	status      text NOT NULL CHECK (status IN ('active', 'unconfirmed', 'rejected')),
	-- Where discovery saw it: the repository, the file and the commit.
	repo_id     uuid REFERENCES repos (id) ON DELETE CASCADE,
	path        text NOT NULL DEFAULT '',
	commit_sha  text NOT NULL DEFAULT '',
	rule        text NOT NULL DEFAULT '',
	decided_by  uuid REFERENCES users (id),
	created_at  timestamptz NOT NULL DEFAULT now(),
	seen_at     timestamptz NOT NULL DEFAULT now(),
	UNIQUE (service_id, kind, value)
);
CREATE INDEX service_facts_status_idx ON service_facts (status) WHERE status = 'unconfirmed';
CREATE INDEX service_facts_repo_idx ON service_facts (repo_id);

-- +goose Down
DROP TABLE service_facts;
DROP TABLE services;
