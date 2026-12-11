-- +goose Up

-- Internal names engineers add by hand. Zunft refuses any outbound query or address that
-- contains one, together with the names it knows itself (repositories, people, email domains).
CREATE TABLE blocklist_terms (
	id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
	term       text NOT NULL CHECK (length(term) BETWEEN 2 AND 200),
	created_by uuid REFERENCES users (id),
	created_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX blocklist_terms_term_idx ON blocklist_terms (lower(term));

-- Web tool calls a run made, against its budget (D66).
ALTER TABLE runs ADD COLUMN web_requests integer NOT NULL DEFAULT 0;

-- The addresses a run may fetch without building them itself: its search results, the
-- addresses in its repository and briefing, and same-host links on pages it fetched.
CREATE TABLE run_web_urls (
	run_id uuid NOT NULL REFERENCES runs (id) ON DELETE CASCADE,
	url    text NOT NULL,
	source text NOT NULL CHECK (source IN ('search', 'repo', 'briefing', 'page')),
	PRIMARY KEY (run_id, url)
);

-- +goose Down
DROP TABLE run_web_urls;
ALTER TABLE runs DROP COLUMN web_requests;
DROP TABLE blocklist_terms;
