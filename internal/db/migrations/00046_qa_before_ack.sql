-- +goose Up
-- QA reviews Zunft's own change sets before an engineer acks them (D102): a checked change is
-- reviewing until QA's review is in; when QA asks for changes, the change is revised and a new
-- Engineer run continues it, at most twice.
ALTER TABLE change_sets DROP CONSTRAINT change_sets_status_check;
ALTER TABLE change_sets ADD CONSTRAINT change_sets_status_check
	CHECK (status IN ('pending', 'checking', 'reviewing', 'ready', 'rejected', 'revised', 'question', 'empty', 'missing', 'paused', 'continued'));
-- How often QA asked for changes before this change set.
ALTER TABLE change_sets ADD COLUMN qa_rounds integer NOT NULL DEFAULT 0;
-- The change set a QA run reviews.
ALTER TABLE runs ADD COLUMN change_set_id uuid REFERENCES change_sets (id);
CREATE INDEX runs_change_set_idx ON runs (change_set_id) WHERE change_set_id IS NOT NULL;
-- A review is of a review request, or of a change set.
ALTER TABLE reviews ALTER COLUMN review_request_id DROP NOT NULL;
ALTER TABLE reviews ADD COLUMN change_set_id uuid REFERENCES change_sets (id);
ALTER TABLE reviews ADD CONSTRAINT reviews_subject_check CHECK ((review_request_id IS NULL) <> (change_set_id IS NULL));
CREATE INDEX reviews_change_set_idx ON reviews (change_set_id) WHERE change_set_id IS NOT NULL;

-- +goose Down
DELETE FROM reviews WHERE change_set_id IS NOT NULL;
ALTER TABLE reviews DROP CONSTRAINT reviews_subject_check;
ALTER TABLE reviews DROP COLUMN change_set_id;
ALTER TABLE reviews ALTER COLUMN review_request_id SET NOT NULL;
UPDATE runs SET change_set_id = NULL;
ALTER TABLE runs DROP COLUMN change_set_id;
ALTER TABLE change_sets DROP COLUMN qa_rounds;
UPDATE change_sets SET status = 'ready' WHERE status IN ('reviewing', 'revised');
ALTER TABLE change_sets DROP CONSTRAINT change_sets_status_check;
ALTER TABLE change_sets ADD CONSTRAINT change_sets_status_check
	CHECK (status IN ('pending', 'checking', 'ready', 'rejected', 'question', 'empty', 'missing', 'paused', 'continued'));
