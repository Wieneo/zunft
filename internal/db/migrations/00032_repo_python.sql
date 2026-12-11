-- +goose Up

-- What a repository's Python packaging files say (D89): the packages it is, and those it requires
-- with the file that requires each, read after each fetch. One repository requiring another's
-- package uses it as a library.
ALTER TABLE repos ADD COLUMN python jsonb NOT NULL DEFAULT '{}';

-- +goose Down
ALTER TABLE repos DROP COLUMN python;
