-- name: InsertJiraProject :one
INSERT INTO jira_projects (url, project_key, name, components, token, token_hint, learn_from, epic_field, created_by)
VALUES (@url, @project_key, @name, @components, @token, @token_hint, @learn_from, @epic_field, @created_by)
RETURNING *;

-- name: GetJiraProject :one
SELECT * FROM jira_projects WHERE id = @id;

-- name: ListJiraProjects :many
SELECT p.*,
	(SELECT count(*) FROM jira_issues i WHERE i.project_id = p.id) AS issue_count,
	(SELECT count(*) FROM jira_issues i WHERE i.project_id = p.id AND i.status_category = 'done') AS done_count,
	(SELECT count(*) FROM jira_issues i WHERE i.project_id = p.id AND i.status_category = 'done'
		AND coalesce(i.resolved_at, i.updated_at) >= p.learn_from) AS learnable_count,
	(SELECT count(*) FROM jira_issues i WHERE i.project_id = p.id AND i.learned_at IS NOT NULL
		AND coalesce(i.resolved_at, i.updated_at) >= p.learn_from) AS learned_count,
	(SELECT coalesce(sum(i.learned_facts), 0) FROM jira_issues i WHERE i.project_id = p.id)::int AS facts_count
FROM jira_projects p ORDER BY p.project_key, p.url;

-- name: UpdateJiraProjectToken :exec
UPDATE jira_projects SET token = @token, token_hint = @token_hint WHERE id = @id;

-- name: UpdateJiraProjectLearnFrom :exec
UPDATE jira_projects SET learn_from = @learn_from WHERE id = @id;

-- name: UpdateJiraProjectInfo :exec
-- What Jira says about the project, read at every poll.
UPDATE jira_projects SET name = @name, components = @components, epic_field = @epic_field WHERE id = @id;

-- name: DeleteJiraProject :execrows
DELETE FROM jira_projects WHERE id = @id;

-- name: RecordJiraSync :exec
-- A poll's end: on success the cursor moves on (never back) and the error clears.
UPDATE jira_projects SET
	synced_at = CASE WHEN @sync_error::text = '' THEN now() ELSE synced_at END,
	cursor = CASE WHEN @sync_error::text = '' THEN greatest(cursor, sqlc.narg(cursor)::timestamptz) ELSE cursor END,
	reconciled_at = CASE WHEN @sync_error::text = '' AND @reconciled::bool THEN now() ELSE reconciled_at END,
	sync_error = @sync_error
WHERE id = @id;

-- name: UpsertJiraIssue :exec
INSERT INTO jira_issues (
	project_id, jira_id, key, type, status, status_category, resolution, priority, summary, description,
	labels, components, epic_key, parent_key, assignee, reporter, links, comments, comments_text,
	created_at, updated_at, resolved_at
) VALUES (
	@project_id, @jira_id, @key, @type, @status, @status_category, @resolution, @priority, @summary, @description,
	@labels, @components, @epic_key, @parent_key, @assignee, @reporter, @links, @comments, @comments_text,
	@created_at, @updated_at, @resolved_at
)
ON CONFLICT (project_id, jira_id) DO UPDATE SET
	key = excluded.key, type = excluded.type, status = excluded.status, status_category = excluded.status_category,
	resolution = excluded.resolution, priority = excluded.priority, summary = excluded.summary,
	description = excluded.description, labels = excluded.labels, components = excluded.components,
	epic_key = excluded.epic_key, parent_key = excluded.parent_key, assignee = excluded.assignee,
	reporter = excluded.reporter, links = excluded.links, comments = excluded.comments,
	comments_text = excluded.comments_text, created_at = excluded.created_at, updated_at = excluded.updated_at,
	resolved_at = excluded.resolved_at, synced_at = now(),
	-- Reopened: read again when it's finished the next time.
	learned_at = CASE WHEN excluded.status_category = 'done' THEN jira_issues.learned_at END,
	learn_error = CASE WHEN excluded.status_category = 'done' THEN jira_issues.learn_error ELSE '' END,
	learn_tried_at = CASE WHEN excluded.status_category = 'done' THEN jira_issues.learn_tried_at END;

-- name: DeleteJiraIssuesExcept :execrows
-- After a full listing: the issues Jira no longer has in the project (deleted or moved).
DELETE FROM jira_issues WHERE project_id = @project_id AND NOT (jira_id = ANY (@keep::text[]));

-- name: GetJiraIssue :one
SELECT i.*, p.url AS project_url, p.project_key FROM jira_issues i JOIN jira_projects p ON p.id = i.project_id
WHERE i.key = @key ORDER BY i.updated_at DESC LIMIT 1;

-- name: JiraIssuesByKeys :many
SELECT i.key, i.summary, i.status, i.status_category, i.type FROM jira_issues i WHERE i.key = ANY (@keys::text[]);

-- name: SearchJiraIssues :many
-- Issues matching the words, best first; without words the newest updated.
SELECT i.key, i.type, i.status, i.status_category, i.summary, i.updated_at, i.resolved_at, p.url AS project_url,
	ts_headline('english', left(i.description || ' ' || i.comments_text, 20000), websearch_to_tsquery('english', @query),
		'MaxWords=30, MinWords=12, MaxFragments=1, StartSel="", StopSel=""')::text AS snippet,
	ts_rank(i.search, websearch_to_tsquery('english', @query))::real AS rank
FROM jira_issues i JOIN jira_projects p ON p.id = i.project_id
WHERE (sqlc.narg(project_id)::uuid IS NULL OR i.project_id = sqlc.narg(project_id))
	AND (@query::text = '' OR i.search @@ websearch_to_tsquery('english', @query) OR i.key = upper(@query))
ORDER BY (i.key = upper(@query)) DESC, rank DESC, i.updated_at DESC
LIMIT @max_rows;

-- name: ListJiraNames :many
-- For the internal names: servers, projects and components.
SELECT url, project_key, name, components FROM jira_projects;

-- name: JiraIssuesToLearn :many
-- Finished issues of projects that learn, finished since the project's learn_from, not read yet;
-- not again within an hour after the model failed on one. The newest first.
SELECT i.*, p.url AS project_url, p.project_key FROM jira_issues i JOIN jira_projects p ON p.id = i.project_id
WHERE p.learn_from IS NOT NULL AND i.status_category = 'done' AND i.learned_at IS NULL
	AND coalesce(i.resolved_at, i.updated_at) >= p.learn_from
	AND (i.learn_tried_at IS NULL OR i.learn_tried_at < now() - interval '1 hour')
ORDER BY coalesce(i.resolved_at, i.updated_at) DESC
LIMIT @max_rows;

-- name: MarkJiraIssueLearned :exec
UPDATE jira_issues SET learned_at = now(), learned_facts = learned_facts + @facts, learn_error = '', learn_tried_at = NULL WHERE id = @id;

-- name: MarkJiraLearnFailed :exec
UPDATE jira_issues SET learn_tried_at = now(), learn_error = @error WHERE id = @id;
