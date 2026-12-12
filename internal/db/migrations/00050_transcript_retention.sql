-- +goose Up
-- Transcripts are kept 90 days (D25): the worker deletes older run events once a day. They arrive
-- in the order of their time, so a block-range index finds the old ones at almost no cost to the
-- table every model call writes to.
CREATE INDEX run_events_at_idx ON run_events USING brin (at);

-- +goose Down
DROP INDEX run_events_at_idx;
