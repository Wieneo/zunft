-- +goose Up
-- What a harness's conversation doesn't hold (D116). When the model calls Zunft's tools through
-- Zunft's model endpoint, the harness gets one answer and never sees the calls and results
-- behind it. They're kept here under a reference the answer carries, so the model gets them
-- back when the harness sends the conversation again. A person's own; deleted after 30 days.
CREATE TABLE chat_rounds (
	ref        text PRIMARY KEY,
	user_id    uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
	-- The assistant and tool messages the one answer stands for, in order.
	messages   jsonb NOT NULL,
	created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX chat_rounds_created_idx ON chat_rounds (created_at);

-- A case the model suggested to a person while they talked (D116): what the case would say.
-- Nothing starts from it. The person opens the case themselves, from the link the model gives
-- them, and may edit it first; then it's a case like any other. Deleted after 30 days.
CREATE TABLE case_suggestions (
	id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
	user_id     uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
	repo_id     uuid NOT NULL REFERENCES repos (id) ON DELETE CASCADE,
	title       text NOT NULL,
	description text NOT NULL,
	created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX case_suggestions_created_idx ON case_suggestions (created_at);

-- +goose Down
DROP TABLE case_suggestions;
DROP TABLE chat_rounds;
