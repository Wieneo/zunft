-- +goose Up
-- The work band's "model slots" shows the gate's slots (llm_slots), which change with every
-- model call. Announcing them keeps the count current in every open browser. The trigger fires
-- when a slot is created, granted (the waiting count becomes running) or freed; the liveness
-- touch every five seconds (seen_at) announces nothing, like the runs one (00051).
CREATE TRIGGER llm_slots_notify AFTER INSERT OR UPDATE OF granted_at OR DELETE ON llm_slots
	FOR EACH STATEMENT EXECUTE FUNCTION zunft_notify_change();

-- +goose Down
DROP TRIGGER llm_slots_notify ON llm_slots;
