-- name: InsertDependencyRequest :one
INSERT INTO dependency_requests (run_id, repo_id, command, paths, reason, replay)
VALUES (@run_id, @repo_id, @command, @paths, @reason, @replay)
RETURNING *;

-- name: OpenDependencyRequest :one
-- The run's request for the same command and files that hasn't ended: asking again waits for it.
-- One that an approved command replaced answers again too, instead of going back to a person.
SELECT * FROM dependency_requests
WHERE run_id = @run_id AND command = @command AND paths = @paths::text[]
  AND (status IN ('files', 'checking', 'waiting', 'approved', 'fetching', 'replaced') OR (status = 'ready' AND automatic))
ORDER BY created_at DESC LIMIT 1;

-- name: GetDependencyRequest :one
SELECT * FROM dependency_requests WHERE id = @id;

-- name: DependencyRequestsForRun :many
SELECT * FROM dependency_requests WHERE run_id = @run_id ORDER BY created_at;

-- name: RunnerDependencyWork :many
-- What the runner has to do: upload a request's files, or unpack a result fetched for its run.
SELECT * FROM dependency_requests
WHERE run_id = @run_id AND (status = 'files' OR (status = 'ready' AND automatic))
ORDER BY created_at;

-- name: SetDependencyFiles :one
UPDATE dependency_requests SET status = 'checking', files = @files, updated_at = now()
WHERE id = @id AND run_id = @run_id AND status = 'files'
RETURNING *;

-- name: FailDependencyRequest :one
UPDATE dependency_requests SET status = 'failed', error = @error, fetch_token_hash = NULL, updated_at = now()
WHERE id = @id AND status IN ('files', 'checking', 'approved', 'fetching', 'ready')
RETURNING *;

-- name: DependencyCommandApproved :one
SELECT EXISTS (SELECT 1 FROM dependency_commands WHERE repo_id = @repo_id AND command = @command);

-- name: ApprovedDependencyCommands :many
-- The commands people approved for the repository, the newest first, each with the files it was
-- last run with: agents are told them, so they ask in the words that need no one.
SELECT c.command, coalesce((SELECT d.paths FROM dependency_requests d
    WHERE d.repo_id = c.repo_id AND d.command = c.command AND d.status IN ('approved', 'fetching', 'ready', 'delivered')
    ORDER BY d.created_at DESC LIMIT 1), '{}')::text[] AS paths
FROM dependency_commands c
WHERE c.repo_id = @repo_id
ORDER BY c.approved_at DESC, c.command
LIMIT @max_rows;

-- name: LatestDependencyDecision :one
-- A person's last decision on the same command with the same files in this repository. A request
-- an approved command replaced wasn't decided itself, and a rejection someone took back doesn't
-- count any more.
SELECT d.status, d.decision_reason, d.decided_at, coalesce(u.display_name, '')::text AS decided_by_name
FROM dependency_requests d LEFT JOIN users u ON u.id = d.decided_by
WHERE d.repo_id = @repo_id AND d.content_key = @content_key AND d.decided_by IS NOT NULL AND d.status <> 'replaced'
  AND d.forgotten_at IS NULL
ORDER BY d.decided_at DESC LIMIT 1;

-- name: DependencyCommandsOfRepo :many
-- The commands people approved for the repository, the newest first, for its page.
SELECT c.command, c.approved_at, coalesce(u.display_name, '')::text AS approved_by_name,
  coalesce((SELECT d.paths FROM dependency_requests d
    WHERE d.repo_id = c.repo_id AND d.command = c.command AND d.status IN ('approved', 'fetching', 'ready', 'delivered')
    ORDER BY d.created_at DESC LIMIT 1), '{}')::text[] AS paths
FROM dependency_commands c LEFT JOIN users u ON u.id = c.approved_by
WHERE c.repo_id = @repo_id
ORDER BY c.approved_at DESC, c.command;

-- name: RemoveDependencyCommand :execrows
DELETE FROM dependency_commands WHERE repo_id = @repo_id AND command = @command;

-- name: LatestDependencyDecisionsOfRepo :many
-- A person's last decision on each command with its files in the repository; the rejections
-- among them are the ones that answer later requests.
SELECT DISTINCT ON (d.content_key) d.id, d.command, d.paths, d.status, d.decision_reason, d.decided_at,
  coalesce(u.display_name, '')::text AS decided_by_name
FROM dependency_requests d LEFT JOIN users u ON u.id = d.decided_by
WHERE d.repo_id = @repo_id AND d.decided_by IS NOT NULL AND d.status <> 'replaced' AND d.forgotten_at IS NULL
  AND d.content_key <> ''
ORDER BY d.content_key, d.decided_at DESC;

-- name: ForgetDependencyRejection :many
-- Takes a rejection back: every rejection of the same command with the same files in the
-- repository stops answering later requests.
UPDATE dependency_requests d SET forgotten_at = now(), updated_at = now()
FROM dependency_requests r
WHERE r.id = @id AND r.status = 'rejected' AND r.decided_by IS NOT NULL AND r.forgotten_at IS NULL
  AND d.repo_id = r.repo_id AND d.content_key = r.content_key AND d.status = 'rejected' AND d.decided_by IS NOT NULL
  AND d.forgotten_at IS NULL
RETURNING d.id, d.repo_id, d.command, d.paths;

-- name: RecordDependencyCheck :one
UPDATE dependency_requests SET status = @status, changes = @changes, base_sha = @base_sha,
  content_key = @content_key, cache_key = @cache_key, automatic = @automatic, decision_reason = @decision_reason,
  updated_at = now()
WHERE id = @id AND status = 'checking'
RETURNING *;

-- name: OtherWaitingDependencyRequests :many
-- The repository's other requests that wait for a person, for the decision on one of them that
-- settles them too. One that someone decides right now is left to them.
SELECT * FROM dependency_requests
WHERE repo_id = @repo_id AND status = 'waiting' AND id <> @id
ORDER BY created_at
FOR UPDATE SKIP LOCKED;

-- name: ReplaceDependencyRequest :one
-- An approved command covers the request's files: it isn't run. decided_by: the person whose
-- approval did that; none when the run itself asked again with an approved command.
UPDATE dependency_requests SET status = 'replaced', replaced_by = @replaced_by, decided_by = sqlc.narg('decided_by'),
  decided_at = CASE WHEN sqlc.narg('decided_by')::uuid IS NULL THEN NULL ELSE now() END, updated_at = now()
WHERE id = @id AND status = 'waiting'
RETURNING *;

-- name: RunsOfReplacedDependencyRequests :many
-- The runs whose requests a person's approval of this one replaced: their tasks continue when
-- its fetch is done.
SELECT DISTINCT run_id FROM dependency_requests WHERE replaced_by = @id AND decided_by IS NOT NULL;

-- name: DecideDependencyRequest :one
UPDATE dependency_requests SET status = @status, decided_by = @decided_by, decided_at = now(),
  decision_reason = @decision_reason, updated_at = now()
WHERE id = @id AND status = 'waiting'
RETURNING *;

-- name: ApproveDependencyCommand :exec
INSERT INTO dependency_commands (repo_id, command, approved_by) VALUES (@repo_id, @command, @approved_by)
ON CONFLICT DO NOTHING;

-- name: StartDependencyFetch :one
UPDATE dependency_requests SET status = 'fetching', fetch_token_hash = @fetch_token_hash, fetch_started_at = now(),
  updated_at = now()
WHERE id = @id AND status = 'approved'
RETURNING *;

-- name: GetDependencyRequestByFetchToken :one
SELECT * FROM dependency_requests WHERE fetch_token_hash = @fetch_token_hash AND status = 'fetching';

-- name: FinishDependencyFetch :one
UPDATE dependency_requests SET status = 'ready', fetch_token_hash = NULL, holder = @holder, holder_url = @holder_url,
  result_bytes = @result_bytes, exit_code = @exit_code, output = @output, updated_at = now()
WHERE id = @id AND status = 'fetching'
RETURNING *;

-- name: CachedDependencyResult :one
-- An earlier fetch of the same thing whose result this worker keeps.
SELECT * FROM dependency_requests
WHERE cache_key = @cache_key AND holder = @holder AND status IN ('ready', 'delivered') AND id <> @id
ORDER BY updated_at DESC LIMIT 1;

-- name: DeliverDependencyRequest :one
UPDATE dependency_requests SET status = @status, error = @error, updated_at = now()
WHERE id = @id AND run_id = @run_id AND status = 'ready' AND automatic
RETURNING *;

-- name: CancelDependencyFilesOfEndedRuns :execrows
-- The run ended before its runner sent the files: they can't come any more.
UPDATE dependency_requests d SET status = 'cancelled', updated_at = now()
FROM runs r
WHERE d.run_id = r.id AND d.status = 'files' AND r.status NOT IN ('queued', 'running');

-- name: CancelDependencyRequestsOfWorkItem :many
-- A person sent the task back to the Engineer (D136): what its runs asked for and nobody decided
-- yet ends with them, the Engineer's runs and QA's on its changes. The run that goes on asks for
-- what it needs. One that is decided is left: its command is approved or rejected for the
-- repository either way.
UPDATE dependency_requests d SET status = 'cancelled', updated_at = now()
FROM runs r LEFT JOIN change_sets cs ON cs.id = r.change_set_id
WHERE d.run_id = r.id AND d.status IN ('files', 'checking', 'waiting')
  AND coalesce(r.work_item_id, cs.work_item_id) = @work_item_id::uuid
RETURNING d.id;

-- name: FailStuckDependencyFetches :many
-- Fetches whose worker stopped before the sandbox sent its result.
UPDATE dependency_requests SET status = 'failed', fetch_token_hash = NULL,
  error = 'The fetch didn''t finish in time; its worker may have stopped.', updated_at = now()
WHERE status = 'fetching' AND fetch_started_at < now() - make_interval(secs => @seconds::double precision)
RETURNING id, run_id;

-- name: WaitingDependencyRequests :many
-- Each with what its run works on, and the case of that: a ticket (a QA run on a change set
-- before the ack belongs to the change set's ticket, D102), a review, a design, or a finding the
-- Auditor checks again. The Indexer's runs and audits belong to no case.
SELECT d.*, r.role AS run_role, r.status AS run_status,
  w.id AS run_work_item_id, rr.id AS run_review_request_id, de.id AS run_design_id,
  c.id AS case_id, coalesce(c.status, '')::text AS case_status,
  re.name AS repo_name
FROM dependency_requests d JOIN runs r ON r.id = d.run_id JOIN repos re ON re.id = d.repo_id
LEFT JOIN change_sets cs ON cs.id = r.change_set_id
LEFT JOIN work_items w ON w.id = coalesce(r.work_item_id, cs.work_item_id)
LEFT JOIN review_requests rr ON rr.id = r.review_request_id
LEFT JOIN designs de ON de.id = r.design_id
LEFT JOIN finding_checks fc ON fc.id = r.finding_check_id
LEFT JOIN cases c ON c.id = coalesce(w.case_id, rr.case_id, de.case_id, fc.case_id)
WHERE d.status = 'waiting'
ORDER BY d.created_at;

-- name: CountWaitingDependencyRequests :one
SELECT count(*) FROM dependency_requests WHERE status = 'waiting';

-- name: LatestFetchedDependencyRequest :one
-- The repository's last request that fetched cleanly: runs repeat it before their agent starts.
SELECT * FROM dependency_requests
WHERE repo_id = @repo_id AND status IN ('ready', 'delivered') AND exit_code = 0
ORDER BY created_at DESC LIMIT 1;

-- name: PersonDependencyRequestsForRun :one
-- Requests of the run that a person decides, or decided: the run's change waits for them. Not
-- one an approved command replaced when the run then asked with that command itself: it has
-- what it needed.
SELECT count(*) FROM dependency_requests d
WHERE d.run_id = @run_id AND NOT d.replay AND (d.status = 'waiting' OR d.decided_by IS NOT NULL)
  AND NOT (d.status = 'replaced' AND EXISTS (
    SELECT 1 FROM dependency_requests r JOIN dependency_requests own ON own.command = r.command
    WHERE r.id = d.replaced_by AND own.run_id = d.run_id AND own.automatic AND own.created_at > d.created_at
      AND own.status IN ('approved', 'fetching', 'ready', 'delivered')));

-- name: UnsettledDependencyRequestsForRun :one
-- Requests of the run whose decision or fetch is still out. One a person's approval replaced
-- waits for the fetch of the request that replaced it.
SELECT count(*) FROM dependency_requests d
WHERE d.run_id = @run_id AND (d.status IN ('checking', 'waiting', 'approved', 'fetching')
  OR (d.status = 'replaced' AND d.decided_by IS NOT NULL AND EXISTS (
    SELECT 1 FROM dependency_requests r WHERE r.id = d.replaced_by AND r.status IN ('approved', 'fetching'))));

-- name: DecidedDependencyRequestsForRun :many
-- What people decided on the run's requests, for the run that continues it. For a request that
-- an approved command replaced: that command, its files, and how its fetch ended.
SELECT d.*, coalesce(u.display_name, '')::text AS decided_by_name,
  coalesce(r.command, '')::text AS replaced_by_command, coalesce(r.paths, '{}')::text[] AS replaced_by_paths,
  coalesce(r.status, '')::text AS replaced_by_status, r.exit_code AS replaced_by_exit_code
FROM dependency_requests d LEFT JOIN users u ON u.id = d.decided_by
  LEFT JOIN dependency_requests r ON r.id = d.replaced_by
WHERE d.run_id = @run_id AND d.decided_by IS NOT NULL
ORDER BY d.created_at;
