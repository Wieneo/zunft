-- name: OpenCaseCount :one
-- How many open cases the Danger zone's reset would delete.
SELECT count(*) FROM cases WHERE status = 'open';

-- name: ResetCancelRunningCaseRuns :execrows
-- A queued or running run of an open case is cancelled first, so its runner winds down instead
-- of writing into rows that are about to go.
UPDATE runs SET status = 'cancelled', finished_at = now(), error = 'The case was reset.'
WHERE status IN ('queued', 'running') AND id IN (
	SELECT id FROM runs
	WHERE work_item_id IN (SELECT id FROM work_items WHERE case_id IN (SELECT id FROM cases WHERE status = 'open'))
	   OR review_request_id IN (SELECT id FROM review_requests WHERE case_id IN (SELECT id FROM cases WHERE status = 'open'))
	   OR design_id IN (SELECT id FROM designs WHERE case_id IN (SELECT id FROM cases WHERE status = 'open'))
	   OR finding_check_id IN (SELECT id FROM finding_checks WHERE case_id IN (SELECT id FROM cases WHERE status = 'open'))
	   OR change_set_id IN (SELECT cs.id FROM change_sets cs JOIN work_items w ON w.id = cs.work_item_id
	       WHERE w.case_id IN (SELECT id FROM cases WHERE status = 'open'))
	   OR review_part_id IN (SELECT p.id FROM review_parts p JOIN review_splits s ON s.id = p.split_id
	       WHERE s.review_request_id IN (SELECT id FROM review_requests WHERE case_id IN (SELECT id FROM cases WHERE status = 'open')))
);

-- name: ResetDetachCaseLlmCalls :execrows
-- Model-call history stays (the capacity page reads it), only the link to the deleted runs goes.
UPDATE llm_calls SET run_id = NULL WHERE run_id IN (
	SELECT id FROM runs
	WHERE work_item_id IN (SELECT id FROM work_items WHERE case_id IN (SELECT id FROM cases WHERE status = 'open'))
	   OR review_request_id IN (SELECT id FROM review_requests WHERE case_id IN (SELECT id FROM cases WHERE status = 'open'))
	   OR design_id IN (SELECT id FROM designs WHERE case_id IN (SELECT id FROM cases WHERE status = 'open'))
	   OR finding_check_id IN (SELECT id FROM finding_checks WHERE case_id IN (SELECT id FROM cases WHERE status = 'open'))
	   OR change_set_id IN (SELECT cs.id FROM change_sets cs JOIN work_items w ON w.id = cs.work_item_id
	       WHERE w.case_id IN (SELECT id FROM cases WHERE status = 'open'))
	   OR review_part_id IN (SELECT p.id FROM review_parts p JOIN review_splits s ON s.id = p.split_id
	       WHERE s.review_request_id IN (SELECT id FROM review_requests WHERE case_id IN (SELECT id FROM cases WHERE status = 'open')))
);

-- name: ResetDetachCaseRuns :execrows
-- Break the links between a case's runs and its own change sets, review parts and continued runs
-- so those can go first (the FKs go both ways).
UPDATE runs SET change_set_id = NULL, review_part_id = NULL, continues_run_id = NULL WHERE id IN (
	SELECT id FROM runs
	WHERE work_item_id IN (SELECT id FROM work_items WHERE case_id IN (SELECT id FROM cases WHERE status = 'open'))
	   OR review_request_id IN (SELECT id FROM review_requests WHERE case_id IN (SELECT id FROM cases WHERE status = 'open'))
	   OR design_id IN (SELECT id FROM designs WHERE case_id IN (SELECT id FROM cases WHERE status = 'open'))
	   OR finding_check_id IN (SELECT id FROM finding_checks WHERE case_id IN (SELECT id FROM cases WHERE status = 'open'))
	   OR change_set_id IN (SELECT cs.id FROM change_sets cs JOIN work_items w ON w.id = cs.work_item_id
	       WHERE w.case_id IN (SELECT id FROM cases WHERE status = 'open'))
	   OR review_part_id IN (SELECT p.id FROM review_parts p JOIN review_splits s ON s.id = p.split_id
	       WHERE s.review_request_id IN (SELECT id FROM review_requests WHERE case_id IN (SELECT id FROM cases WHERE status = 'open')))
);

-- name: ResetDeleteCaseOutboxItems :execrows
DELETE FROM outbox_items
WHERE work_item_id IN (SELECT id FROM work_items WHERE case_id IN (SELECT id FROM cases WHERE status = 'open'))
   OR review_request_id IN (SELECT id FROM review_requests WHERE case_id IN (SELECT id FROM cases WHERE status = 'open'))
   OR change_set_id IN (SELECT cs.id FROM change_sets cs JOIN work_items w ON w.id = cs.work_item_id
       WHERE w.case_id IN (SELECT id FROM cases WHERE status = 'open'))
   OR review_id IN (SELECT rv.id FROM reviews rv WHERE rv.review_request_id IN (SELECT id FROM review_requests WHERE case_id IN (SELECT id FROM cases WHERE status = 'open'))
       OR rv.change_set_id IN (SELECT cs.id FROM change_sets cs JOIN work_items w ON w.id = cs.work_item_id
           WHERE w.case_id IN (SELECT id FROM cases WHERE status = 'open')))
   OR run_id IN (
       SELECT id FROM runs
       WHERE work_item_id IN (SELECT id FROM work_items WHERE case_id IN (SELECT id FROM cases WHERE status = 'open'))
          OR review_request_id IN (SELECT id FROM review_requests WHERE case_id IN (SELECT id FROM cases WHERE status = 'open'))
          OR design_id IN (SELECT id FROM designs WHERE case_id IN (SELECT id FROM cases WHERE status = 'open'))
          OR finding_check_id IN (SELECT id FROM finding_checks WHERE case_id IN (SELECT id FROM cases WHERE status = 'open'))
          OR change_set_id IN (SELECT cs.id FROM change_sets cs JOIN work_items w ON w.id = cs.work_item_id
              WHERE w.case_id IN (SELECT id FROM cases WHERE status = 'open'))
          OR review_part_id IN (SELECT p.id FROM review_parts p JOIN review_splits s ON s.id = p.split_id
              WHERE s.review_request_id IN (SELECT id FROM review_requests WHERE case_id IN (SELECT id FROM cases WHERE status = 'open')))
   );

-- name: ResetDeleteCaseDependencyRequests :execrows
DELETE FROM dependency_requests WHERE run_id IN (
	SELECT id FROM runs
	WHERE work_item_id IN (SELECT id FROM work_items WHERE case_id IN (SELECT id FROM cases WHERE status = 'open'))
	   OR review_request_id IN (SELECT id FROM review_requests WHERE case_id IN (SELECT id FROM cases WHERE status = 'open'))
	   OR design_id IN (SELECT id FROM designs WHERE case_id IN (SELECT id FROM cases WHERE status = 'open'))
	   OR finding_check_id IN (SELECT id FROM finding_checks WHERE case_id IN (SELECT id FROM cases WHERE status = 'open'))
	   OR change_set_id IN (SELECT cs.id FROM change_sets cs JOIN work_items w ON w.id = cs.work_item_id
	       WHERE w.case_id IN (SELECT id FROM cases WHERE status = 'open'))
	   OR review_part_id IN (SELECT p.id FROM review_parts p JOIN review_splits s ON s.id = p.split_id
	       WHERE s.review_request_id IN (SELECT id FROM review_requests WHERE case_id IN (SELECT id FROM cases WHERE status = 'open')))
);

-- name: ResetDeleteCasePullRequests :execrows
-- pull_request_checks, pull_request_check_looks and live_checks go with their pull request.
DELETE FROM pull_requests
WHERE work_item_id IN (SELECT id FROM work_items WHERE case_id IN (SELECT id FROM cases WHERE status = 'open'))
   OR review_request_id IN (SELECT id FROM review_requests WHERE case_id IN (SELECT id FROM cases WHERE status = 'open'));

-- name: ResetDeleteCaseReviews :execrows
DELETE FROM reviews
WHERE review_request_id IN (SELECT id FROM review_requests WHERE case_id IN (SELECT id FROM cases WHERE status = 'open'))
   OR change_set_id IN (SELECT cs.id FROM change_sets cs JOIN work_items w ON w.id = cs.work_item_id
       WHERE w.case_id IN (SELECT id FROM cases WHERE status = 'open'));

-- name: ResetDeleteCaseReviewParts :execrows
DELETE FROM review_parts WHERE split_id IN (SELECT id FROM review_splits
	WHERE review_request_id IN (SELECT id FROM review_requests WHERE case_id IN (SELECT id FROM cases WHERE status = 'open')));

-- name: ResetDeleteCaseReviewSplits :execrows
DELETE FROM review_splits WHERE review_request_id IN (SELECT id FROM review_requests WHERE case_id IN (SELECT id FROM cases WHERE status = 'open'));

-- name: ResetDeleteCaseChangeSets :execrows
-- change_set_bundles and change_set_diffs go with their change set.
DELETE FROM change_sets WHERE work_item_id IN (SELECT id FROM work_items WHERE case_id IN (SELECT id FROM cases WHERE status = 'open'));

-- name: ResetDeleteCaseDesignVersions :execrows
DELETE FROM design_versions WHERE design_id IN (SELECT id FROM designs WHERE case_id IN (SELECT id FROM cases WHERE status = 'open'));

-- name: ResetDeleteCaseRuns :execrows
-- run_events, run_web_urls and run_repos go with their run.
DELETE FROM runs WHERE id IN (
	SELECT id FROM runs
	WHERE work_item_id IN (SELECT id FROM work_items WHERE case_id IN (SELECT id FROM cases WHERE status = 'open'))
	   OR review_request_id IN (SELECT id FROM review_requests WHERE case_id IN (SELECT id FROM cases WHERE status = 'open'))
	   OR design_id IN (SELECT id FROM designs WHERE case_id IN (SELECT id FROM cases WHERE status = 'open'))
	   OR finding_check_id IN (SELECT id FROM finding_checks WHERE case_id IN (SELECT id FROM cases WHERE status = 'open'))
	   OR change_set_id IN (SELECT cs.id FROM change_sets cs JOIN work_items w ON w.id = cs.work_item_id
	       WHERE w.case_id IN (SELECT id FROM cases WHERE status = 'open'))
	   OR review_part_id IN (SELECT p.id FROM review_parts p JOIN review_splits s ON s.id = p.split_id
	       WHERE s.review_request_id IN (SELECT id FROM review_requests WHERE case_id IN (SELECT id FROM cases WHERE status = 'open')))
);

-- name: ResetDeleteCaseFindingChecks :execrows
DELETE FROM finding_checks WHERE case_id IN (SELECT id FROM cases WHERE status = 'open');

-- name: ResetDeleteCaseDesigns :execrows
-- designs' follow_up_of points into the case's work items, so designs go before them.
DELETE FROM designs WHERE case_id IN (SELECT id FROM cases WHERE status = 'open');

-- name: ResetDeleteCaseWorkItems :execrows
DELETE FROM work_items WHERE case_id IN (SELECT id FROM cases WHERE status = 'open');

-- name: ResetDeleteCaseReviewRequests :execrows
DELETE FROM review_requests WHERE case_id IN (SELECT id FROM cases WHERE status = 'open');

-- name: ResetDeleteCaseRows :execrows
DELETE FROM cases WHERE status = 'open';
