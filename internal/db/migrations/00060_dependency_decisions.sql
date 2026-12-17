-- +goose Up
-- One decision settles more than one dependency request (D120). Agents word the command that
-- installs the same dependencies each in their own way, so a repository collected a request to
-- decide per run and per wording. A request is now also settled by another one: replaced, when
-- an approved command covers its files, which replaced_by names. decided_by says whether a
-- person's approval did that (the run's task then continues, as after any decision) or the
-- run's own later request with an approved command (nothing waited for it).
ALTER TABLE dependency_requests ADD COLUMN replaced_by uuid REFERENCES dependency_requests (id);
CREATE INDEX dependency_requests_replaced_idx ON dependency_requests (replaced_by) WHERE replaced_by IS NOT NULL;
ALTER TABLE dependency_requests DROP CONSTRAINT dependency_requests_status_check;
ALTER TABLE dependency_requests ADD CONSTRAINT dependency_requests_status_check
	CHECK (status IN ('files', 'checking', 'waiting', 'approved', 'fetching', 'ready', 'delivered', 'failed', 'rejected',
	                  'skipped', 'cancelled', 'replaced'));

-- +goose Down
UPDATE dependency_requests SET status = 'cancelled' WHERE status = 'replaced';
ALTER TABLE dependency_requests DROP CONSTRAINT dependency_requests_status_check;
ALTER TABLE dependency_requests ADD CONSTRAINT dependency_requests_status_check
	CHECK (status IN ('files', 'checking', 'waiting', 'approved', 'fetching', 'ready', 'delivered', 'failed', 'rejected',
	                  'skipped', 'cancelled'));
DROP INDEX dependency_requests_replaced_idx;
ALTER TABLE dependency_requests DROP COLUMN replaced_by;
