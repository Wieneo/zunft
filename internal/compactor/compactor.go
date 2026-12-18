// Package compactor is the Compactor's work (D90): it checks a repository's open findings against
// the repositories related to it on the map (D87), which its runs may read whole, and proposes to
// dismiss the ones a related repository handles. Engineers confirm before anything is dismissed.
// The checks and what its runs submit are in compactions.go; planning which findings to check
// and recording a run's judgements are here.
package compactor

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"zunft/internal/audit"
	"zunft/internal/core"
	"zunft/internal/enum"
	"zunft/internal/findings"
	"zunft/internal/relations"
	"zunft/internal/repocache"
	"zunft/internal/runs"
)

// Categories are the kinds of finding another repository may handle. A race or a missing test
// lives in the code itself.
var Categories = []string{"security", "reliability", "operations", "configuration"}

// Planner decides what the Compactor checks: which of a repository's open findings a related
// repository could handle, and which repositories a run reads for them. It needs the map of
// repositories and the findings, which build on runs.
type Planner struct {
	Compactor *Service
	Relations *relations.Service
	Findings  *findings.Store
	// Retry is when a failed check of the same neighbourhood is tried again (D86).
	Retry runs.Retry
	Log   *slog.Logger
}

// plan is a check to start: the findings that need judging, and the repositories to read.
type plan struct {
	findings []uuid.UUID
	reads    []runs.ReadRepo
	key      string
}

// Key names a neighbourhood: the neighbours, their commits and how they're related. A finding
// judged in one neighbourhood is checked again only in another, unless an engineer kept it (D94).
func Key(ns []relations.Neighbour) string {
	parts := make([]string, len(ns))
	for i, n := range ns {
		parts[i] = fmt.Sprintf("%s@%s %s %v", n.ID, n.HeadSha, n.Relation, n.Unconfirmed)
	}
	slices.Sort(parts)
	sum := sha256.Sum256([]byte(strings.Join(parts, "\n")))
	return hex.EncodeToString(sum[:12])
}

// planFor works out what a check of a repository would cover. all: every open finding of the
// categories ("Check now"); otherwise only those not judged in this neighbourhood and never kept
// by an engineer (D94). A finding whose "handled elsewhere" waits for an engineer is left out
// either way.
func (c *Planner) planFor(ctx context.Context, repo uuid.UUID, ns []relations.Neighbour, all bool) (plan, error) {
	if len(ns) == 0 {
		return plan{}, nil
	}
	open, err := c.Findings.OpenInRepo(ctx, repo)
	if err != nil {
		return plan{}, err
	}
	ids := make([]uuid.UUID, len(open))
	for i, f := range open {
		ids[i] = f.ID
	}
	kept, err := c.Findings.Kept(ctx, ids)
	if err != nil {
		return plan{}, err
	}
	p := plan{key: Key(ns)}
	var due []findings.Finding
	for _, f := range open {
		if !slices.Contains(Categories, strings.TrimPrefix(f.Detector, "auditor:")) {
			continue
		}
		if j := f.Judgement; j != nil && j.Status == "pending" {
			continue
		}
		if _, ok := kept[f.ID]; !all && (ok || (f.Judgement != nil && f.Judgement.ContextKey == p.key)) {
			continue
		}
		due = append(due, f)
	}
	rank := map[string]int{"high": 0, "medium": 1, "low": 2}
	slices.SortStableFunc(due, func(a, b findings.Finding) int {
		return cmp.Or(rank[a.Severity]-rank[b.Severity], a.FirstSeen.Compare(b.FirstSeen))
	})
	for _, f := range due[:min(len(due), MaxCompactionFindings)] {
		p.findings = append(p.findings, f.ID)
	}
	for _, n := range ns {
		rel := n.Relation
		if n.Unconfirmed {
			rel += " (unconfirmed)"
		}
		p.reads = append(p.reads, runs.ReadRepo{ID: n.ID, Name: n.Name, HeadSha: n.HeadSha, Relation: rel})
	}
	return p, nil
}

// Sweep starts checks while slots are free: the ones queued by hand first, then repositories with
// findings not judged in their current neighbourhood. It returns how many it started.
func (c *Planner) Sweep(ctx context.Context) (int, error) {
	if n, err := c.Compactor.FailOrphanedCompactions(ctx); err != nil {
		return 0, err
	} else if n > 0 {
		c.Log.Info("compactor: checks ended without being recorded", "count", n)
	}
	hoods, err := c.Relations.Neighbours(ctx)
	if err != nil {
		return 0, err
	}
	started := 0
	queued, err := c.Compactor.QueuedCompactions(ctx)
	if err != nil {
		return 0, err
	}
	for _, q := range queued {
		p, err := c.planFor(ctx, q.RepoID, hoods[q.RepoID], true)
		if err != nil {
			return started, err
		}
		if len(p.findings) == 0 {
			reason := "Nothing to check: no open finding that a related repository could handle."
			if len(hoods[q.RepoID]) == 0 {
				reason = "Nothing to check: the repository has no related repositories on the map."
			}
			if err := c.Compactor.CompleteCompaction(ctx, q.ID, true, reason); err != nil {
				return started, err
			}
			continue
		}
		id := q.ID
		ok, err := c.Compactor.StartCompaction(ctx, CompactionStart{Repo: q.RepoID, Queued: &id, Findings: p.findings, Reads: p.reads, Key: p.key})
		if err != nil || !ok {
			return started, err
		}
		started++
	}
	repos := make([]uuid.UUID, 0, len(hoods))
	for id := range hoods {
		repos = append(repos, id)
	}
	slices.SortFunc(repos, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
	for _, repo := range repos {
		if active, err := c.Compactor.ActiveCompaction(ctx, repo); err != nil || active {
			if err != nil {
				return started, err
			}
			continue
		}
		p, err := c.planFor(ctx, repo, hoods[repo], false)
		if err != nil {
			return started, err
		}
		if len(p.findings) == 0 {
			continue
		}
		// After a failure in this neighbourhood: again after Retry.After, at most Retry.Times.
		failures, last, err := c.Compactor.CompactionFailures(ctx, repo, p.key)
		if err != nil {
			return started, err
		}
		if failures > 0 && (failures > c.Retry.Times || time.Since(last) < c.Retry.After) {
			continue
		}
		ok, err := c.Compactor.StartCompaction(ctx, CompactionStart{Repo: repo, Findings: p.findings, Reads: p.reads, Key: p.key})
		if err != nil || !ok {
			return started, err
		}
		started++
	}
	return started, nil
}

// CheckNow queues a check of a repository's findings by hand and starts it if a slot is free.
// Every open finding of the categories is checked, judged before or not.
func (c *Planner) CheckNow(ctx context.Context, by core.User, repo uuid.UUID) (Compaction, error) {
	q, err := c.Compactor.QueueCompaction(ctx, by, repo)
	if err != nil {
		return q, err
	}
	if _, err := c.Sweep(ctx); err != nil {
		return q, err
	}
	latest, err := c.Compactor.LatestCompaction(ctx, repo)
	if err != nil || latest == nil {
		return q, err
	}
	return *latest, nil
}

// Recorder records a Compactor run's judgements once it ended: "handled elsewhere" only with a
// file and line Zunft finds in that repository, otherwise as "unsure". It leaves out a finding
// that changed while the run worked, and a "handled elsewhere" that cites what an engineer
// rejected (D94).
type Recorder struct {
	Compactor *Service
	Runs      *runs.Service
	Findings  *findings.Store
	Cache     *repocache.Cache
	Log       *slog.Logger
}

// Record records the check of a Compactor run that ended; one recorded already is left alone.
func (rec *Recorder) Record(ctx context.Context, run runs.Run) error {
	c, err := rec.Compactor.CompactionOfRun(ctx, run.ID)
	if err != nil || c.Status != "running" {
		return err // recorded already
	}
	reads, err := rec.Runs.RunReads(ctx, run.ID)
	if err != nil {
		return err
	}
	byName := map[string]runs.ReadRepo{}
	for _, r := range reads {
		byName[r.Name] = r
	}
	// The last judgement of each finding counts.
	last := map[uuid.UUID]Judged{}
	for _, j := range c.Reported {
		if slices.Contains(c.Findings, j.Finding) {
			last[j.Finding] = j
		}
	}
	heads := map[string]string{} // a neighbour's fetched commit; "" when it can't be read
	lines := func(repo runs.ReadRepo, path string) ([]string, string) {
		head, ok := heads[repo.Name]
		if !ok {
			r, err := rec.Runs.Repo(ctx, repo.ID)
			if err == nil {
				head, err = rec.Cache.Sync(ctx, repocache.Repo{ID: r.ID, Remote: r.Remote, DefaultBranch: r.DefaultBranch})
			}
			if err != nil {
				rec.Log.Warn("compactor: read a neighbour", "repo", repo.Name, "err", err)
				head = ""
			}
			heads[repo.Name] = head
		}
		if head == "" {
			return nil, ""
		}
		b, err := repocache.ReadFile(ctx, rec.Cache.Path(repo.ID), head, path, 64<<20)
		if err != nil {
			return nil, head
		}
		return strings.Split(strings.TrimSuffix(string(b), "\n"), "\n"), head
	}
	kept, err := rec.Findings.Kept(ctx, c.Findings)
	if err != nil {
		return err
	}
	elsewhere, dropped, changed, rejected := 0, 0, 0, 0
	for _, id := range c.Findings {
		j, ok := last[id]
		if !ok {
			continue
		}
		f, err := rec.Findings.Get(ctx, id)
		if err != nil && !errors.Is(err, core.ErrNotFound) {
			return err
		}
		if err != nil || changedSince(f, run.CreatedAt) {
			changed++
			continue
		}
		nj := findings.NewJudgement{FindingID: id, CompactionID: c.ID, Verdict: j.Verdict, Reason: j.Reason, ContextKey: c.ContextKey}
		if j.Verdict == "elsewhere" {
			repo, known := byName[j.Repo]
			var ls []string
			var head string
			if known {
				ls, head = lines(repo, j.Path)
			}
			if ls == nil || j.Line > len(ls) {
				nj.Verdict = "unsure"
				nj.Reason = fmt.Sprintf("%s (Zunft couldn't find %s:%d in %s, so this stays unsure.)", j.Reason, j.Path, j.Line, j.Repo)
				dropped++
			} else {
				ev := findings.Evidence{Label: fmt.Sprintf("%s:%d", j.Path, j.Line), Repo: repo.Name, Path: j.Path, Line: j.Line, Commit: head}
				ev.Snippet, ev.SnippetStart = audit.Snippet(ls, j.Line)
				if slices.ContainsFunc(kept[id], func(r findings.Evidence) bool { return sameCitation(ev, r) }) {
					rejected++ // the engineer's "it holds" stands
					continue
				}
				nj.Evidence = &ev
				elsewhere++
			}
		}
		if err := rec.Findings.AddJudgement(ctx, nj); err != nil {
			return err
		}
	}
	done := run.SubmittedAt != nil
	reason := ""
	if !done {
		reason = cmp.Or(run.Error, "The run ended without submitting the check.")
	}
	rec.Log.Info("compactor: recorded", "run", run.ID, "judged", len(last), "elsewhere", elsewhere, "unchecked evidence", dropped,
		"changed meanwhile", changed, "rejected before", rejected)
	return rec.Compactor.CompleteCompaction(ctx, c.ID, done, reason)
}

// changedSince reports whether a finding changed after a check of it was planned: it isn't open
// anymore, a judgement of it waits for an engineer, or one was made or decided since.
func changedSince(f findings.Finding, planned time.Time) bool {
	if f.Status != enum.FindingNew && f.Status != enum.FindingAcknowledged {
		return true
	}
	j := f.Judgement
	return j != nil && (j.Status == "pending" || j.CreatedAt.After(planned) || (j.DecidedAt != nil && j.DecidedAt.After(planned)))
}

// sameCitation reports whether evidence cites the place an engineer rejected: the same file in
// the same repository, and the line reads the same there, wherever it moved. Without the
// line's text, the same line number counts.
func sameCitation(ev, rejected findings.Evidence) bool {
	if ev.Repo != rejected.Repo || ev.Path != rejected.Path {
		return false
	}
	a, b := citedLine(ev), citedLine(rejected)
	if a == "" || b == "" {
		return ev.Line == rejected.Line
	}
	return a == b
}

// citedLine is the text of the line evidence points at, from its snippet; "" when it's blank or
// not in the snippet.
func citedLine(ev findings.Evidence) string {
	lines := strings.Split(ev.Snippet, "\n")
	if i := ev.Line - ev.SnippetStart; ev.SnippetStart > 0 && i >= 0 && i < len(lines) {
		return strings.TrimSpace(lines[i])
	}
	return ""
}
