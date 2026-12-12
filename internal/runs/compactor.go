package runs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zunft/internal/core"
	"zunft/internal/db/dbq"
)

// The Compactor (D90): runs that check a repository's open findings against the repositories
// related to it, which they may read whole through the git proxy, and judge each finding: it
// holds, it's handled in a related repository, or they couldn't tell.

// Compaction is one check of a repository's findings.
type Compaction struct {
	ID         uuid.UUID   `json:"id"`
	RepoID     uuid.UUID   `json:"repoId"`
	RunID      *uuid.UUID  `json:"runId"`
	Status     string      `json:"status" enum:"queued,running,done,failed"`
	Commit     string      `json:"commit"`
	ContextKey string      `json:"contextKey" doc:"The neighbourhood it was made in: the neighbours, their commits and the links"`
	Findings   []uuid.UUID `json:"findings" doc:"The findings it checks"`
	Reported   []Judged    `json:"reported"`
	Note       string      `json:"note"`
	Error      string      `json:"error"`
	CreatedAt  time.Time   `json:"createdAt"`
	FinishedAt *time.Time  `json:"finishedAt"`
}

// Judged is what a Compactor run said about one finding, unchecked until the run ends.
type Judged struct {
	Finding uuid.UUID `json:"finding"`
	Verdict string    `json:"verdict"`
	Reason  string    `json:"reason"`
	Repo    string    `json:"repo,omitempty"`
	Path    string    `json:"path,omitempty"`
	Line    int       `json:"line,omitempty"`
}

// ReadRepo is a repository a Compactor run may read besides its own.
type ReadRepo struct {
	ID       uuid.UUID `json:"id"`
	Name     string    `json:"name"`
	HeadSha  string    `json:"headSha"`
	Relation string    `json:"relation" doc:"How it's related to the run's repository"`
}

// MaxCompactionFindings is the most findings one Compactor run checks.
const MaxCompactionFindings = 15

var compactorActor = core.Actor{Kind: "system", ID: RoleCompactor, Name: "Compactor"}

// compactorLockKey identifies the advisory lock that serialises starting Compactor runs.
const compactorLockKey int64 = 0x7a756e6674636d70 // "zunftcmp"

func compactionFrom(c dbq.Compaction) Compaction {
	out := Compaction{
		ID: c.ID, RepoID: c.RepoID, RunID: c.RunID, Status: c.Status, Commit: c.CommitSha, ContextKey: c.ContextKey,
		Findings: c.Findings, Reported: []Judged{}, Note: c.Note, Error: c.Error, CreatedAt: c.CreatedAt, FinishedAt: c.FinishedAt,
	}
	_ = json.Unmarshal(c.Reported, &out.Reported)
	if out.Findings == nil {
		out.Findings = []uuid.UUID{}
	}
	return out
}

// CompactionStart is a check to start: of which findings, with which repositories to read.
type CompactionStart struct {
	Repo     uuid.UUID
	Queued   *uuid.UUID // a check queued by hand, to start now
	Findings []uuid.UUID
	Reads    []ReadRepo
	Key      string
}

// StartCompaction starts a Compactor run if fewer than the parallel limit run. It reports
// whether it started one.
func (s *Service) StartCompaction(ctx context.Context, in CompactionStart) (bool, error) {
	if s.roleOff(RoleCompactor) {
		return false, nil
	}
	if len(in.Findings) == 0 || len(in.Findings) > MaxCompactionFindings {
		return false, fmt.Errorf("a check needs 1 to %d findings, not %d", MaxCompactionFindings, len(in.Findings))
	}
	started := false
	err := s.inTx(ctx, func(tx pgx.Tx, q *dbq.Queries) error {
		if err := q.LockAuditStarts(ctx, compactorLockKey); err != nil {
			return err
		}
		running, err := q.RunningCompactions(ctx)
		if err != nil || int(running) >= max(s.cfg.CompactorParallel, 1) {
			return err
		}
		r, err := q.GetRepo(ctx, in.Repo)
		if err != nil {
			return notFound(err)
		}
		if in.Queued == nil {
			if n, err := q.ActiveCompactionForRepo(ctx, in.Repo); err != nil || n > 0 {
				return err
			}
		}
		run, err := s.queueRun(ctx, tx, q, newRun{kind: KindCompaction, repo: r.ID})
		if err != nil {
			return err
		}
		if in.Queued != nil {
			err = q.StartCompaction(ctx, dbq.StartCompactionParams{ID: *in.Queued, RunID: &run.ID, CommitSha: r.HeadSha, ContextKey: in.Key, Findings: in.Findings})
		} else {
			var c dbq.Compaction
			c, err = q.InsertCompaction(ctx, dbq.InsertCompactionParams{RepoID: r.ID, Status: "running", CommitSha: r.HeadSha, ContextKey: in.Key, Findings: in.Findings})
			if err == nil {
				err = q.StartCompaction(ctx, dbq.StartCompactionParams{ID: c.ID, RunID: &run.ID, CommitSha: r.HeadSha, ContextKey: in.Key, Findings: in.Findings})
			}
		}
		if err != nil {
			return err
		}
		names := make([]string, 0, len(in.Reads))
		for _, rr := range in.Reads {
			if err := q.InsertRunRepo(ctx, dbq.InsertRunRepoParams{RunID: run.ID, RepoID: rr.ID, Relation: rr.Relation}); err != nil {
				return err
			}
			names = append(names, rr.Name)
		}
		if err := core.WriteAudit(ctx, q, compactorActor, "run.start", run.ID.String(), map[string]any{
			"role": RoleCompactor, "repo": r.Name, "commit": r.HeadSha, "findings": len(in.Findings), "mayRead": names,
		}); err != nil {
			return err
		}
		started = true
		return nil
	})
	return started, err
}

// QueueCompaction queues a check of a repository's findings by hand ("Check now"); the
// Compactor's sweep starts it first, when a slot is free.
func (s *Service) QueueCompaction(ctx context.Context, by core.User, repoID uuid.UUID) (Compaction, error) {
	if s.roleOff(RoleCompactor) {
		return Compaction{}, s.offErr(RoleCompactor)
	}
	var out Compaction
	err := s.inTx(ctx, func(tx pgx.Tx, q *dbq.Queries) error {
		if err := q.LockAuditStarts(ctx, compactorLockKey); err != nil {
			return err
		}
		r, err := q.GetRepo(ctx, repoID)
		if err != nil {
			return notFound(err)
		}
		if r.ArchivedAt != nil {
			return core.Invalid("The repository is archived.")
		}
		if n, err := q.ActiveCompactionForRepo(ctx, repoID); err != nil {
			return err
		} else if n > 0 {
			return core.Invalid("A check of this repository's findings is queued or running.")
		}
		c, err := q.InsertCompaction(ctx, dbq.InsertCompactionParams{RepoID: r.ID, Status: "queued", CommitSha: r.HeadSha, Findings: []uuid.UUID{}, RequestedBy: &by.ID})
		if err != nil {
			return err
		}
		out = compactionFrom(c)
		return core.WriteAudit(ctx, q, core.UserActor(by), "compaction.request", c.ID.String(), map[string]any{"repo": r.Name})
	})
	return out, err
}

// QueuedCompactions lists the checks queued by hand, oldest first.
func (s *Service) QueuedCompactions(ctx context.Context) ([]Compaction, error) {
	rows, err := s.q.QueuedCompactions(ctx)
	out := make([]Compaction, len(rows))
	for i, c := range rows {
		out[i] = compactionFrom(c)
	}
	return out, err
}

// ActiveCompaction reports whether a check of the repository is queued or running.
func (s *Service) ActiveCompaction(ctx context.Context, repoID uuid.UUID) (bool, error) {
	n, err := s.q.ActiveCompactionForRepo(ctx, repoID)
	return n > 0, err
}

// CompactionFailures says how often checks of a repository in a neighbourhood failed, and when
// the last one ended.
func (s *Service) CompactionFailures(ctx context.Context, repoID uuid.UUID, key string) (int, time.Time, error) {
	r, err := s.q.FailedCompactions(ctx, dbq.FailedCompactionsParams{RepoID: repoID, ContextKey: key})
	return int(r.Failures), r.LastFailed, err
}

// LatestCompaction returns a repository's newest check, nil without one.
func (s *Service) LatestCompaction(ctx context.Context, repoID uuid.UUID) (*Compaction, error) {
	rows, err := s.q.RepoCompactions(ctx, dbq.RepoCompactionsParams{RepoID: repoID, MaxRows: 1})
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	c := compactionFrom(rows[0])
	return &c, nil
}

func (s *Service) CompactionOfRun(ctx context.Context, runID uuid.UUID) (Compaction, error) {
	c, err := s.q.CompactionForRun(ctx, &runID)
	return compactionFrom(c), notFound(err)
}

// CompleteCompaction ends a check: done, or failed with the reason.
func (s *Service) CompleteCompaction(ctx context.Context, id uuid.UUID, done bool, reason string) error {
	status := "done"
	if !done {
		status = "failed"
	}
	return s.q.CompleteCompaction(ctx, dbq.CompleteCompactionParams{ID: id, Status: status, Error: reason})
}

func (s *Service) FailOrphanedCompactions(ctx context.Context) (int, error) {
	n, err := s.q.FailOrphanedCompactions(ctx)
	return int(n), err
}

// RunReads lists the repositories a run may read besides its own: those that call or use its
// repository first.
func (s *Service) RunReads(ctx context.Context, runID uuid.UUID) ([]ReadRepo, error) {
	rows, err := s.q.RunRepos(ctx, runID)
	out := make([]ReadRepo, len(rows))
	for i, r := range rows {
		out[i] = ReadRepo{ID: r.RepoID, Name: r.Name, HeadSha: r.HeadSha, Relation: r.Relation}
	}
	caller := func(r ReadRepo) int {
		if strings.HasPrefix(r.Relation, "calls this repository") || strings.HasPrefix(r.Relation, "uses this repository") {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(out, func(a, b ReadRepo) int { return caller(a) - caller(b) })
	return out, err
}

// MayFetch reports whether a run may fetch a repository through the git proxy: its own, or one
// its briefing names (D90, D91).
func (s *Service) MayFetch(ctx context.Context, run Run, repoID uuid.UUID) (bool, error) {
	if repoID == run.RepoID {
		return true, nil
	}
	return s.q.RunMayFetch(ctx, dbq.RunMayFetchParams{RunID: run.ID, RepoID: repoID})
}

// RecordFetch notes in a run's transcript and the audit log that it fetched another repository.
func (s *Service) RecordFetch(ctx context.Context, run Run, repo Repo) error {
	s.Note(ctx, run.ID, "Fetched "+repo.Name+" through the git proxy.")
	actor := core.Actor{Kind: "system", ID: run.Role, Name: RoleName(run.Role)}
	return core.WriteAudit(ctx, s.q, actor, "run.fetch", run.ID.String(), map[string]any{"repo": repo.Name})
}

// JudgeFinding records a Compactor run's judgement of one of its findings: by its ID, or the
// first 8 characters of it. A later judgement of the same finding replaces an earlier one.
func (s *Service) JudgeFinding(ctx context.Context, run Run, j Judged, ref string) (Judged, error) {
	if run.Role != RoleCompactor {
		return Judged{}, core.Forbidden("Only Compactor runs judge findings.")
	}
	c, err := s.q.CompactionForRun(ctx, &run.ID)
	if err != nil {
		return Judged{}, notFound(err)
	}
	ref = strings.ToLower(strings.TrimSpace(ref))
	var match []uuid.UUID
	for _, id := range c.Findings {
		if len(ref) >= 8 && strings.HasPrefix(id.String(), ref) {
			match = append(match, id)
		}
	}
	var problems []string
	if len(match) != 1 {
		problems = append(problems, "finding: use an ID from your briefing's list")
	} else {
		j.Finding = match[0]
	}
	j.Reason = strings.TrimSpace(j.Reason)
	if n := len(j.Reason); n < 10 || n > 800 {
		problems = append(problems, "reason: 10 to 800 characters, what you saw")
	}
	switch j.Verdict {
	case "holds", "unsure":
		j.Repo, j.Path, j.Line = "", "", 0
	case "elsewhere":
		reads, err := s.RunReads(ctx, run.ID)
		if err != nil {
			return Judged{}, err
		}
		known := false
		for _, r := range reads {
			if strings.EqualFold(r.Name, strings.TrimSpace(j.Repo)) {
				j.Repo, known = r.Name, true
			}
		}
		if !known {
			problems = append(problems, "repo: one of the related repositories from your briefing")
		}
		j.Path = strings.TrimPrefix(strings.TrimSpace(j.Path), "./")
		if j.Path == "" || path.IsAbs(j.Path) || strings.HasPrefix(path.Clean(j.Path), "..") {
			problems = append(problems, "path: the file in that repository, from its root")
		}
		if j.Line < 1 {
			problems = append(problems, "line: the line that shows it, from 1")
		}
	default:
		problems = append(problems, "verdict: holds, elsewhere or unsure")
	}
	if len(problems) > 0 {
		return Judged{}, core.Invalid(strings.Join(problems, "; ") + ".")
	}
	raw, _ := json.Marshal(j)
	if _, err := s.q.AppendCompactionJudgement(ctx, dbq.AppendCompactionJudgementParams{RunID: &run.ID, Judgement: raw}); errors.Is(err, pgx.ErrNoRows) {
		return Judged{}, core.Invalid("The check isn't running anymore.")
	} else if err != nil {
		return Judged{}, err
	}
	return j, nil
}

// SubmitCompaction ends a Compactor run: what it checked. A run submits once.
func (s *Service) SubmitCompaction(ctx context.Context, run Run, note string) error {
	if run.Role != RoleCompactor {
		return core.Forbidden("Only Compactor runs submit checks.")
	}
	note = strings.TrimSpace(note)
	if n := len(note); n < 20 || n > 2000 {
		return core.Invalid("note must be 20 to 2000 characters: what you checked.")
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		n, err := q.MarkRunSubmitted(ctx, run.ID)
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrAlreadySubmitted
		}
		return q.SetCompactionNote(ctx, dbq.SetCompactionNoteParams{RunID: &run.ID, Note: note})
	})
}

// compactionChange is the commit whose findings a Compactor run checks.
func (s *Service) compactionChange(ctx context.Context, run Run, _ Repo) (string, string, error) {
	c, err := s.q.CompactionForRun(ctx, &run.ID)
	return c.CommitSha, c.CommitSha, err
}

// briefCompaction fills a Compactor run's briefing: the findings to check, and the related
// repositories with how to fetch each.
func (s *Service) briefCompaction(ctx context.Context, run Run, repo Repo, b *draft) error {
	b.Title = "Findings of " + repo.Name + " against related repositories"
	b.vars["Commit"], b.vars["DefaultBranch"] = b.Base, repo.DefaultBranch
	c, err := s.CompactionOfRun(ctx, run.ID)
	if err != nil {
		return err
	}
	rows, err := s.q.FindingsByID(ctx, c.Findings)
	if err != nil {
		return err
	}
	// The places engineers rejected: they said the finding holds (D94).
	keptRows, err := s.q.KeptJudgements(ctx, c.Findings)
	if err != nil {
		return err
	}
	rejected := map[uuid.UUID][]string{}
	for _, k := range keptRows {
		var ev struct {
			Repo string `json:"repo"`
			Path string `json:"path"`
			Line int    `json:"line"`
		}
		if json.Unmarshal(k.Evidence, &ev) == nil && ev.Path != "" {
			rejected[k.FindingID] = append(rejected[k.FindingID], fmt.Sprintf("%s %s:%d", ev.Repo, ev.Path, ev.Line))
		}
	}
	var list strings.Builder
	for _, f := range rows {
		var ev []struct {
			Path string `json:"path"`
			Line int    `json:"line"`
		}
		_ = json.Unmarshal(f.Evidence, &ev)
		where := ""
		if len(ev) > 0 && ev[0].Path != "" {
			where = fmt.Sprintf(" (%s:%d)", ev[0].Path, ev[0].Line)
		}
		why := strings.Join(strings.Fields(f.Explanation), " ")
		if r := []rune(why); len(r) > 400 {
			why = string(r[:400]) + "…"
		}
		fmt.Fprintf(&list, "- %s [%s, %s] %s%s\n  %s\n", f.ID.String()[:8], f.Severity, strings.TrimPrefix(f.Detector, "auditor:"), f.Title, where, why)
		if r := rejected[f.ID]; len(r) > 0 {
			fmt.Fprintf(&list, "  An engineer said it still holds, against %s: judge `elsewhere` only with another place that handles it.\n", strings.Join(r, " and "))
		}
	}
	b.vars["Findings"] = strings.TrimRight(list.String(), "\n")

	b.vars["Neighbours"], err = s.readsText(ctx, run.ID)
	return err
}

// readsText lists the repositories a run may read besides its own, for its briefing: how each is
// related, its purpose, and where the runner checked it out.
func (s *Service) readsText(ctx context.Context, runID uuid.UUID) (string, error) {
	reads, err := s.RunReads(ctx, runID)
	if err != nil || len(reads) == 0 {
		return "", err
	}
	sums, err := s.SummaryOverview(ctx)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, r := range reads {
		fmt.Fprintf(&b, "- %s: %s", r.Name, r.Relation)
		if sum, ok := sums[r.ID]; ok && sum.Fields != nil && sum.Fields.Purpose != "" {
			p := strings.Join(strings.Fields(sum.Fields.Purpose), " ")
			if rr := []rune(p); len(rr) > 200 {
				p = string(rr[:200]) + "…"
			}
			fmt.Fprintf(&b, ". %s", p)
		}
		fmt.Fprintf(&b, "\n  Checked out at `../neighbours/%s`.\n", r.Name)
	}
	return strings.TrimRight(b.String(), "\n"), nil
}
