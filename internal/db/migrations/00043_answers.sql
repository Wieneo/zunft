-- +goose Up

-- Answers to the Engineer's questions (D100). An Engineer run that can't go on without a decision
-- ends with a question; its commits are kept with it. An engineer answers in the task or the
-- Inbox, and a new run continues the task from those commits, with the question and the answer.
ALTER TABLE change_sets ADD COLUMN answer text NOT NULL DEFAULT '';
ALTER TABLE change_sets ADD COLUMN answered_by uuid REFERENCES users (id);
ALTER TABLE change_sets ADD COLUMN answered_at timestamptz;

-- +goose Down
ALTER TABLE change_sets DROP COLUMN answered_at;
ALTER TABLE change_sets DROP COLUMN answered_by;
ALTER TABLE change_sets DROP COLUMN answer;
