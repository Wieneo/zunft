-- +goose Up

-- Jira projects Zunft reads issues from (D77, step 9d): a project on our Jira Data Center, with
-- the service account's personal access token, encrypted with ZUNFT_SECRET_KEY. The worker polls
-- each project every 5 minutes for issues updated since, and lists all of them once a day to
-- notice deleted and moved ones.
CREATE TABLE jira_projects (
	id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
	-- The server, as people know it: https://jira.example.com.
	url           text NOT NULL,
	project_key   text NOT NULL,
	-- From Jira: the project's name and components, kept for the internal names.
	name          text NOT NULL DEFAULT '',
	components    text[] NOT NULL DEFAULT '{}',
	token         bytea NOT NULL,
	token_hint    text NOT NULL DEFAULT '',
	-- Issues finished since then are read for knowledge worth keeping (memory proposals);
	-- NULL: none.
	learn_from    timestamptz,
	-- Jira's id of the Epic Link field, which differs between servers; '' if it has none.
	epic_field    text NOT NULL DEFAULT '',
	-- The newest update seen: the next poll asks for issues updated since.
	cursor        timestamptz,
	synced_at     timestamptz,
	reconciled_at timestamptz,
	sync_error    text NOT NULL DEFAULT '',
	created_by    uuid REFERENCES users (id),
	created_at    timestamptz NOT NULL DEFAULT now(),
	UNIQUE (url, project_key)
);

-- The issues as Jira has them: derived state, replaced on every update.
CREATE TABLE jira_issues (
	id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
	project_id      uuid NOT NULL REFERENCES jira_projects (id) ON DELETE CASCADE,
	-- Jira's id: stable when an issue moves to another project and gets a new key.
	jira_id         text NOT NULL,
	key             text NOT NULL,
	type            text NOT NULL DEFAULT '',
	status          text NOT NULL DEFAULT '',
	-- Jira's status category: new, indeterminate (in progress) or done.
	status_category text NOT NULL DEFAULT '',
	resolution      text NOT NULL DEFAULT '',
	priority        text NOT NULL DEFAULT '',
	summary         text NOT NULL DEFAULT '',
	description     text NOT NULL DEFAULT '',
	labels          text[] NOT NULL DEFAULT '{}',
	components      text[] NOT NULL DEFAULT '{}',
	epic_key        text NOT NULL DEFAULT '',
	parent_key      text NOT NULL DEFAULT '',
	assignee        text NOT NULL DEFAULT '',
	reporter        text NOT NULL DEFAULT '',
	-- [{"type": "blocks", "direction": "outward", "key": "PAY-12", "summary": "…", "status": "…"}]
	links           jsonb NOT NULL DEFAULT '[]',
	-- [{"author": "…", "created": "…", "body": "…"}], the newest last
	comments        jsonb NOT NULL DEFAULT '[]',
	comments_text   text NOT NULL DEFAULT '',
	created_at      timestamptz NOT NULL,
	updated_at      timestamptz NOT NULL,
	resolved_at     timestamptz,
	synced_at       timestamptz NOT NULL DEFAULT now(),
	-- The knowledge pass: when it read the finished issue, and why it couldn't.
	learned_at      timestamptz,
	learn_error     text NOT NULL DEFAULT '',
	search          tsvector GENERATED ALWAYS AS (
		setweight(to_tsvector('english', key || ' ' || summary), 'A') ||
		setweight(to_tsvector('english', description), 'B') ||
		setweight(to_tsvector('english', comments_text), 'C')
	) STORED,
	UNIQUE (project_id, jira_id)
);
CREATE INDEX jira_issues_key_idx ON jira_issues (key);
CREATE INDEX jira_issues_search_idx ON jira_issues USING gin (search);
CREATE INDEX jira_issues_learn_idx ON jira_issues (resolved_at) WHERE status_category = 'done' AND learned_at IS NULL;

-- +goose Down
DROP TABLE jira_issues;
DROP TABLE jira_projects;
