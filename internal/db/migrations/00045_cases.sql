-- +goose Up

-- Cases (D101): a piece of work from its trigger to done, across agents and repositories. Every
-- ticket (work item) and every review request belongs to one; a case has one ticket per repository
-- where they ship on their own, or one ticket across several. Which stage a case is at and what it
-- waits for, Zunft works out from its tickets, reviews and the decisions they wait for: nothing of
-- that is stored twice.
CREATE TABLE cases (
	id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
	-- task: a person's (or later Jira's) request; finding: made from a finding; review: of a person's
	-- pull request.
	kind         text NOT NULL CHECK (kind IN ('task', 'finding', 'review')),
	title        text NOT NULL,
	finding_id   uuid REFERENCES findings (id),
	-- open; done: everything in it shipped or posted; closed: a person closed it.
	status       text NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'done', 'closed')),
	created_by   uuid REFERENCES users (id),
	created_at   timestamptz NOT NULL DEFAULT now(),
	ended_at     timestamptz,
	closed_by    uuid REFERENCES users (id),
	close_reason text NOT NULL DEFAULT ''
);
CREATE INDEX cases_status_idx ON cases (status, created_at DESC);
CREATE INDEX cases_finding_idx ON cases (finding_id) WHERE finding_id IS NOT NULL;
CREATE TRIGGER cases_notify AFTER INSERT OR UPDATE OR DELETE OR TRUNCATE ON cases
	FOR EACH STATEMENT EXECUTE FUNCTION zunft_notify_change();

ALTER TABLE work_items ADD COLUMN case_id uuid REFERENCES cases (id);
ALTER TABLE review_requests ADD COLUMN case_id uuid REFERENCES cases (id);
-- Each existing ticket and review request becomes a case of its own, with the same ID.
INSERT INTO cases (id, kind, title, finding_id, created_by, created_at)
SELECT id, CASE WHEN finding_id IS NULL THEN 'task' ELSE 'finding' END, title, finding_id, created_by, created_at FROM work_items;
UPDATE work_items SET case_id = id;
INSERT INTO cases (id, kind, title, created_by, created_at)
SELECT id, 'review', title, created_by, created_at FROM review_requests;
UPDATE review_requests SET case_id = id;
ALTER TABLE work_items ALTER COLUMN case_id SET NOT NULL;
ALTER TABLE review_requests ALTER COLUMN case_id SET NOT NULL;
CREATE INDEX work_items_case_idx ON work_items (case_id);
CREATE INDEX review_requests_case_idx ON review_requests (case_id);

-- +goose Down
DROP INDEX review_requests_case_idx;
DROP INDEX work_items_case_idx;
ALTER TABLE review_requests DROP COLUMN case_id;
ALTER TABLE work_items DROP COLUMN case_id;
DROP TABLE cases;
