-- +goose Up

-- The knowledge pass over finished Jira issues (step 9d): when it last tried an issue it
-- couldn't read (the model failed), and how many facts it proposed from one it read.
ALTER TABLE jira_issues ADD COLUMN learn_tried_at timestamptz;
ALTER TABLE jira_issues ADD COLUMN learned_facts int NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE jira_issues DROP COLUMN learned_facts;
ALTER TABLE jira_issues DROP COLUMN learn_tried_at;
