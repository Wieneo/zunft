package runs

import (
	"context"
	"errors"
	"regexp"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zunft/internal/core"
	"zunft/internal/db/dbq"
)

// ErrWebBudget: the run has used all its web requests.
var ErrWebBudget = errors.New("the run has used all its web requests")

// TakeWebRequest counts one web tool call against the run's budget.
func (s *Service) TakeWebRequest(ctx context.Context, runID uuid.UUID, budget int) (int, error) {
	n, err := s.q.TakeWebRequest(ctx, dbq.TakeWebRequestParams{ID: runID, Budget: int32(budget)})
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrWebBudget
	}
	return int(n), err
}

// AddWebURLs records addresses the run may fetch without building them itself.
func (s *Service) AddWebURLs(ctx context.Context, runID uuid.UUID, source string, urls []string) error {
	for _, u := range urls {
		if len(u) > 2000 || !strings.HasPrefix(u, "https://") {
			continue
		}
		if err := s.q.AddRunWebURL(ctx, dbq.AddRunWebURLParams{RunID: runID, Url: u, Source: source}); err != nil {
			return err
		}
	}
	return nil
}

// WebURLSource says where a run got an address from, if it got it from anywhere.
func (s *Service) WebURLSource(ctx context.Context, runID uuid.UUID, url string) (string, bool, error) {
	src, err := s.q.RunWebURLSource(ctx, dbq.RunWebURLSourceParams{RunID: runID, Url: url})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	return src, err == nil, err
}

// ErrTooLate: the repository's addresses are accepted only before the agent starts.
var ErrTooLate = errors.New("the repository's addresses are reported once, before the run's first model call")

// ReportRepoURLs records the addresses in the run's repository. The runner reports them after
// cloning, before the agent starts; later the agent could report its own, so they're refused.
func (s *Service) ReportRepoURLs(ctx context.Context, run Run, urls []string) error {
	n, err := s.q.CountRunWebURLs(ctx, dbq.CountRunWebURLsParams{RunID: run.ID, Source: "repo"})
	if err != nil {
		return err
	}
	if run.TokensUsed > 0 || n > 0 {
		return ErrTooLate
	}
	if len(urls) > 5000 {
		urls = urls[:5000]
	}
	return s.AddWebURLs(ctx, run.ID, "repo", urls)
}

// Audit writes what a run did to the audit log.
func (s *Service) Audit(ctx context.Context, run Run, action, target string, details map[string]any) {
	if err := core.WriteAudit(ctx, s.q, run.Actor(), action, target, details); err != nil {
		s.log.Warn("audit", "run", run.ID, "action", action, "err", err)
	}
}

var urlInText = regexp.MustCompile("https://[^\\s<>\"'`()\\[\\]{}|\\\\^]+")

// URLsIn returns the https addresses in a text, without trailing punctuation.
func URLsIn(text string) []string {
	var out []string
	seen := map[string]bool{}
	for _, u := range urlInText.FindAllString(text, -1) {
		u = strings.TrimRight(u, ".,;:!?*")
		if !seen[u] {
			seen[u] = true
			out = append(out, u)
		}
	}
	return out
}

// DocFiles are the guideline files briefings include, in this order, at most DocLimit bytes each.
var DocFiles = []string{"AGENTS.md", "CONTRIBUTING.md", "docs/CONTRIBUTING.md", ".github/CONTRIBUTING.md", "README.md"}

const DocLimit = 16 << 10

// Doc is a guideline file of a repository.
type Doc struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	Commit  string `json:"commit"`
}

// StoreDocs replaces a repository's guideline files with those at a commit.
func (s *Service) StoreDocs(ctx context.Context, repoID uuid.UUID, commit string, docs []Doc) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		if err := q.DeleteRepoDocs(ctx, repoID); err != nil {
			return err
		}
		for _, d := range docs {
			if err := q.InsertRepoDoc(ctx, dbq.InsertRepoDocParams{RepoID: repoID, Path: d.Path, Content: d.Content, CommitSha: commit}); err != nil {
				return err
			}
		}
		return nil
	})
}

// Docs returns a repository's guideline files.
func (s *Service) Docs(ctx context.Context, repoID uuid.UUID) ([]Doc, error) {
	rows, err := s.q.ListRepoDocs(ctx, repoID)
	out := make([]Doc, len(rows))
	for i, r := range rows {
		out[i] = Doc{Path: r.Path, Content: r.Content, Commit: r.CommitSha}
	}
	return out, err
}
