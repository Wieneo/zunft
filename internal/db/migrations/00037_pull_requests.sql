-- +goose Up

-- Pull requests on GitHub that Zunft knows (step 5b): for now the draft pull requests the outbox
-- opens for a ticket's change after an ack. The App reads and writes them; runs never do.
CREATE TABLE pull_requests (
	id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
	repo_id      uuid NOT NULL REFERENCES repos (id),
	number       integer NOT NULL,
	url          text NOT NULL,
	title        text NOT NULL,
	head_branch  text NOT NULL,
	base_branch  text NOT NULL,
	-- The head's commit as Zunft last saw it.
	head_sha     text NOT NULL DEFAULT '',
	state        text NOT NULL CHECK (state IN ('open', 'closed', 'merged')),
	draft        boolean NOT NULL DEFAULT false,
	-- The GitHub user who opened it: the App's bot for Zunft's own.
	author       text NOT NULL DEFAULT '',
	-- Zunft's own: the ticket whose change it carries.
	work_item_id uuid REFERENCES work_items (id),
	created_at   timestamptz NOT NULL DEFAULT now(),
	updated_at   timestamptz NOT NULL DEFAULT now(),
	UNIQUE (repo_id, number)
);
CREATE INDEX pull_requests_work_item_idx ON pull_requests (work_item_id, updated_at DESC) WHERE work_item_id IS NOT NULL;
CREATE TRIGGER pull_requests_notify AFTER INSERT OR UPDATE OR DELETE OR TRUNCATE ON pull_requests
	FOR EACH STATEMENT EXECUTE FUNCTION zunft_notify_change();

-- +goose Down
DROP TABLE pull_requests;
