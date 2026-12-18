package audit

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zunft/internal/core"
	"zunft/internal/db/dbq"
	"zunft/internal/runs"
)

// The Auditor (D81) reads a repository at a commit of its default branch and reports what's
// wrong: findings with the file and line as evidence. Zunft checks the evidence once the run has
// ended and stores what holds; the run also marks open findings it saw fixed. Audits are
// scheduled like summaries: when the branch moved, at most every AuditLimits.Refresh, so many at
// once, and "Audit now" queues one first in line.

// Service holds the audits (D81) and the checks of single findings (D104): the sweep that
// starts the Auditor, and what its runs report and submit.
type Service struct {
	pool *pgxpool.Pool
	q    *dbq.Queries
	runs *runs.Service
	cfg  Config
	// neighbours: a repository's neighbours for the Auditor's briefing; nil: none.
	neighbours func(ctx context.Context, repo uuid.UUID, role string) (string, error)
}

// Config is the Auditor's settings (D81).
type Config struct {
	// TokenBudget is the model tokens an audit may use; 0: what every run may. The check of one
	// finding gets what every run gets.
	TokenBudget int
	// Timeout is the working time of an audit, and of the check of one finding.
	Timeout time.Duration
	// Parallel is how many audits are at work at once (at least 1).
	Parallel int
}

// New makes the service and registers the Auditor's kinds of run.
func New(pool *pgxpool.Pool, rs *runs.Service, cfg Config) *Service {
	s := &Service{pool: pool, q: dbq.New(pool), runs: rs, cfg: cfg}
	rs.Handle(runs.KindAudit, runs.Work{Change: s.auditChange, Brief: s.briefAudit, Again: s.auditAgain, Tokens: cfg.TokenBudget, Time: cfg.Timeout})
	rs.Handle(runs.KindFindingCheck, runs.Work{Brief: s.briefFindingCheck, Time: cfg.Timeout})
	return s
}

// WithNeighbours gives the Auditor's briefing a repository's neighbours (D87, D88): what deploys
// it, what it calls and uses, what calls it. The relations package works them out.
func (s *Service) WithNeighbours(f func(ctx context.Context, repo uuid.UUID, role string) (string, error)) {
	s.neighbours = f
}

// AuditCategories are what a finding can be about, and the domain each belongs to.
var AuditCategories = map[string]string{
	"security": "code", "reliability": "code", "performance": "code", "testing": "code",
	"maintainability": "code", "documentation": "code",
	"operations": "operations", "configuration": "operations",
	"dependencies": "architecture", "design": "architecture",
}

// AuditFinding is one finding as the Auditor reports it.
type AuditFinding struct {
	Category    string   `json:"category"`
	Severity    string   `json:"severity"`
	Title       string   `json:"title"`
	Explanation string   `json:"explanation"`
	Fix         string   `json:"fix"`
	Path        string   `json:"path"`
	Line        int      `json:"line"`
	Services    []string `json:"services,omitempty"`
}

// AuditResolution is an open finding the Auditor saw fixed.
type AuditResolution struct {
	Finding uuid.UUID `json:"finding"`
	Reason  string    `json:"reason"`
}

// MaxAuditFindings is the most findings one audit reports: the most important first.
const MaxAuditFindings = 20

// Check reports every problem of a finding at once, so the agent can fix them in one go.
func (f *AuditFinding) Check() error {
	var problems []string
	f.Category = strings.ToLower(strings.TrimSpace(f.Category))
	f.Severity = strings.ToLower(strings.TrimSpace(f.Severity))
	f.Title = strings.TrimSpace(f.Title)
	f.Explanation = strings.TrimSpace(f.Explanation)
	f.Fix = strings.TrimSpace(f.Fix)
	f.Path = strings.TrimPrefix(strings.TrimSpace(f.Path), "./")
	if _, ok := AuditCategories[f.Category]; !ok {
		problems = append(problems, "category must be one of security, reliability, performance, testing, maintainability, documentation, operations, configuration, dependencies, design")
	}
	if f.Severity != "low" && f.Severity != "medium" && f.Severity != "high" {
		problems = append(problems, "severity must be low, medium or high")
	}
	if n := len(f.Title); n < 10 || n > 150 {
		problems = append(problems, "title must be 10 to 150 characters")
	}
	if n := len(f.Explanation); n < 20 || n > 1500 {
		problems = append(problems, "explanation must be 20 to 1500 characters")
	}
	if len(f.Fix) > 1500 {
		problems = append(problems, "fix must be at most 1500 characters")
	}
	if f.Path == "" || len(f.Path) > 300 || path.IsAbs(f.Path) || strings.Contains("/"+f.Path+"/", "/../") {
		problems = append(problems, "path must be the file's path from the repository's root, e.g. cmd/api/main.go")
	}
	if f.Line < 1 {
		problems = append(problems, "line must be the line in that file that shows the problem, from 1")
	}
	if len(f.Services) > 10 {
		problems = append(problems, "at most 10 services")
	}
	if len(problems) > 0 {
		return core.Invalid("Fix these and call report_finding again: " + strings.Join(problems, "; ") + ".")
	}
	return nil
}

// ReportFinding stores a finding an Auditor run reports, unchecked until the run ends.
func (s *Service) ReportFinding(ctx context.Context, run runs.Run, f AuditFinding) (int, error) {
	if run.Role != runs.RoleAuditor {
		return 0, core.Forbidden("Only Auditor runs report findings.")
	}
	if err := f.Check(); err != nil {
		return 0, err
	}
	raw, _ := json.Marshal(f)
	n, err := s.q.AppendAuditFinding(ctx, dbq.AppendAuditFindingParams{RunID: &run.ID, Finding: raw, MaxFindings: MaxAuditFindings})
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, core.Invalid(fmt.Sprintf("You reported %d findings already, the most one audit may: submit the audit now.", MaxAuditFindings))
	}
	return int(n), err
}

// ResolveFinding records that an Auditor run saw one of the repository's open findings fixed: by
// its ID, or the first 8 characters of it.
func (s *Service) ResolveFinding(ctx context.Context, run runs.Run, ref, reason string) (uuid.UUID, error) {
	if run.Role != runs.RoleAuditor {
		return uuid.Nil, core.Forbidden("Only Auditor runs resolve findings.")
	}
	reason, ref = strings.TrimSpace(reason), strings.ToLower(strings.TrimSpace(ref))
	if n := len(reason); n < 10 || n > 500 {
		return uuid.Nil, core.Invalid("Say in 10 to 500 characters how you saw it fixed.")
	}
	open, err := s.q.OpenRepoFindings(ctx, &run.RepoID)
	if err != nil {
		return uuid.Nil, err
	}
	var match []uuid.UUID
	for _, f := range open {
		if len(ref) >= 8 && strings.HasPrefix(f.ID.String(), ref) {
			match = append(match, f.ID)
		}
	}
	if len(match) != 1 {
		return uuid.Nil, core.Invalid("No open finding of this repository with this ID; use the IDs from your briefing.")
	}
	raw, _ := json.Marshal(AuditResolution{Finding: match[0], Reason: reason})
	return match[0], s.q.AppendAuditResolution(ctx, dbq.AppendAuditResolutionParams{RunID: &run.ID, Resolution: raw})
}

// SubmitAudit ends an Auditor run: what it looked at. A run submits once.
func (s *Service) SubmitAudit(ctx context.Context, run runs.Run, note string) error {
	note = strings.TrimSpace(note)
	if n := len(note); n < 20 || n > 2000 {
		return core.Invalid("note must be 20 to 2000 characters: what you looked at.")
	}
	return s.runs.Submit(ctx, run, func(_ pgx.Tx, q *dbq.Queries) (runs.Submitted, error) {
		id, err := q.SetAuditNote(ctx, dbq.SetAuditNoteParams{RunID: &run.ID, Note: note})
		if errors.Is(err, pgx.ErrNoRows) {
			return runs.Submitted{}, core.Invalid("This run's audit isn't open any more.")
		}
		return runs.Submitted{Action: "audit.submit", Target: id.String()}, err
	}, runs.KindAudit)
}

// RepoAudit is one audit of a repository.
type RepoAudit struct {
	ID         uuid.UUID  `json:"id"`
	RepoID     uuid.UUID  `json:"repoId"`
	Commit     string     `json:"commit"`
	RunID      *uuid.UUID `json:"runId"`
	Status     string     `json:"status" enum:"queued,running,done,failed"`
	Note       string     `json:"note" doc:"What the Auditor looked at"`
	Found      int        `json:"found" doc:"Findings kept"`
	Dropped    int        `json:"dropped" doc:"Findings left out: their evidence isn't in the repository"`
	Resolved   int        `json:"resolved"`
	Error      string     `json:"error"`
	CreatedAt  time.Time  `json:"createdAt"`
	FinishedAt *time.Time `json:"finishedAt"`
	// For the worker: what the run reported, before checking.
	Reported    []AuditFinding    `json:"-"`
	Resolutions []AuditResolution `json:"-"`
}

func auditFrom(a dbq.RepoAudit) RepoAudit {
	out := RepoAudit{
		ID: a.ID, RepoID: a.RepoID, Commit: a.CommitSha, RunID: a.RunID, Status: a.Status, Note: a.Note,
		Found: int(a.Found), Dropped: int(a.Dropped), Resolved: int(a.Resolved), Error: a.Error,
		CreatedAt: a.CreatedAt, FinishedAt: a.FinishedAt,
	}
	_ = json.Unmarshal(a.Reported, &out.Reported)
	_ = json.Unmarshal(a.Resolutions, &out.Resolutions)
	return out
}

// AuditOfRun is the audit an Auditor run does.
func (s *Service) AuditOfRun(ctx context.Context, runID uuid.UUID) (RepoAudit, error) {
	a, err := s.q.RepoAuditForRun(ctx, &runID)
	if err != nil {
		return RepoAudit{}, core.NotFound(err)
	}
	return auditFrom(a), nil
}

// CompleteAudit records an audit's outcome once the worker checked what the run reported: done
// when the run submitted, failed otherwise.
func (s *Service) CompleteAudit(ctx context.Context, id uuid.UUID, done bool, found, dropped, resolved int, reason string) error {
	status := "done"
	if !done {
		status = "failed"
	}
	return s.q.CompleteRepoAudit(ctx, dbq.CompleteRepoAuditParams{
		ID: id, Status: status, Found: int32(found), Dropped: int32(dropped), Resolved: int32(resolved), Error: reason,
	})
}

// FailOrphanedAudits ends audits whose run ended without the worker recording them.
func (s *Service) FailOrphanedAudits(ctx context.Context) (int, error) {
	n, err := s.q.FailOrphanedRepoAudits(ctx)
	return int(n), err
}

// AuditState is what the UI shows of a repository's audits: the newest finished one, and a newer
// one that's queued, running or failed.
type AuditState struct {
	Latest  *RepoAudit `json:"latest"`
	Pending *RepoAudit `json:"pending"`
	Ahead   int        `json:"ahead" doc:"When the pending audit is queued: the queued audits that start before it"`
}

func (s *Service) AuditState(ctx context.Context, repoID uuid.UUID) (AuditState, error) {
	rows, err := s.q.RepoAudits(ctx, dbq.RepoAuditsParams{RepoID: repoID, MaxRows: 20})
	if err != nil {
		return AuditState{}, err
	}
	var out AuditState
	for _, r := range rows {
		v := auditFrom(r)
		if r.Status == "done" {
			out.Latest = &v
			break
		}
		if out.Pending == nil {
			out.Pending = &v
		}
	}
	if p := out.Pending; p != nil && p.Status == "queued" {
		n, err := s.q.RepoAuditsAhead(ctx, dbq.RepoAuditsAheadParams{CreatedAt: p.CreatedAt, ID: p.ID})
		if err != nil {
			return out, err
		}
		out.Ahead = int(n)
	}
	return out, nil
}

// AuditLimits bound the audits the sweep starts: how often a repository whose branch moves is
// audited again, and when after a failure. How many run at once is Config.AuditParallel.
type AuditLimits struct {
	Refresh time.Duration
	Retry   runs.Retry
}

var auditorActor = core.Actor{Kind: "system", ID: runs.RoleAuditor, Name: "Auditor"}

// auditLockKey identifies the advisory lock that serialises starting audits.
const auditLockKey int64 = 0x7a756e6674617564 // "zunftaud"

func (s *Service) auditParallel() int { return max(s.cfg.Parallel, 1) }

// StartAudits starts Auditor runs while fewer than the parallel limit run: queued ones first
// ("Audit now"), then repositories due for an audit. A repository that was never summarized
// isn't due yet: its first audit waits for the Indexer (D110). It returns how many it started.
func (s *Service) StartAudits(ctx context.Context, l AuditLimits) (int, error) {
	if !s.runs.RoleOn(runs.RoleAuditor) {
		return 0, nil
	}
	started := 0
	err := dbq.InTx(ctx, s.pool, func(tx pgx.Tx, q *dbq.Queries) error {
		if err := q.LockAuditStarts(ctx, auditLockKey); err != nil {
			return err
		}
		var err error
		started, err = s.fillAuditSlots(ctx, tx, q, &l)
		return err
	})
	return started, err
}

func (s *Service) fillAuditSlots(ctx context.Context, tx pgx.Tx, q *dbq.Queries, l *AuditLimits) (int, error) {
	running, err := q.RunningRepoAudits(ctx)
	if err != nil {
		return 0, err
	}
	slots := s.auditParallel() - int(running)
	if slots <= 0 {
		return 0, nil
	}
	queued, err := q.QueuedRepoAudits(ctx, int32(slots))
	if err != nil {
		return 0, err
	}
	started := 0
	for _, a := range queued {
		r, err := q.GetRepo(ctx, a.RepoID)
		if err != nil {
			return started, err
		}
		if r.ArchivedAt != nil {
			if err := q.FailQueuedRepoAudit(ctx, dbq.FailQueuedRepoAuditParams{ID: a.ID, Error: "The repository was archived before the audit started."}); err != nil {
				return started, err
			}
			continue
		}
		run, err := s.startAuditor(ctx, tx, q, r, a.RequestedBy)
		if err != nil {
			return started, err
		}
		if err := q.StartQueuedRepoAudit(ctx, dbq.StartQueuedRepoAuditParams{ID: a.ID, CommitSha: r.HeadSha, RunID: &run.ID}); err != nil {
			return started, err
		}
		started++
	}
	if l == nil || started >= slots {
		return started, nil
	}
	repos, err := q.ReposToAudit(ctx, dbq.ReposToAuditParams{
		Refresh: dbq.Interval(l.Refresh), RetryAfter: dbq.Interval(l.Retry.After), Retries: int32(max(l.Retry.Times, 0)),
		// A repository's first audit waits for its first summary, where the Indexer writes any.
		AwaitSummary: s.runs.RoleOn(runs.RoleIndexer),
		MaxRows:      int32(slots - started),
	})
	if err != nil {
		return started, err
	}
	for _, r := range repos {
		a, err := q.InsertRepoAudit(ctx, dbq.InsertRepoAuditParams{RepoID: r.ID, CommitSha: r.HeadSha})
		if err != nil {
			return started, err
		}
		run, err := s.startAuditor(ctx, tx, q, r, nil)
		if err != nil {
			return started, err
		}
		if err := q.SetRepoAuditRun(ctx, dbq.SetRepoAuditRunParams{ID: a.ID, RunID: &run.ID}); err != nil {
			return started, err
		}
		started++
	}
	return started, nil
}

// AuditNow queues an audit of a repository's default branch first in line: it starts at once if
// fewer than the parallel limit run, else when the next one ends.
func (s *Service) AuditNow(ctx context.Context, by core.User, repoID uuid.UUID) (RepoAudit, error) {
	if !s.runs.RoleOn(runs.RoleAuditor) {
		return RepoAudit{}, s.runs.OffErr(runs.RoleAuditor)
	}
	var out RepoAudit
	err := dbq.InTx(ctx, s.pool, func(tx pgx.Tx, q *dbq.Queries) error {
		if err := q.LockAuditStarts(ctx, auditLockKey); err != nil {
			return err
		}
		r, err := q.GetRepo(ctx, repoID)
		if err != nil {
			return core.NotFound(err)
		}
		switch {
		case r.ArchivedAt != nil:
			return core.Invalid("The repository is archived.")
		case r.HeadSha == "":
			return core.Invalid("The worker hasn't fetched the repository yet; try again once it has.")
		}
		rows, err := q.RepoAudits(ctx, dbq.RepoAuditsParams{RepoID: repoID, MaxRows: 1})
		if err != nil {
			return err
		}
		if len(rows) > 0 && (rows[0].Status == "running" || rows[0].Status == "queued") {
			return core.Invalid("An audit of this repository is " + map[string]string{"running": "running", "queued": "queued"}[rows[0].Status] + ".")
		}
		a, err := q.InsertQueuedRepoAudit(ctx, dbq.InsertQueuedRepoAuditParams{RepoID: r.ID, CommitSha: r.HeadSha, RequestedBy: &by.ID})
		if err != nil {
			return err
		}
		if err := core.WriteAudit(ctx, q, core.UserActor(by), "audit.request", a.ID.String(), map[string]any{"repo": r.Name}); err != nil {
			return err
		}
		if _, err := s.fillAuditSlots(ctx, tx, q, nil); err != nil {
			return err
		}
		rows, err = q.RepoAudits(ctx, dbq.RepoAuditsParams{RepoID: repoID, MaxRows: 1})
		if err != nil || len(rows) == 0 {
			return cmp.Or(err, errors.New("the queued audit is gone"))
		}
		out = auditFrom(rows[0])
		return nil
	})
	return out, err
}

// startAuditor creates and enqueues an Auditor run of the repository's default branch.
func (s *Service) startAuditor(ctx context.Context, tx pgx.Tx, q *dbq.Queries, r dbq.Repo, by *uuid.UUID) (runs.Run, error) {
	run, err := s.runs.Queue(ctx, tx, q, runs.NewRun{Kind: runs.KindAudit, Repo: r.ID, By: by})
	if err != nil {
		return runs.Run{}, err
	}
	detail := map[string]any{"role": runs.RoleAuditor, "repo": r.Name, "commit": r.HeadSha}
	if by != nil {
		detail["requestedBy"] = by.String()
	}
	return run, core.WriteAudit(ctx, q, auditorActor, "run.start", run.ID.String(), detail)
}

// auditChange is the commit an Auditor run audits.
func (s *Service) auditChange(ctx context.Context, run runs.Run, _ runs.Repo) (string, string, error) {
	a, err := s.q.RepoAuditForRun(ctx, &run.ID)
	return a.CommitSha, a.CommitSha, err
}

// briefAudit fills an Auditor run's briefing: the open findings, what engineers dismissed, and
// the repository's neighbours (D88).
func (s *Service) briefAudit(ctx context.Context, _ runs.Run, repo runs.Repo, b *runs.Draft) (err error) {
	b.Title = "Audit of " + repo.Name
	b.Vars["Commit"], b.Vars["DefaultBranch"] = b.Base, repo.DefaultBranch
	if b.Vars["Findings"], err = s.openFindingsFor(ctx, repo.ID); err != nil {
		return err
	}
	if b.Vars["Dismissed"], err = s.dismissedFindingsFor(ctx, repo.ID); err != nil {
		return err
	}
	if s.neighbours != nil {
		b.Vars["Neighbours"], err = s.neighbours(ctx, repo.ID, runs.RoleAuditor)
	}
	return err
}

// auditAgain audits the run's repository again.
func (s *Service) auditAgain(ctx context.Context, by core.User, run runs.Run) (runs.RetryResult, error) {
	a, err := s.AuditNow(ctx, by, run.RepoID)
	return runs.RetryResult{RunID: a.RunID, Note: "The audit is queued; it starts when the running one ends."}, err
}

// dismissedFindingsFor lists what engineers dismissed in a repository, with their reasons, for
// the Auditor's briefing (D88): the latest 30.
func (s *Service) dismissedFindingsFor(ctx context.Context, repoID uuid.UUID) (string, error) {
	rows, err := s.q.DismissedRepoFindings(ctx, dbq.DismissedRepoFindingsParams{RepoID: &repoID, MaxRows: 30})
	if err != nil || len(rows) == 0 {
		return "", err
	}
	var b strings.Builder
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
		reason := strings.Join(strings.Fields(f.Reason), " ")
		if r := []rune(reason); len(r) > 300 {
			reason = string(r[:300]) + "…"
		}
		fmt.Fprintf(&b, "- [%s, %s] %s%s. Dismissed: %s\n", f.Severity, strings.TrimPrefix(f.Detector, "auditor:"), strings.TrimRight(f.Title, ". "), where, reason)
	}
	return strings.TrimRight(b.String(), "\n"), nil
}

// openFindingsFor lists a repository's open findings for the Auditor's briefing.
func (s *Service) openFindingsFor(ctx context.Context, repoID uuid.UUID) (string, error) {
	open, err := s.q.OpenRepoFindings(ctx, &repoID)
	if err != nil || len(open) == 0 {
		return "", err
	}
	var b strings.Builder
	for _, f := range open {
		var ev []struct {
			Path string `json:"path"`
			Line int    `json:"line"`
		}
		_ = json.Unmarshal(f.Evidence, &ev)
		where := ""
		if len(ev) > 0 && ev[0].Path != "" {
			where = fmt.Sprintf(" (%s:%d)", ev[0].Path, ev[0].Line)
		}
		fmt.Fprintf(&b, "- %s [%s, %s] %s%s\n", f.ID.String()[:8], f.Severity, strings.TrimPrefix(f.Detector, "auditor:"), f.Title, where)
	}
	return strings.TrimRight(b.String(), "\n"), nil
}
