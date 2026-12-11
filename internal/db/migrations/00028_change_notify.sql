-- +goose Up

-- Live updates in the UI: a change to a table people look at sends its name on the channel
-- zunft_changes, whoever made it (a server replica or a worker). Each server replica listens and
-- tells the browsers, which reload what they show of it. One notification per statement, and
-- Postgres folds identical ones within a transaction. Busy tables with views of their own
-- (model calls, run transcripts) aren't announced.
-- +goose StatementBegin
CREATE FUNCTION zunft_notify_change() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
	PERFORM pg_notify('zunft_changes', TG_TABLE_NAME);
	RETURN NULL;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
DO $$
DECLARE t text;
BEGIN
	FOREACH t IN ARRAY ARRAY[
		'runs', 'findings', 'memory_entries', 'outbox_items', 'consults', 'services', 'service_facts',
		'repos', 'repo_summaries', 'repo_audits', 'review_requests', 'reviews', 'cases', 'case_tasks',
		'work_items', 'change_sets', 'jira_projects', 'jira_issues', 'sources', 'blocklist_terms',
		'name_kinds', 'audit_log', 'worker_heartbeats', 'api_tokens'
	] LOOP
		EXECUTE format('CREATE TRIGGER %I AFTER INSERT OR UPDATE OR DELETE OR TRUNCATE ON %I FOR EACH STATEMENT EXECUTE FUNCTION zunft_notify_change()', t || '_notify', t);
	END LOOP;
END;
$$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DO $$
DECLARE t text;
BEGIN
	FOREACH t IN ARRAY ARRAY[
		'runs', 'findings', 'memory_entries', 'outbox_items', 'consults', 'services', 'service_facts',
		'repos', 'repo_summaries', 'repo_audits', 'review_requests', 'reviews', 'cases', 'case_tasks',
		'work_items', 'change_sets', 'jira_projects', 'jira_issues', 'sources', 'blocklist_terms',
		'name_kinds', 'audit_log', 'worker_heartbeats', 'api_tokens'
	] LOOP
		EXECUTE format('DROP TRIGGER %I ON %I', t || '_notify', t);
	END LOOP;
END;
$$;
-- +goose StatementEnd
DROP FUNCTION zunft_notify_change();
