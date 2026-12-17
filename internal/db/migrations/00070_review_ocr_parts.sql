-- +goose Up

-- The OpenCodeReview pass (alibaba/open-code-review, delegation mode) reviews the whole change
-- in parallel to QA's parts, and the synthesis merges both. Its part is another kind.
ALTER TABLE review_parts DROP CONSTRAINT review_parts_kind_check;
ALTER TABLE review_parts ADD CONSTRAINT review_parts_kind_check CHECK (kind IN ('part', 'ocr', 'synthesis'));

-- +goose Down
ALTER TABLE review_parts DROP CONSTRAINT review_parts_kind_check;
ALTER TABLE review_parts ADD CONSTRAINT review_parts_kind_check CHECK (kind IN ('part', 'synthesis'));
