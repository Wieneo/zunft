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
