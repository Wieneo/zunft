-- name: InsertDesign :one
INSERT INTO designs (case_id, repo_id, title, ask, finding_id, status, created_by, follow_up_of)
VALUES (@case_id, @repo_id, @title, @ask, @finding_id, 'drafting', @created_by, @follow_up_of)
RETURNING *;

-- name: CaseCoversRepo :one
-- Whether a case has work in a repository already: a ticket there, or a design for it that isn't
-- through. What a ticket then says that repository needs is most likely that work.
SELECT (EXISTS (SELECT 1 FROM work_items wi WHERE wi.case_id = @case_id AND wi.repo_id = @repo_id)
	OR EXISTS (SELECT 1 FROM designs d WHERE d.case_id = @case_id AND d.repo_id = @repo_id
		AND d.status IN ('drafting', 'proposed')))::bool;

-- name: GetDesign :one
SELECT * FROM designs WHERE id = @id;

-- name: LockDesign :one
SELECT * FROM designs WHERE id = @id FOR UPDATE;

-- name: DesignsForCase :many
-- A case's designs, newest first: its plan, and the follow-ups for what another repository
-- needed (D112).
SELECT * FROM designs WHERE case_id = @case_id ORDER BY created_at DESC, id;

-- name: CountDesignsForCase :one
SELECT count(*) FROM designs WHERE case_id = @case_id;

-- name: SetDesignStatus :exec
UPDATE designs SET status = @status WHERE id = @id;

-- name: ApproveDesign :one
UPDATE designs SET status = 'approved', decided_by = @decided_by, decided_at = now(), chosen = @chosen
WHERE id = @id AND status = 'proposed'
RETURNING *;

-- name: RunsForDesign :many
SELECT * FROM runs WHERE design_id = @design_id ORDER BY created_at DESC;

-- name: InsertDesignVersion :one
INSERT INTO design_versions (design_id, run_id, version, summary, options, recommended, risks, tickets)
VALUES (@design_id, @run_id, (SELECT coalesce(max(version), 0) + 1 FROM design_versions WHERE design_id = @design_id),
	@summary, @options, @recommended, @risks, @tickets)
RETURNING *;

-- name: DesignVersions :many
SELECT * FROM design_versions WHERE design_id = @design_id ORDER BY version DESC;

-- name: DesignVersionForRun :one
SELECT * FROM design_versions WHERE run_id = @run_id;

-- name: CheckDesignVersion :exec
-- Zunft checked the evidence: the options with each quote found or not.
UPDATE design_versions SET options = @options, checked = true WHERE id = @id;

-- name: SetDesignFeedback :exec
UPDATE design_versions SET feedback = @feedback, feedback_by = @feedback_by, feedback_at = now() WHERE id = @id;

-- name: CountProposedDesigns :one
SELECT count(*) FROM designs WHERE status = 'proposed';

-- name: GetDesignVersionByID :one
SELECT * FROM design_versions WHERE id = @id;

-- name: GetFindingBrief :one
SELECT title, severity, domain, explanation, fix FROM findings WHERE id = @id;
