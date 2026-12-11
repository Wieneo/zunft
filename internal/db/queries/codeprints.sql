-- name: SaveCodePrint :exec
INSERT INTO code_prints (repo_id, commit_sha, shingles, count)
VALUES (@repo_id, @commit_sha, @shingles, @count)
ON CONFLICT (repo_id) DO UPDATE SET commit_sha = excluded.commit_sha, shingles = excluded.shingles, count = excluded.count, built_at = now();

-- name: CodePrintCommit :one
SELECT commit_sha FROM code_prints WHERE repo_id = @repo_id;

-- name: ListCodePrintCommits :many
SELECT p.repo_id, p.commit_sha, r.name AS repo_name FROM code_prints p JOIN repos r ON r.id = p.repo_id;

-- name: GetCodePrint :one
SELECT shingles FROM code_prints WHERE repo_id = @repo_id;
