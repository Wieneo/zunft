-- +goose Up

-- The To-confirm queue shows refusals live: a change to a refusal announces itself, as the
-- other tables people look at do (00028).
CREATE TRIGGER memory_refusals_notify
AFTER INSERT OR UPDATE OR DELETE OR TRUNCATE ON memory_refusals
FOR EACH STATEMENT EXECUTE FUNCTION zunft_notify_change();

-- +goose Down
DROP TRIGGER memory_refusals_notify ON memory_refusals;
