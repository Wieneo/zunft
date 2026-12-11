-- +goose Up

-- A repository added by hand carries its own https token, encrypted like a source's (the box
-- key); a repository that has a source is fetched with the source's token instead and never uses
-- this. token_hint is the token's last characters, to recognise it in the UI.
ALTER TABLE repos ADD COLUMN token bytea;
ALTER TABLE repos ADD COLUMN token_hint text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE repos DROP COLUMN token_hint;
ALTER TABLE repos DROP COLUMN token;
