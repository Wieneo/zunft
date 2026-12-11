-- +goose Up

-- The Indexer reports each repository's services (D81): facts it reported are used at once and
-- carry the origin agent. Facts from the fixed rules before stay until the repository's next
-- summary replaces them.
ALTER TABLE service_facts DROP CONSTRAINT service_facts_origin_check;
ALTER TABLE service_facts ADD CONSTRAINT service_facts_origin_check CHECK (origin IN ('agent', 'rule', 'guess', 'human'));

-- +goose Down
DELETE FROM service_facts WHERE origin = 'agent';
ALTER TABLE service_facts DROP CONSTRAINT service_facts_origin_check;
ALTER TABLE service_facts ADD CONSTRAINT service_facts_origin_check CHECK (origin IN ('rule', 'guess', 'human'));
