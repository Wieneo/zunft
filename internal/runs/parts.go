package runs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zunft/internal/core"
	"zunft/internal/db/dbq"
)

// Several repositories (D92): an Engineer run may change the repositories related to its ticket's
// on the map, which it has checked out next to its own (D91). The runner uploads each one it
// committed in as a part of the change set; Zunft checks each, and one ack pushes them all.

// ChangeSetRepo is a change set's part in another repository than its ticket's.
type ChangeSetRepo struct {
	RepoID     uuid.UUID `json:"repoId"`
	Repo       string    `json:"repo"`
	Branch     string    `json:"branch"`
	BaseSHA    string    `json:"baseSha"`
	HeadSHA    string    `json:"headSha"`
	BundleSize int       `json:"bundleSize"`
	Files      []File    `json:"files"`
	Checks     []Check   `json:"checks"`
	// The diff, only where one change set is shown.
	Diff string `json:"diff,omitempty"`
}

// RepoUpload is a change in another repository that a run uploads with its own.
type RepoUpload struct {
	Repo    string `json:"repo"`
	Branch  string `json:"branch"`
	BaseSHA string `json:"baseSha"`
	HeadSHA string `json:"headSha"`
	Bundle  []byte `json:"-"`
}

// RepoToCheck is a part with its repository and bundle, for the worker's checks and the push.
type RepoToCheck struct {
	Repo   Repo
	Part   ChangeSetRepo
	Bundle []byte
}

// RepoPart is a change in another repository that a run starts from: the change it continues, or
// the change QA reviews. The runner puts its commits on the branch in the repository's checkout.
type RepoPart struct {
	Repo   string `json:"repo"`
	Branch string `json:"branch"`
	Base   string `json:"base"`
	Head   string `json:"head"`
}

func (s *Service) changeSetRepos(ctx context.Context, id uuid.UUID) ([]ChangeSetRepo, error) {
	rows, err := s.q.ChangeSetRepos(ctx, id)
	if err != nil {
		return nil, err
	}
	out := make([]ChangeSetRepo, len(rows))
	for i, r := range rows {
		p := ChangeSetRepo{
			RepoID: r.RepoID, Repo: r.RepoName, Branch: r.Branch, BaseSHA: r.BaseSha, HeadSHA: r.HeadSha,
			BundleSize: int(r.BundleSize), Files: []File{}, Checks: []Check{},
		}
		_ = json.Unmarshal(r.Files, &p.Files)
		_ = json.Unmarshal(r.Checks, &p.Checks)
		out[i] = p
	}
	return out, nil
}

// RecordRepoCheck stores the checks of a change set's part; FinishCheck then decides on the whole.
func (s *Service) RecordRepoCheck(ctx context.Context, id, repo uuid.UUID, checks []Check, files []File, diff string) error {
	if files == nil {
		files = []File{}
	}
	fb, _ := json.Marshal(files)
	cb, _ := json.Marshal(checks)
	return s.inTx(ctx, func(_ pgx.Tx, q *dbq.Queries) error {
		if err := q.FinishChangeSetRepoCheck(ctx, dbq.FinishChangeSetRepoCheckParams{ChangeSetID: id, RepoID: repo, Files: fb, Checks: cb}); err != nil || diff == "" {
			return err
		}
		return q.SetChangeSetRepoDiff(ctx, dbq.SetChangeSetRepoDiffParams{ChangeSetID: id, RepoID: repo, Diff: diff})
	})
}

// partsOf is what a run starting from a change set needs about its parts.
func (s *Service) partsOf(ctx context.Context, id uuid.UUID) ([]RepoPart, error) {
	rs, err := s.changeSetRepos(ctx, id)
	if err != nil {
		return nil, err
	}
	var out []RepoPart
	for _, r := range rs {
		out = append(out, RepoPart{Repo: r.Repo, Branch: r.Branch, Base: r.BaseSHA, Head: r.HeadSHA})
	}
	return out, nil
}

// partBundle is a part's bundle, by its repository's name.
func (s *Service) partBundle(ctx context.Context, id uuid.UUID, repo string) (ChangeSetRepo, []byte, error) {
	rs, err := s.changeSetRepos(ctx, id)
	if err != nil {
		return ChangeSetRepo{}, nil, err
	}
	for _, r := range rs {
		if r.Repo == repo {
			b, err := s.q.ChangeSetRepoBundle(ctx, dbq.ChangeSetRepoBundleParams{ChangeSetID: id, RepoID: r.RepoID})
			return r, b, err
		}
	}
	return ChangeSetRepo{}, nil, pgx.ErrNoRows
}

// checkRepoUploads checks the other repositories' changes a run uploads: each a repository the
// run may read (its neighbours on the map), once, on the run's branch, with both commits.
func (s *Service) checkRepoUploads(ctx context.Context, run Run, wi dbq.WorkItem, ups []RepoUpload) (map[string]uuid.UUID, error) {
	if len(ups) == 0 {
		return nil, nil
	}
	reads, err := s.RunReads(ctx, run.ID)
	if err != nil {
		return nil, err
	}
	may := map[string]uuid.UUID{}
	for _, r := range reads {
		may[r.Name] = r.ID
	}
	want := BranchName(wi.ID, wi.Title)
	ids := map[string]uuid.UUID{}
	for _, u := range ups {
		id, ok := may[u.Repo]
		switch {
		case !ok:
			return nil, core.Invalid(fmt.Sprintf("The run may change only the repositories related to its own; %s isn't one of them.", u.Repo))
		case ids[u.Repo] != uuid.Nil:
			return nil, core.Invalid(u.Repo + " is in the upload twice.")
		case len(u.Bundle) == 0:
			return nil, core.Invalid(u.Repo + " has no bundle.")
		case !sha.MatchString(u.BaseSHA) || !sha.MatchString(u.HeadSHA):
			return nil, core.Invalid(u.Repo + ": a bundle needs both commits.")
		case u.Branch != want:
			return nil, core.Invalid(fmt.Sprintf("%s: the bundle's branch must be %s.", u.Repo, want))
		}
		ids[u.Repo] = id
	}
	return ids, nil
}

// reposText names the change's other repositories for QA's briefing.
func reposText(parts []RepoPart) string {
	var b strings.Builder
	for _, p := range parts {
		fmt.Fprintf(&b, "- %s, checked out in `../neighbours/%s` with the change on HEAD: `git -C ../neighbours/%s diff zunft-base...HEAD`\n", p.Repo, p.Repo, p.Repo)
	}
	return strings.TrimRight(b.String(), "\n")
}

// partsFor is the parts a run starts from: those of the change it continues, or of the change QA
// reviews.
func (s *Service) partsFor(ctx context.Context, run Run) ([]RepoPart, error) {
	switch {
	case run.ChangeSetID != nil:
		return s.partsOf(ctx, *run.ChangeSetID)
	case run.ContinuesRunID != nil:
		cs, err := s.q.ChangeSetForRun(ctx, *run.ContinuesRunID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		return s.partsOf(ctx, cs.ID)
	}
	return nil, nil
}
