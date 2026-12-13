-- +goose Up
-- The chat in the UI (D117): a person's conversations with the model, which has Zunft's tools
-- in reach. A thread is its owner's alone. It is deleted 90 days after its last question, like
-- the agents' transcripts (D25), or when its owner deletes it.
CREATE TABLE chat_threads (
	id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
	user_id    uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
	-- The first question, shortened.
	title      text NOT NULL,
	created_at timestamptz NOT NULL DEFAULT now(),
	updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX chat_threads_user_idx ON chat_threads (user_id, updated_at DESC);

-- A turn is one question with its answer.
CREATE TABLE chat_turns (
	id         bigserial PRIMARY KEY,
	thread_id  uuid NOT NULL REFERENCES chat_threads (id) ON DELETE CASCADE,
	question   text NOT NULL,
	-- The answer's text, as the person reads it.
	answer     text NOT NULL DEFAULT '',
	-- What the answer added to the conversation as the model reads it again: its answers and
	-- the results of Zunft's tools, as OpenAI messages. NULL until the turn is done.
	messages   jsonb,
	-- Zunft's tools as they ran for it: what each did, what it found, a case it suggested.
	uses       jsonb NOT NULL DEFAULT '[]',
	-- What the model thought on the way, as far as its server sends it, and for how long.
	thinking    text NOT NULL DEFAULT '',
	thinking_ms integer NOT NULL DEFAULT 0,
	-- running; done; stopped (the person stopped it or left); failed (error says why).
	status     text NOT NULL DEFAULT 'running' CHECK (status IN ('running', 'done', 'stopped', 'failed')),
	error      text NOT NULL DEFAULT '',
	created_at timestamptz NOT NULL DEFAULT now(),
	-- While it's answered, its server marks it alive every few seconds; a running turn that
	-- wasn't marked for a while broke off with its server.
	seen_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX chat_turns_thread_idx ON chat_turns (thread_id, id);

-- +goose Down
DROP TABLE chat_turns;
DROP TABLE chat_threads;
