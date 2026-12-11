-- +goose Up

-- The work organizer's split of a large review keeps its tables under its own name: "case" names a
-- piece of work from its trigger to done from now on (D101).
ALTER TABLE cases RENAME TO review_splits;
ALTER TABLE case_tasks RENAME TO review_parts;
ALTER TABLE review_parts RENAME COLUMN case_id TO split_id;
ALTER TABLE runs RENAME COLUMN case_task_id TO review_part_id;
ALTER TABLE reviews RENAME COLUMN case_id TO split_id;
ALTER INDEX cases_pkey RENAME TO review_splits_pkey;
ALTER INDEX cases_review_request_idx RENAME TO review_splits_request_idx;
ALTER INDEX cases_running_idx RENAME TO review_splits_running_idx;
ALTER INDEX case_tasks_pkey RENAME TO review_parts_pkey;
ALTER INDEX case_tasks_case_id_idx_key RENAME TO review_parts_split_id_idx_key;
ALTER TABLE review_splits RENAME CONSTRAINT cases_kind_check TO review_splits_kind_check;
ALTER TABLE review_splits RENAME CONSTRAINT cases_status_check TO review_splits_status_check;
ALTER TABLE review_parts RENAME CONSTRAINT case_tasks_kind_check TO review_parts_kind_check;
ALTER TABLE review_parts RENAME CONSTRAINT case_tasks_status_check TO review_parts_status_check;
ALTER TRIGGER cases_notify ON review_splits RENAME TO review_splits_notify;
ALTER TRIGGER case_tasks_notify ON review_parts RENAME TO review_parts_notify;

-- +goose Down
ALTER TRIGGER review_parts_notify ON review_parts RENAME TO case_tasks_notify;
ALTER TRIGGER review_splits_notify ON review_splits RENAME TO cases_notify;
ALTER TABLE review_parts RENAME CONSTRAINT review_parts_status_check TO case_tasks_status_check;
ALTER TABLE review_parts RENAME CONSTRAINT review_parts_kind_check TO case_tasks_kind_check;
ALTER TABLE review_splits RENAME CONSTRAINT review_splits_status_check TO cases_status_check;
ALTER TABLE review_splits RENAME CONSTRAINT review_splits_kind_check TO cases_kind_check;
ALTER INDEX review_parts_split_id_idx_key RENAME TO case_tasks_case_id_idx_key;
ALTER INDEX review_parts_pkey RENAME TO case_tasks_pkey;
ALTER INDEX review_splits_running_idx RENAME TO cases_running_idx;
ALTER INDEX review_splits_request_idx RENAME TO cases_review_request_idx;
ALTER INDEX review_splits_pkey RENAME TO cases_pkey;
ALTER TABLE reviews RENAME COLUMN split_id TO case_id;
ALTER TABLE runs RENAME COLUMN review_part_id TO case_task_id;
ALTER TABLE review_parts RENAME COLUMN split_id TO case_id;
ALTER TABLE review_parts RENAME TO case_tasks;
ALTER TABLE review_splits RENAME TO cases;
