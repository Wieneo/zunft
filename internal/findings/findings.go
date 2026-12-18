// Package findings stores what the sweeps flag (context-layer.md). Detectors, fixed rules,
// decide that something is off; a finding keeps its evidence, and its fingerprint makes the same
// issue update the finding rather than create another. Findings live inside Zunft.
package findings

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zunft/internal/core"
	"zunft/internal/db/dbq"
	"zunft/internal/enum"
)

// Evidence points to where an issue shows.
type Evidence struct {
	Label  string `json:"label"`
	Repo   string `json:"repo,omitempty"`
	Path   string `json:"path,omitempty"`
	Line   int    `json:"line,omitempty"`
	Commit string `json:"commit,omitempty"`
	// Snippet: the lines around Line at Commit, as Zunft read them when it checked the finding;
	// SnippetStart is the number of its first line.
	Snippet      string `json:"snippet,omitempty"`
	SnippetStart int    `json:"snippetStart,omitempty"`
}

// Result is one issue a detector saw in a pass.
type Result struct {
	Detector    string
	Fingerprint string
	Domain      string // delivery, code, operations, architecture
	Severity    string // low, medium, high
	Title       string
	Explanation string
	Fix         string
	Services    []string
	Evidence    []Evidence
}

type Finding struct {
	ID          uuid.UUID          `json:"id"`
	Detector    string             `json:"detector"`
	Domain      string             `json:"domain" enum:"delivery,code,operations,architecture"`
	Severity    string             `json:"severity" enum:"low,medium,high"`
	Title       string             `json:"title"`
	Explanation string             `json:"explanation"`
	Fix         string             `json:"fix"`
	Services    []string           `json:"services"`
	Repo        string             `json:"repo"`
	Evidence    []Evidence         `json:"evidence"`
	Status      enum.FindingStatus `json:"status" enum:"new,acknowledged,resolved,dismissed"`
	// RunID is the Auditor run that last saw it (D81).
	RunID *uuid.UUID `json:"runId,omitempty"`
	// Reason is the note of whoever decided it, or the Auditor's reason when it saw it fixed.
	Reason     string     `json:"reason" doc:"The note of whoever set it aside, resolved or dismissed it; the Auditor's reason when it saw it fixed"`
	DecidedBy  string     `json:"decidedBy" doc:"Who decided it; empty when a check or the Auditor resolved it"`
	FirstSeen  time.Time  `json:"firstSeen"`
	LastSeen   time.Time  `json:"lastSeen"`
	ResolvedAt *time.Time `json:"resolvedAt"`
	// Judgement is the Compactor's newest judgement of it (D90), if it checked it.
	Judgement *Judgement `json:"judgement,omitempty"`
	// Task is the newest ticket made from it, if any (D95).
	Task *Task `json:"task,omitempty"`
}

// Task is a ticket made from a finding: by a person, or by Zunft on its own (D95).
type Task struct {
	ID        uuid.UUID      `json:"id"`
	Title     string         `json:"title"`
	Automatic bool           `json:"automatic" doc:"Zunft made it on its own, when the model had room"`
	RunStatus enum.RunStatus `json:"runStatus" doc:"How its newest Engineer run is doing; empty before one started"`
	// ChangeWaits: a change from it waits for an ack in the Inbox, where it shows instead of the
	// finding.
	ChangeWaits bool `json:"changeWaits"`
}

// DetectorStats says how a detector's findings fared.
type DetectorStats struct {
	Detector  string `json:"detector"`
	Open      int    `json:"open"`
	Resolved  int    `json:"resolved"`
	Dismissed int    `json:"dismissed"`
}

type Store struct {
	pool *pgxpool.Pool
	q    *dbq.Queries
}

func New(pool *pgxpool.Pool) *Store { return &Store{pool: pool, q: dbq.New(pool)} }

// Report stores one pass of some detectors, over one repository or (repoID nil) the catalog:
// what they saw, and open findings of theirs they didn't see again are resolved.
func (s *Store) Report(ctx context.Context, detectors []string, repoID *uuid.UUID, results []Result) (opened, resolved int, err error) {
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		for _, r := range results {
			ev, _ := json.Marshal(r.Evidence)
			if r.Services == nil {
				r.Services = []string{}
			}
			row, err := q.UpsertFinding(ctx, dbq.UpsertFindingParams{
				Detector: r.Detector, Fingerprint: r.Fingerprint, Domain: r.Domain, Severity: r.Severity,
				Title: r.Title, Explanation: r.Explanation, Fix: r.Fix, Services: r.Services, RepoID: repoID, Evidence: ev,
			})
			if err != nil {
				return err
			}
			if row.Inserted {
				opened++
			}
		}
		n, err := q.ResolveUnseenFindings(ctx, dbq.ResolveUnseenFindingsParams{Detectors: detectors, RepoID: repoID})
		resolved = int(n)
		return err
	})
	return opened, resolved, err
}

// Resolution is an open finding to resolve, and why.
type Resolution struct {
	ID     uuid.UUID
	Reason string
}

// Record stores what an Auditor run found in a repository (D81), and resolves the open findings it
// saw fixed. Unlike a rule's pass, an agent that doesn't mention a finding again hasn't shown it's
// fixed: only explicit resolutions resolve.
func (s *Store) Record(ctx context.Context, repoID, runID uuid.UUID, results []Result, resolve []Resolution) (opened, resolved int, err error) {
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		for _, r := range results {
			ev, _ := json.Marshal(r.Evidence)
			if r.Services == nil {
				r.Services = []string{}
			}
			row, err := q.UpsertFinding(ctx, dbq.UpsertFindingParams{
				Detector: r.Detector, Fingerprint: r.Fingerprint, Domain: r.Domain, Severity: r.Severity,
				Title: r.Title, Explanation: r.Explanation, Fix: r.Fix, Services: r.Services, RepoID: &repoID, Evidence: ev,
			})
			if err != nil {
				return err
			}
			if row.Inserted {
				opened++
			}
			if err := q.SetFindingRun(ctx, dbq.SetFindingRunParams{Fingerprint: r.Fingerprint, RunID: &runID}); err != nil {
				return err
			}
		}
		for _, r := range resolve {
			n, err := q.ResolveFinding(ctx, dbq.ResolveFindingParams{ID: r.ID, RepoID: &repoID, Reason: r.Reason, RunID: &runID})
			if err != nil {
				return err
			}
			resolved += int(n)
		}
		return nil
	})
	return opened, resolved, err
}

// OpenInRepo lists a repository's open findings.
func (s *Store) OpenInRepo(ctx context.Context, repoID uuid.UUID) ([]Finding, error) {
	rows, err := s.q.OpenRepoFindings(ctx, &repoID)
	if err != nil {
		return nil, err
	}
	out := make([]Finding, len(rows))
	for i, r := range rows {
		out[i] = s.from(ctx, r, "")
	}
	return out, s.withJudgements(ctx, out)
}

// List returns findings, the most severe and most recent first; status "" lists all.
func (s *Store) List(ctx context.Context, status string, limit int) ([]Finding, error) {
	var st *string
	if status != "" {
		st = &status
	}
	rows, err := s.q.ListFindings(ctx, dbq.ListFindingsParams{Status: st, MaxRows: int32(min(max(limit, 1), 500))})
	if err != nil {
		return nil, err
	}
	out := make([]Finding, len(rows))
	for i, r := range rows {
		out[i] = s.from(ctx, dbq.Finding{
			ID: r.ID, Detector: r.Detector, Domain: r.Domain, Severity: r.Severity, Title: r.Title, Explanation: r.Explanation,
			Fix: r.Fix, Services: r.Services, Evidence: r.Evidence, Status: r.Status, Reason: r.Reason, DecidedBy: r.DecidedBy,
			FirstSeen: r.FirstSeen, LastSeen: r.LastSeen, ResolvedAt: r.ResolvedAt, RunID: r.RunID,
		}, r.RepoName)
	}
	return out, s.withJudgements(ctx, out)
}

func (s *Store) Get(ctx context.Context, id uuid.UUID) (Finding, error) {
	r, err := s.q.GetFinding(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Finding{}, core.ErrNotFound
	}
	if err != nil {
		return Finding{}, err
	}
	out := []Finding{s.from(ctx, dbq.Finding{
		ID: r.ID, Detector: r.Detector, Domain: r.Domain, Severity: r.Severity, Title: r.Title, Explanation: r.Explanation,
		Fix: r.Fix, Services: r.Services, Evidence: r.Evidence, Status: r.Status, Reason: r.Reason, DecidedBy: r.DecidedBy,
		FirstSeen: r.FirstSeen, LastSeen: r.LastSeen, ResolvedAt: r.ResolvedAt, RunID: r.RunID,
	}, r.RepoName)}
	return out[0], s.withJudgements(ctx, out)
}

func (s *Store) from(ctx context.Context, f dbq.Finding, repo string) Finding {
	out := Finding{
		ID: f.ID, Detector: f.Detector, Domain: f.Domain, Severity: f.Severity, Title: f.Title, Explanation: f.Explanation,
		Fix: f.Fix, Services: f.Services, Repo: repo, Status: f.Status, Reason: f.Reason,
		FirstSeen: f.FirstSeen, LastSeen: f.LastSeen, ResolvedAt: f.ResolvedAt, Evidence: []Evidence{}, RunID: f.RunID,
	}
	_ = json.Unmarshal(f.Evidence, &out.Evidence)
	if out.Services == nil {
		out.Services = []string{}
	}
	if f.DecidedBy != nil {
		if u, err := s.q.GetUser(ctx, *f.DecidedBy); err == nil {
			out.DecidedBy = u.DisplayName
		}
	}
	return out
}

// Decide sets a finding's status, with a note of at most 1000 characters. acknowledged: it is
// real but not for now, so it stays open and Zunft doesn't fix it on its own (the UI's "Not
// now"); resolved: someone says it is fixed; dismissed: it isn't a problem here, which needs the
// note, because the next audit reads it; new: open again, without the note.
func (s *Store) Decide(ctx context.Context, by core.User, id uuid.UUID, status enum.FindingStatus, reason string) (Finding, error) {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		return decide(ctx, s.q.WithTx(tx), by, id, status, reason)
	})
	if err != nil {
		return Finding{}, err
	}
	return s.Get(ctx, id)
}

// decide sets a finding's status in a transaction, as Decide describes.
func decide(ctx context.Context, q *dbq.Queries, by core.User, id uuid.UUID, status enum.FindingStatus, reason string) error {
	reason = strings.TrimSpace(reason)
	switch status {
	case enum.FindingNew:
		reason = ""
	case enum.FindingAcknowledged, enum.FindingResolved:
		if utf8.RuneCountInString(reason) > 1000 {
			return core.Invalid("A note has at most 1000 characters.")
		}
	case enum.FindingDismissed:
		if reason == "" || utf8.RuneCountInString(reason) > 1000 {
			return core.Invalid("Dismissing a finding needs a reason of 1 to 1000 characters.")
		}
	default:
		return core.Invalid("Unknown status.")
	}
	f, err := q.DecideFinding(ctx, dbq.DecideFindingParams{ID: id, Status: status, Reason: reason, DecidedBy: &by.ID})
	if errors.Is(err, pgx.ErrNoRows) {
		return core.ErrNotFound
	}
	if err != nil {
		return err
	}
	return core.WriteAudit(ctx, q, core.UserActor(by), "finding."+string(status), id.String(), map[string]any{"detector": f.Detector, "reason": reason})
}

func (s *Store) Stats(ctx context.Context) ([]DetectorStats, error) {
	rows, err := s.q.FindingStats(ctx)
	out := make([]DetectorStats, len(rows))
	for i, r := range rows {
		out[i] = DetectorStats{Detector: r.Detector, Open: int(r.Open), Resolved: int(r.Resolved), Dismissed: int(r.Dismissed)}
	}
	return out, err
}

func (s *Store) CountNew(ctx context.Context) (int, error) {
	n, err := s.q.CountOpenFindings(ctx)
	return int(n), err
}

// OpenCount is a repository's open findings: all, those of medium or high severity, and the
// high ones.
type OpenCount struct{ Total, Serious, High int }

// OpenPerRepo counts each repository's open findings.
func (s *Store) OpenPerRepo(ctx context.Context) (map[uuid.UUID]OpenCount, error) {
	rows, err := s.q.OpenFindingsPerRepo(ctx)
	out := make(map[uuid.UUID]OpenCount, len(rows))
	for _, r := range rows {
		if r.RepoID != nil {
			out[*r.RepoID] = OpenCount{Total: int(r.Total), Serious: int(r.Serious), High: int(r.High)}
		}
	}
	return out, err
}
