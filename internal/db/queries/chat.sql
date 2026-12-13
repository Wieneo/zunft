-- name: InsertChatRounds :exec
INSERT INTO chat_rounds (ref, user_id, messages) VALUES (@ref, @user_id, @messages);

-- name: ChatRounds :many
-- The rounds behind a person's answers, by the references the answers carry.
SELECT ref, messages FROM chat_rounds WHERE user_id = @user_id AND ref = ANY(@refs::text[]);

-- name: DeleteChatRoundsBefore :execrows
DELETE FROM chat_rounds WHERE created_at < @before;

-- name: InsertCaseSuggestion :one
INSERT INTO case_suggestions (user_id, repo_id, title, description)
VALUES (@user_id, @repo_id, @title, @description)
RETURNING *;

-- name: GetCaseSuggestion :one
-- A person's own suggestion, with its repository's name.
SELECT s.*, r.name AS repo_name
FROM case_suggestions s JOIN repos r ON r.id = s.repo_id
WHERE s.id = @id AND s.user_id = @user_id;

-- name: DeleteCaseSuggestionsBefore :execrows
DELETE FROM case_suggestions WHERE created_at < @before;

-- name: InsertChatThread :one
INSERT INTO chat_threads (user_id, title) VALUES (@user_id, @title) RETURNING *;

-- name: ListChatThreads :many
-- A person's threads, the one asked in last first.
SELECT * FROM chat_threads WHERE user_id = @user_id ORDER BY updated_at DESC LIMIT @max_rows;

-- name: GetChatThread :one
SELECT * FROM chat_threads WHERE id = @id AND user_id = @user_id;

-- name: TouchChatThread :exec
UPDATE chat_threads SET updated_at = now() WHERE id = @id;

-- name: DeleteChatThread :execrows
DELETE FROM chat_threads WHERE id = @id AND user_id = @user_id;

-- name: DeleteChatThreadsBefore :execrows
DELETE FROM chat_threads WHERE updated_at < @before;

-- name: InsertChatTurn :one
INSERT INTO chat_turns (thread_id, question) VALUES (@thread_id, @question) RETURNING *;

-- name: ChatTurns :many
SELECT * FROM chat_turns WHERE thread_id = @thread_id ORDER BY id;

-- name: BeatChatTurn :exec
-- A turn being answered is alive, with its answer so far.
UPDATE chat_turns SET seen_at = now(), answer = @answer, thinking = @thinking
WHERE id = @id AND status = 'running';

-- name: FinishChatTurn :exec
UPDATE chat_turns
SET answer = @answer, thinking = @thinking, thinking_ms = @thinking_ms, messages = @messages,
	uses = @uses, status = @status, error = @error, seen_at = now()
WHERE id = @id;
