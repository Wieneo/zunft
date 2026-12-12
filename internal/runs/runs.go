// Package runs is about agent runs: the repositories they work on, review requests, the
// run lifecycle and its token, budget and transcript, and the results runs submit.
package runs

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"embed"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"text/template"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zunft/internal/core"
	"zunft/internal/db/dbq"
	"zunft/internal/jira"
)

// TokenPrefix marks run tokens, so they're never mistaken for personal tokens.
const TokenPrefix = "zrt_"

// Config holds the settings for runs.
type Config struct {
	Backend         string        // where runs execute: "process" (the runner on this machine)
	Harness         string        // "crush"
	TokenBudget     int           // model tokens per run
	QATimeout       time.Duration // time limit of a QA run
	EngineerTimeout time.Duration // time limit of an Engineer run
	// QABeforeAck: QA reviews each checked change set before it waits for the ack (D102).
	QABeforeAck bool
	// ArchitectTimeout is the time limit of an Architect run (D103).
	ArchitectTimeout time.Duration
	// The largest git bundle an Engineer run may upload.
	MaxChangeSetBytes int64
	// Author and committer of the commits runs make, e.g. the GitHub App's bot.
	GitAuthorName  string
	GitAuthorEmail string
	// Local paths as repository remotes, for development only.
	AllowLocalRepos bool
	// What the runner configures the harness with.
	Model           string
	ContextWindow   int
	ReasoningEffort string
	// Large reviews (work-organizer.md): the most diff one run reviews (default: a quarter of the
	// context window), the most parts a review may have, how many run at once, and the tokens
	// all of a case's runs may use together.
	ReviewPartTokens int
	ReviewMaxParts   int
	ReviewParallel   int
	CaseTokenBudget  int
	// Repository summaries (D77): an Indexer run's token budget and time limit, and how many
	// run at once (at least 1).
	SummaryTokenBudget int
	SummaryTimeout     time.Duration
	SummaryParallel    int
	// Audits (D81): an Auditor run's token budget and time limit, and how many run at once (at
	// least 1).
	AuditTokenBudget int
	AuditTimeout     time.Duration
	AuditParallel    int
	// The Compactor (D90): a run's token budget and time limit, and how many run at once (at
	// least 1).
	CompactorTokenBudget int
	CompactorTimeout     time.Duration
	CompactorParallel    int
	// Roles: the agents whose runs may start (ZUNFT_RUN_ROLES); empty: all.
	Roles []string
}

// Enqueuer starts background work in the same transaction that creates it: a run, the checks
// of an uploaded change set, or the start of a review, which the worker plans from the repo cache.
type Enqueuer interface {
	EnqueueRun(ctx context.Context, tx pgx.Tx, runID uuid.UUID) error
	EnqueueChangeSetCheck(ctx context.Context, tx pgx.Tx, changeSetID uuid.UUID) error
	EnqueueReviewStart(ctx context.Context, tx pgx.Tx, reviewRequestID, userID uuid.UUID, since time.Time) error
}

type Service struct {
	pool  *pgxpool.Pool
	q     *dbq.Queries
	cfg   Config
	queue Enqueuer
	log   *slog.Logger
	// jira: the Jira issues a task mentions go into its briefing (step 9d); nil: no Jira.
	jira *jira.Service
	// neighbours: a repository's neighbours for the Auditor's briefing; nil: none.
	neighbours func(ctx context.Context, repo uuid.UUID, role string) (string, error)
	// reads: the repositories a QA or Engineer run may read besides its own (D91); nil: none.
	reads func(ctx context.Context, repo uuid.UUID, role string) ([]ReadRepo, error)
	// known lists the repositories and services the Indexer can name as connections (D93).
	known func(ctx context.Context, repo uuid.UUID) (string, error)
	// deps starts the worker's part of dependency requests (D99); nil: runs can't ask for any.
	deps DependencyQueue
}

// WithJira lets briefings carry the Jira issues a task mentions.
func (s *Service) WithJira(j *jira.Service) { s.jira = j }

// WithNeighbours gives the Auditor's and QA's briefings a repository's neighbours (D87, D88,
// D89): what deploys it, what it calls and uses, what calls it, in the order the role needs. The
// relations package works them out; it builds on this one, so it comes in from outside.
func (s *Service) WithNeighbours(f func(ctx context.Context, repo uuid.UUID, role string) (string, error)) {
	s.neighbours = f
}

// WithReads lets QA and Engineer runs read their repository's direct neighbours (D91), as the
// relations package works them out.
func (s *Service) WithReads(f func(ctx context.Context, repo uuid.UUID, role string) ([]ReadRepo, error)) {
	s.reads = f
}

// WithKnown gives the Indexer's briefing the repositories and services it can name as
// connections (D93), as the relations package lists them.
func (s *Service) WithKnown(f func(ctx context.Context, repo uuid.UUID) (string, error)) {
	s.known = f
}

// addReads fixes, when a run is created, which other repositories it may read.
func (s *Service) addReads(ctx context.Context, q *dbq.Queries, runID, repo uuid.UUID, role string) error {
	if s.reads == nil {
		return nil
	}
	list, err := s.reads(ctx, repo, role)
	if err != nil {
		return err
	}
	for _, r := range list {
		if err := q.InsertRunRepo(ctx, dbq.InsertRunRepoParams{RunID: runID, RepoID: r.ID, Relation: r.Relation}); err != nil {
			return err
		}
	}
	return nil
}

func New(pool *pgxpool.Pool, cfg Config, queue Enqueuer, log *slog.Logger) *Service {
	if cfg.ReviewPartTokens <= 0 {
		cfg.ReviewPartTokens = max(cfg.ContextWindow/4, 8000)
	}
	if cfg.ReviewMaxParts <= 0 {
		cfg.ReviewMaxParts = 10
	}
	if cfg.ReviewParallel <= 0 {
		cfg.ReviewParallel = 3
	}
	if cfg.CaseTokenBudget <= 0 {
		cfg.CaseTokenBudget = 10_000_000
	}
	if cfg.SummaryTokenBudget <= 0 {
		// Reading a repository costs at least as much as reviewing a change: every step resends
		// everything read so far.
		cfg.SummaryTokenBudget = cfg.TokenBudget
	}
	if cfg.SummaryTimeout <= 0 {
		cfg.SummaryTimeout = 30 * time.Minute
	}
	if cfg.AuditTokenBudget <= 0 {
		cfg.AuditTokenBudget = cfg.TokenBudget
	}
	if cfg.AuditTimeout <= 0 {
		cfg.AuditTimeout = 45 * time.Minute
	}
	if cfg.CompactorTokenBudget <= 0 {
		cfg.CompactorTokenBudget = cfg.TokenBudget
	}
	if cfg.CompactorTimeout <= 0 {
		cfg.CompactorTimeout = 45 * time.Minute
	}
	return &Service{pool: pool, q: dbq.New(pool), cfg: cfg, queue: queue, log: log}
}

func (s *Service) Config() Config { return s.cfg }

// ErrRunsOff: this deployment doesn't run agents (ZUNFT_RUN_BACKEND=none).
var ErrRunsOff = core.Invalid("Agent runs are off in this deployment (ZUNFT_RUN_BACKEND=none).")

func (s *Service) runsOff() bool { return s.cfg.Backend == "none" }

// roleOff reports whether runs of a role may not start: runs are off, or ZUNFT_RUN_ROLES names
// only other roles.
func (s *Service) roleOff(role string) bool {
	return s.runsOff() || (len(s.cfg.Roles) > 0 && !slices.Contains(s.cfg.Roles, role))
}

// RoleOn reports whether runs of a role may start.
func (s *Service) RoleOn(role string) bool { return !s.roleOff(role) }

// offErr says why runs of a role may not start.
func (s *Service) offErr(role string) error {
	if s.runsOff() {
		return ErrRunsOff
	}
	return core.Invalid(RoleNames[role] + " runs are off in this deployment (ZUNFT_RUN_ROLES).")
}

func (s *Service) inTx(ctx context.Context, fn func(tx pgx.Tx, q *dbq.Queries) error) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error { return fn(tx, s.q.WithTx(tx)) })
}

func notFound(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return core.ErrNotFound
	}
	return err
}

// Repositories

type Repo struct {
	ID            uuid.UUID `json:"id"`
	Name          string    `json:"name" doc:"e.g. billing-api or example-org/billing-api"`
	Remote        string    `json:"remote" doc:"https URL, or a local path in development"`
	DefaultBranch string    `json:"defaultBranch"`
	CreatedAt     time.Time `json:"createdAt"`
	// The worker's clone (the repo cache): last fetched, the default branch's commit then, and
	// the error if the last fetch failed.
	SyncedAt  *time.Time `json:"syncedAt"`
	HeadSHA   string     `json:"headSha"`
	SyncError string     `json:"syncError"`
	// SourceID is the git server it comes from (sources); nil for one added by hand.
	SourceID *uuid.UUID `json:"sourceId"`
	// A repository added by hand can carry its own https token, encrypted; HasToken and
	// TokenHint tell the UI one is set without exposing it.
	HasToken  bool   `json:"hasToken"`
	TokenHint string `json:"tokenHint"`
	// Archived: archived on its server, gone from its source, or filtered out. Kept for its
	// history, no longer fetched.
	ArchivedAt     *time.Time `json:"archivedAt"`
	ArchivedReason string     `json:"archivedReason"`
}

func repoFrom(r dbq.Repo) Repo {
	return Repo{
		ID: r.ID, Name: r.Name, Remote: r.Remote, DefaultBranch: r.DefaultBranch, CreatedAt: r.CreatedAt,
		SyncedAt: r.SyncedAt, HeadSHA: r.HeadSha, SyncError: r.SyncError,
		SourceID: r.SourceID, HasToken: r.Token != nil, TokenHint: r.TokenHint,
		ArchivedAt: r.ArchivedAt, ArchivedReason: r.ArchivedReason,
	}
}

// RecordSync stores the outcome of fetching a repository into the repo cache.
func (s *Service) RecordSync(ctx context.Context, id uuid.UUID, head string, syncErr error) error {
	msg := ""
	if syncErr != nil {
		msg = syncErr.Error()
		if len(msg) > 2000 {
			msg = msg[:2000]
		}
	}
	return s.q.RecordRepoSync(ctx, dbq.RecordRepoSyncParams{ID: id, HeadSha: head, Error: msg})
}

var repoName = regexp.MustCompile(`^[A-Za-z0-9._-]+(/[A-Za-z0-9._-]+)?$`)

type RepoInput struct {
	Name          string
	Remote        string
	DefaultBranch string
}

func (in *RepoInput) clean() error {
	in.Name, in.Remote = strings.TrimSpace(in.Name), strings.TrimSpace(in.Remote)
	in.DefaultBranch = strings.TrimSpace(in.DefaultBranch)
	if in.DefaultBranch == "" {
		in.DefaultBranch = "main"
	}
	if !gitRef.MatchString(in.DefaultBranch) || strings.HasPrefix(in.DefaultBranch, "-") {
		return core.Invalid("Default branch must be a branch name.")
	}
	return nil
}

func (s *Service) AddRepo(ctx context.Context, by core.User, in RepoInput) (Repo, error) {
	if err := in.clean(); err != nil {
		return Repo{}, err
	}
	if !repoName.MatchString(in.Name) || strings.Contains(in.Name, "..") {
		return Repo{}, core.Invalid("Name must look like billing-api or example-org/billing-api.")
	}
	if err := s.checkRemote(in.Remote); err != nil {
		return Repo{}, err
	}
	var out Repo
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		r, err := q.InsertRepo(ctx, dbq.InsertRepoParams{Name: in.Name, Remote: in.Remote, DefaultBranch: in.DefaultBranch, CreatedBy: &by.ID})
		if err != nil {
			if strings.Contains(err.Error(), "repos_name_key") {
				return core.Invalid("A repository with this name exists.")
			}
			return err
		}
		out = repoFrom(r)
		return core.WriteAudit(ctx, q, core.UserActor(by), "repo.add", r.ID.String(), map[string]any{"name": r.Name})
	})
	return out, err
}

// UpdateRepo changes a repository's default branch; name and remote stay.
func (s *Service) UpdateRepo(ctx context.Context, by core.User, id uuid.UUID, in RepoInput) (Repo, error) {
	if err := in.clean(); err != nil {
		return Repo{}, err
	}
	var out Repo
	err := s.inTx(ctx, func(_ pgx.Tx, q *dbq.Queries) error {
		r, err := q.UpdateRepo(ctx, dbq.UpdateRepoParams{ID: id, DefaultBranch: in.DefaultBranch})
		if err != nil {
			return notFound(err)
		}
		out = repoFrom(r)
		return core.WriteAudit(ctx, q, core.UserActor(by), "repo.update", id.String(), map[string]any{"defaultBranch": r.DefaultBranch})
	})
	return out, err
}

// checkRemote accepts https URLs, and local repositories when allowed (development).
func (s *Service) checkRemote(remote string) error {
	switch {
	case strings.HasPrefix(remote, "https://"):
		return nil
	case strings.HasPrefix(remote, "http://") && s.cfg.AllowLocalRepos:
		return nil // a git server in development, such as the fake GitHub
	case filepath.IsAbs(remote):
		if !s.cfg.AllowLocalRepos {
			return core.Invalid("Remote must be an https URL.")
		}
		if _, err := os.Stat(filepath.Join(remote, ".git")); err == nil {
			return nil
		}
		if _, err := os.Stat(filepath.Join(remote, "HEAD")); err == nil {
			return nil // a bare repository
		}
		return core.Invalid("No git repository at this path.")
	default:
		if s.cfg.AllowLocalRepos {
			return core.Invalid("Remote must be an https URL or an absolute path to a local repository.")
		}
		return core.Invalid("Remote must be an https URL.")
	}
}

func (s *Service) ListRepos(ctx context.Context) ([]Repo, error) {
	rows, err := s.q.ListRepos(ctx)
	out := make([]Repo, len(rows))
	for i, r := range rows {
		out[i] = repoFrom(r)
	}
	return out, err
}

func (s *Service) Repo(ctx context.Context, id uuid.UUID) (Repo, error) {
	r, err := s.q.GetRepo(ctx, id)
	return repoFrom(r), notFound(err)
}

func (s *Service) RepoByName(ctx context.Context, name string) (Repo, error) {
	r, err := s.q.GetRepoByName(ctx, name)
	return repoFrom(r), notFound(err)
}

func (s *Service) DeleteRepo(ctx context.Context, by core.User, id uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		n, err := q.DeleteRepo(ctx, id)
		if err != nil {
			return err
		}
		if n == 0 {
			return core.Invalid("Only repositories without review requests, tickets or runs can be removed.")
		}
		return core.WriteAudit(ctx, q, core.UserActor(by), "repo.delete", id.String(), nil)
	})
}

// Review requests

type ReviewRequest struct {
	ID uuid.UUID `json:"id"`
	// CaseID is the case the review belongs to (D101).
	CaseID      uuid.UUID `json:"caseId"`
	Repo        Repo      `json:"repo"`
	Title       string    `json:"title"`
	Description string    `json:"description"`
	Base        string    `json:"base" doc:"Branch, tag or commit the change starts from"`
	Head        string    `json:"head" doc:"Branch, tag or commit with the change"`
	CreatedAt   time.Time `json:"createdAt"`
	// The latest run of its own, the latest case (a review split into parts) and the latest
	// review, if any. Neither run nor case: the worker is planning the review.
	LatestRun *Run    `json:"latestRun"`
	Split     *Split  `json:"split"`
	Review    *Review `json:"review"`
	// The pull request on GitHub it's for, if any (step 5b).
	PullRequest *PullRequest `json:"pullRequest"`
}

type ReviewRequestInput struct {
	RepoID      uuid.UUID
	Title       string
	Description string
	Base        string
	Head        string
}

var gitRef = regexp.MustCompile(`^[A-Za-z0-9._/@^~-]+$`)

// CreateReviewRequest stores the request and starts a QA run for it.
func (s *Service) CreateReviewRequest(ctx context.Context, by core.User, in ReviewRequestInput) (ReviewRequest, error) {
	in.Title, in.Description = strings.TrimSpace(in.Title), strings.TrimSpace(in.Description)
	in.Base, in.Head = strings.TrimSpace(in.Base), strings.TrimSpace(in.Head)
	switch {
	case in.Title == "" || len(in.Title) > 200:
		return ReviewRequest{}, core.Invalid("Title must be 1 to 200 characters.")
	case len(in.Description) > 20000:
		return ReviewRequest{}, core.Invalid("Description must be at most 20,000 characters.")
	case !gitRef.MatchString(in.Base) || strings.HasPrefix(in.Base, "-"):
		return ReviewRequest{}, core.Invalid("Base must be a branch, tag or commit.")
	case !gitRef.MatchString(in.Head) || strings.HasPrefix(in.Head, "-"):
		return ReviewRequest{}, core.Invalid("Head must be a branch, tag or commit.")
	}
	if s.roleOff("qa") {
		return ReviewRequest{}, s.offErr("qa")
	}
	repo, err := s.Repo(ctx, in.RepoID)
	if err != nil {
		return ReviewRequest{}, err
	}
	var id uuid.UUID
	err = s.inTx(ctx, func(tx pgx.Tx, q *dbq.Queries) error {
		kase, err := q.InsertCase(ctx, dbq.InsertCaseParams{Kind: "review", Title: in.Title, CreatedBy: &by.ID})
		if err != nil {
			return err
		}
		rr, err := q.InsertReviewRequest(ctx, dbq.InsertReviewRequestParams{
			RepoID: repo.ID, Title: in.Title, Description: in.Description, Base: in.Base, Head: in.Head, CreatedBy: &by.ID, CaseID: kase.ID,
		})
		if err != nil {
			return err
		}
		id = rr.ID
		if err := core.WriteAudit(ctx, q, core.UserActor(by), "review_request.create", rr.ID.String(), map[string]any{"repo": repo.Name}); err != nil {
			return err
		}
		now, err := q.DBNow(ctx)
		if err != nil {
			return err
		}
		return s.queue.EnqueueReviewStart(ctx, tx, rr.ID, by.ID, now)
	})
	if err != nil {
		return ReviewRequest{}, err
	}
	return s.ReviewRequest(ctx, id)
}

// ReviewPull reviews a pull request on GitHub (step 5b): with a new review request the first
// time, else with its review request again, at the pull request's current head. No person asked;
// the worker plans it like any review. The pull request's row is locked meanwhile, so two events
// at once make one review request.
func (s *Service) ReviewPull(ctx context.Context, pullID uuid.UUID, in ReviewRequestInput) (uuid.UUID, error) {
	if s.roleOff("qa") {
		return uuid.Nil, s.offErr("qa")
	}
	in.Title, in.Description = clipBytes(strings.TrimSpace(in.Title), 200), clipBytes(strings.TrimSpace(in.Description), 20000)
	if in.Title == "" || !gitRef.MatchString(in.Base) || !gitRef.MatchString(in.Head) || strings.HasPrefix(in.Base, "-") || strings.HasPrefix(in.Head, "-") {
		return uuid.Nil, core.Invalid("A pull request needs a title, a base branch and a head commit.")
	}
	var out uuid.UUID
	err := s.inTx(ctx, func(tx pgx.Tx, q *dbq.Queries) error {
		pr, err := q.LockPullRequest(ctx, pullID)
		if err != nil {
			return notFound(err)
		}
		var rr dbq.ReviewRequest
		action := "review_request.create"
		if pr.ReviewRequestID == nil {
			kase, err := q.InsertCase(ctx, dbq.InsertCaseParams{Kind: "review", Title: in.Title})
			if err != nil {
				return err
			}
			if rr, err = q.InsertReviewRequest(ctx, dbq.InsertReviewRequestParams{
				RepoID: pr.RepoID, Title: in.Title, Description: in.Description, Base: in.Base, Head: in.Head, CaseID: kase.ID,
			}); err != nil {
				return err
			}
			if err := q.SetPullRequestReviewRequest(ctx, dbq.SetPullRequestReviewRequestParams{ID: pr.ID, ReviewRequestID: &rr.ID}); err != nil {
				return err
			}
		} else {
			action = "review_request.review_again"
			if c, err := q.LatestSplitForRequest(ctx, pr.ReviewRequestID); err == nil && c.Status == "running" {
				return core.Invalid("A review of this pull request is running in parts.")
			}
			if rr, err = q.UpdateReviewRequestHead(ctx, dbq.UpdateReviewRequestHeadParams{
				ID: *pr.ReviewRequestID, Title: in.Title, Description: in.Description, Base: in.Base, Head: in.Head,
			}); err != nil {
				return err
			}
			if _, err := q.ReopenCase(ctx, rr.CaseID); err != nil {
				return err
			}
		}
		out = rr.ID
		if err := core.WriteAudit(ctx, q, pullActor, action, rr.ID.String(), map[string]any{"pullRequest": pr.Number, "head": in.Head}); err != nil {
			return err
		}
		now, err := q.DBNow(ctx)
		if err != nil {
			return err
		}
		return s.queue.EnqueueReviewStart(ctx, tx, rr.ID, uuid.Nil, now)
	})
	return out, err
}

// clipBytes shortens s to at most n bytes, on a rune boundary, ending with "…" if it cut.
func clipBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	n -= len("…")
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}

// ReviewAgain reviews a review request again. Like the first time, the worker plans it.
func (s *Service) ReviewAgain(ctx context.Context, by core.User, id uuid.UUID) (ReviewRequest, error) {
	if s.roleOff("qa") {
		return ReviewRequest{}, s.offErr("qa")
	}
	err := s.inTx(ctx, func(tx pgx.Tx, q *dbq.Queries) error {
		rr, err := q.GetReviewRequest(ctx, id)
		if err != nil {
			return notFound(err)
		}
		if c, err := q.LatestSplitForRequest(ctx, &rr.ID); err == nil && c.Status == "running" {
			return core.Invalid("A review of this change is running in parts. Cancel it first.")
		}
		// A pull request on GitHub is reviewed at its head now (step 5b).
		if pr, err := q.PullRequestForReviewRequest(ctx, &rr.ID); err == nil && pr.HeadSha != "" && pr.HeadSha != rr.Head {
			if _, err := q.UpdateReviewRequestHead(ctx, dbq.UpdateReviewRequestHeadParams{
				ID: rr.ID, Title: clipBytes(pr.Title, 200), Description: rr.Description, Base: pr.BaseBranch, Head: pr.HeadSha,
			}); err != nil {
				return err
			}
		}
		if err := core.WriteAudit(ctx, q, core.UserActor(by), "review_request.review_again", rr.ID.String(), nil); err != nil {
			return err
		}
		if _, err := q.ReopenCase(ctx, rr.CaseID); err != nil {
			return err
		}
		now, err := q.DBNow(ctx)
		if err != nil {
			return err
		}
		return s.queue.EnqueueReviewStart(ctx, tx, rr.ID, by.ID, now)
	})
	if err != nil {
		return ReviewRequest{}, err
	}
	return s.ReviewRequest(ctx, id)
}

// insertQARun queues a QA run for a review request: the whole change, or a case's task.
func (s *Service) insertQARun(ctx context.Context, tx pgx.Tx, q *dbq.Queries, by *uuid.UUID, actor core.Actor, rr dbq.ReviewRequest, task *uuid.UUID) (Run, error) {
	if s.roleOff("qa") {
		return Run{}, s.offErr("qa")
	}
	r, err := q.InsertRun(ctx, dbq.InsertRunParams{
		Role: "qa", RepoID: rr.RepoID, ReviewRequestID: &rr.ID, ReviewPartID: task, TokenBudget: int32(s.cfg.TokenBudget),
		Backend: s.cfg.Backend, Harness: s.cfg.Harness, CreatedBy: by,
		TimeLimitSeconds: int32(s.cfg.QATimeout.Seconds()),
	})
	if err != nil {
		return Run{}, err
	}
	if err := s.addReads(ctx, q, r.ID, rr.RepoID, "qa"); err != nil {
		return Run{}, err
	}
	data := map[string]any{"role": "qa", "reviewRequest": rr.ID.String()}
	if task != nil {
		data["part"] = task.String()
	}
	if err := core.WriteAudit(ctx, q, actor, "run.start", r.ID.String(), data); err != nil {
		return Run{}, err
	}
	if err := s.queue.EnqueueRun(ctx, tx, r.ID); err != nil {
		return Run{}, err
	}
	return runFrom(r), nil
}

func (s *Service) ReviewRequest(ctx context.Context, id uuid.UUID) (ReviewRequest, error) {
	rr, err := s.q.GetReviewRequest(ctx, id)
	if err != nil {
		return ReviewRequest{}, notFound(err)
	}
	return s.reviewRequestFrom(ctx, rr)
}

func (s *Service) ListReviewRequests(ctx context.Context, limit int) ([]ReviewRequest, error) {
	rows, err := s.q.ListReviewRequests(ctx, int32(min(max(limit, 1), 200)))
	if err != nil {
		return nil, err
	}
	out := make([]ReviewRequest, 0, len(rows))
	for _, rr := range rows {
		r, err := s.reviewRequestFrom(ctx, rr)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}

func (s *Service) reviewRequestFrom(ctx context.Context, rr dbq.ReviewRequest) (ReviewRequest, error) {
	repo, err := s.Repo(ctx, rr.RepoID)
	if err != nil {
		return ReviewRequest{}, err
	}
	out := ReviewRequest{ID: rr.ID, CaseID: rr.CaseID, Repo: repo, Title: rr.Title, Description: rr.Description, Base: rr.Base, Head: rr.Head, CreatedAt: rr.CreatedAt}
	runs, err := s.q.RunsForReviewRequest(ctx, &rr.ID)
	if err != nil {
		return out, err
	}
	if len(runs) > 0 {
		r := runFrom(runs[0])
		out.LatestRun = &r
	}
	c, err := s.q.LatestSplitForRequest(ctx, &rr.ID)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return out, err
	default:
		v, err := s.splitFrom(ctx, c)
		if err != nil {
			return out, err
		}
		out.Split = &v
	}
	if pr, err := s.q.PullRequestForReviewRequest(ctx, &rr.ID); err == nil {
		p := PullRequestFrom(pr)
		out.PullRequest = &p
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return out, err
	}
	rv, err := s.q.LatestReviewForRequest(ctx, &rr.ID)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return out, err
	default:
		v := reviewFrom(rv)
		out.Review = &v
	}
	return out, nil
}

// Runs

type Run struct {
	ID              uuid.UUID  `json:"id"`
	Role            string     `json:"role" enum:"qa,engineer,indexer,auditor,compactor,architect"`
	Status          string     `json:"status" enum:"queued,running,succeeded,failed,cancelled,timed_out"`
	RepoID          uuid.UUID  `json:"repoId"`
	ReviewRequestID *uuid.UUID `json:"reviewRequestId"`
	WorkItemID      *uuid.UUID `json:"workItemId"`
	// PartID is set for a run that does a part of split work, e.g. a large review's part.
	PartID      *uuid.UUID `json:"partId"`
	TokenBudget int        `json:"tokenBudget"`
	TokensUsed  int        `json:"tokensUsed"`
	Backend     string     `json:"backend"`
	Harness     string     `json:"harness"`
	CreatedAt   time.Time  `json:"createdAt"`
	StartedAt   *time.Time `json:"startedAt"`
	SubmittedAt *time.Time `json:"submittedAt"`
	FinishedAt  *time.Time `json:"finishedAt"`
	// Deadline: when the run is stopped. It's its start plus its time limit, moved by the time its
	// model calls waited for a slot, up to three times the limit (D84).
	Deadline         time.Time `json:"deadline"`
	TimeLimitSeconds int       `json:"timeLimitSeconds" doc:"The run's working time; waiting for the model is added to its deadline"`
	Error            string    `json:"error"`
	// ContinuesRunID: the Engineer run whose paused task this one continues, once people decided
	// on that run's dependencies (D99).
	ContinuesRunID *uuid.UUID `json:"continuesRunId"`
	// ChangeSetID: the change set a QA run reviews before the ack (D102).
	ChangeSetID *uuid.UUID `json:"changeSetId"`
	// DesignID: the design an Architect run drafts (D103).
	DesignID *uuid.UUID `json:"designId"`
	// FindingCheckID: the check of one finding an Auditor run makes (D104).
	FindingCheckID *uuid.UUID `json:"findingCheckId"`
}

func runFrom(r dbq.Run) Run {
	return Run{
		ID: r.ID, Role: r.Role, Status: r.Status, RepoID: r.RepoID, ReviewRequestID: r.ReviewRequestID, WorkItemID: r.WorkItemID, PartID: r.ReviewPartID,
		TokenBudget: int(r.TokenBudget), TokensUsed: int(r.TokensUsed), Backend: r.Backend, Harness: r.Harness,
		CreatedAt: r.CreatedAt, StartedAt: r.StartedAt, SubmittedAt: r.SubmittedAt, FinishedAt: r.FinishedAt,
		Deadline: r.Deadline, TimeLimitSeconds: int(r.TimeLimitSeconds), Error: r.Error, ContinuesRunID: r.ContinuesRunID,
		ChangeSetID: r.ChangeSetID, DesignID: r.DesignID, FindingCheckID: r.FindingCheckID,
	}
}

// RoleNames are the roles as people read them.
var RoleNames = map[string]string{"qa": "QA", "engineer": "Engineer", "indexer": "Indexer", "auditor": "Auditor", "compactor": "Compactor", "architect": "Architect"}

// Actor is the run as the author of what it does, in the audit log and in memory.
func (r Run) Actor() core.Actor {
	name := RoleNames[r.Role]
	if name == "" {
		name = r.Role
	}
	return core.Actor{Kind: "agent", ID: r.ID.String(), Name: name + " run"}
}

// LatestDeadline is the latest its deadline can move to: three times its time limit after its
// start. Backstops (the Kubernetes Job, the worker's outer bound) use it.
func (r Run) LatestDeadline() time.Time {
	if r.StartedAt == nil {
		return r.Deadline
	}
	return r.StartedAt.Add(3 * time.Duration(r.TimeLimitSeconds) * time.Second)
}

// Active reports whether the run may still act: started, not ended, before its deadline.
func (r Run) Active() bool { return r.Status == "running" && time.Now().Before(r.Deadline) }

func (s *Service) Run(ctx context.Context, id uuid.UUID) (Run, error) {
	r, err := s.q.GetRun(ctx, id)
	return runFrom(r), notFound(err)
}

func (s *Service) ListRuns(ctx context.Context, limit int) ([]Run, error) {
	rows, err := s.q.ListRuns(ctx, int32(min(max(limit, 1), 200)))
	out := make([]Run, len(rows))
	for i, r := range rows {
		out[i] = runFrom(r)
	}
	return out, err
}

// Start moves a queued run to running and creates its token. The secret is returned once,
// for the sandbox; only its hash is stored.
func (s *Service) Start(ctx context.Context, id uuid.UUID) (Run, string, error) {
	secret, hash, err := newToken()
	if err != nil {
		return Run{}, "", err
	}
	r, err := s.q.StartRun(ctx, dbq.StartRunParams{ID: id, TokenHash: hash})
	if err != nil {
		return Run{}, "", notFound(err)
	}
	return runFrom(r), secret, nil
}

// Finish ends a run: succeeded when it submitted its result, else failed with the reason.
// A run that ended already (cancelled, timed out) keeps its outcome.
func (s *Service) Finish(ctx context.Context, id uuid.UUID, status, reason string) (Run, error) {
	r, err := s.q.FinishRun(ctx, dbq.FinishRunParams{ID: id, Status: status, Error: reason})
	if errors.Is(err, pgx.ErrNoRows) {
		return s.Run(ctx, id)
	}
	if err == nil {
		s.Note(ctx, id, fmt.Sprintf("Run ended: %s.", strings.ReplaceAll(status, "_", " ")))
	}
	return runFrom(r), err
}

func (s *Service) Cancel(ctx context.Context, by core.User, id uuid.UUID) (Run, error) {
	var out Run
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		r, err := q.CancelRun(ctx, dbq.CancelRunParams{ID: id, Error: "Cancelled by " + by.DisplayName + "."})
		if errors.Is(err, pgx.ErrNoRows) {
			return core.Invalid("The run has ended already.")
		}
		if err != nil {
			return err
		}
		out = runFrom(r)
		return core.WriteAudit(ctx, q, core.UserActor(by), "run.cancel", id.String(), nil)
	})
	return out, err
}

// Change returns what a run works on: its repository, the commit it starts from and, for
// QA, the change's head. An Engineer run starts from its ticket's base and has no head yet.
func (s *Service) Change(ctx context.Context, run Run) (repo Repo, base, head string, err error) {
	if repo, err = s.Repo(ctx, run.RepoID); err != nil {
		return
	}
	switch {
	case run.Role == "indexer":
		sum, err := s.q.SummaryForRun(ctx, &run.ID)
		return repo, sum.CommitSha, sum.CommitSha, err
	case run.Role == "auditor" && run.FindingCheckID != nil:
		return repo, repo.DefaultBranch, repo.DefaultBranch, nil
	case run.Role == "auditor":
		a, err := s.q.RepoAuditForRun(ctx, &run.ID)
		return repo, a.CommitSha, a.CommitSha, err
	case run.Role == "compactor":
		c, err := s.q.CompactionForRun(ctx, &run.ID)
		return repo, c.CommitSha, c.CommitSha, err
	case run.Role == "architect":
		return repo, repo.DefaultBranch, repo.DefaultBranch, nil
	case run.ChangeSetID != nil:
		// QA on a change set of Zunft's own: its commits are put on top of its base (D102).
		cs, err := s.q.GetChangeSet(ctx, *run.ChangeSetID)
		return repo, cs.BaseSha, cs.BaseSha, err
	case run.ReviewRequestID != nil:
		rr, err := s.q.GetReviewRequest(ctx, *run.ReviewRequestID)
		return repo, rr.Base, rr.Head, err
	case run.WorkItemID != nil:
		// A follow-up fix for failed checks starts from the commit that failed (step 5b).
		if c, err := s.q.CheckForRun(ctx, &run.ID); err == nil {
			return repo, c.HeadSha, c.HeadSha, nil
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return repo, "", "", err
		}
		// A run that continues a paused task starts where the paused change started (D99).
		if base, ok, err := s.continuedBase(ctx, run); err != nil || ok {
			return repo, base, base, err
		}
		wi, err := s.q.GetWorkItem(ctx, *run.WorkItemID)
		return repo, wi.Base, wi.Base, err
	}
	return repo, "", "", errors.New("run without a review request or ticket")
}

// continuedBase is the commit a run that continues a paused task starts from: the paused change's
// base, if the paused run uploaded commits.
func (s *Service) continuedBase(ctx context.Context, run Run) (string, bool, error) {
	if run.ContinuesRunID == nil {
		return "", false, nil
	}
	cs, err := s.q.ChangeSetForRun(ctx, *run.ContinuesRunID)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && cs.BundleSize == 0) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return cs.BaseSha, true, nil
}

// ExpireOverdue ends runs that outlived their deadline, e.g. because their worker died.
func (s *Service) ExpireOverdue(ctx context.Context) (int, error) {
	ids, err := s.q.ExpireRunsPastDeadline(ctx)
	return len(ids), err
}

// Tokens

func newToken() (secret string, hash []byte, err error) {
	b := make([]byte, 20)
	if _, err := rand.Read(b); err != nil {
		return "", nil, err
	}
	secret = TokenPrefix + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b))
	h := sha256.Sum256([]byte(secret))
	return secret, h[:], nil
}

// ActiveRunForToken returns the run a token belongs to, if the run is still active.
func (s *Service) ActiveRunForToken(ctx context.Context, secret string) (Run, error) {
	if !strings.HasPrefix(secret, TokenPrefix) {
		return Run{}, core.ErrNotFound
	}
	h := sha256.Sum256([]byte(secret))
	r, err := s.q.GetRunByTokenHash(ctx, h[:])
	if err != nil {
		return Run{}, notFound(err)
	}
	run := runFrom(r)
	if !run.Active() {
		return Run{}, core.ErrNotFound
	}
	return run, nil
}

// Budget and transcript, used by the model proxy

// BudgetLeft reports whether the run may make another model call.
func (s *Service) BudgetLeft(ctx context.Context, id uuid.UUID) (bool, error) {
	r, err := s.Run(ctx, id)
	if err != nil {
		return false, err
	}
	return r.Active() && r.TokensUsed < r.TokenBudget, nil
}

// ExtendDeadline moves a running run's deadline by the time one of its model calls waited for a
// slot (D84): a busy model shouldn't use up the run's own time. It stops at LatestDeadline.
func (s *Service) ExtendDeadline(ctx context.Context, id uuid.UUID, waited time.Duration) error {
	if waited < time.Second {
		return nil
	}
	_, err := s.q.ExtendRunDeadline(ctx, dbq.ExtendRunDeadlineParams{ID: id, Seconds: waited.Seconds()})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // ended meanwhile
	}
	return err
}

// Charge adds a call's tokens to the run.
func (s *Service) Charge(ctx context.Context, id uuid.UUID, tokens int) error {
	if tokens <= 0 {
		return nil
	}
	_, err := s.q.ChargeRunTokens(ctx, dbq.ChargeRunTokensParams{ID: id, Tokens: int32(tokens)})
	return err
}

// Transcript records a model call: the messages new to this call, and the answer.
func (s *Service) Transcript(ctx context.Context, id uuid.UUID, input []json.RawMessage, output json.RawMessage) error {
	if len(input) > 0 {
		if err := s.event(ctx, id, "input", map[string]any{"messages": input}); err != nil {
			return err
		}
	}
	if len(output) > 0 {
		return s.event(ctx, id, "output", map[string]any{"message": output})
	}
	return nil
}

// Tool records a call to one of Zunft's MCP tools.
func (s *Service) Tool(ctx context.Context, id uuid.UUID, name string, input any, result string, failed bool) {
	if err := s.event(ctx, id, "tool", map[string]any{"name": name, "input": input, "result": result, "failed": failed}); err != nil {
		s.log.Warn("record tool call", "run", id, "err", err)
	}
}

// Note records something the runner or Zunft says about the run.
func (s *Service) Note(ctx context.Context, id uuid.UUID, text string) {
	if err := s.event(ctx, id, "note", map[string]any{"text": text}); err != nil {
		s.log.Warn("record run note", "run", id, "err", err)
	}
}

func (s *Service) event(ctx context.Context, id uuid.UUID, kind string, data any) error {
	b, err := json.Marshal(data)
	if err != nil {
		return err
	}
	return s.q.InsertRunEvent(ctx, dbq.InsertRunEventParams{RunID: id, Kind: kind, Data: b})
}

// TranscriptRetention is how long a run's transcript is kept (D25): it can hold personal data
// from tickets and logs.
const TranscriptRetention = 90 * 24 * time.Hour

// PruneTranscripts deletes the transcripts' events from before a time, in batches. The runs
// themselves stay, with what they led to.
func (s *Service) PruneTranscripts(ctx context.Context, before time.Time) (int64, error) {
	const batch = 10_000
	var total int64
	for {
		n, err := s.q.DeleteRunEventsBefore(ctx, dbq.DeleteRunEventsBeforeParams{Before: before, MaxRows: batch})
		total += n
		if err != nil || n < batch {
			return total, err
		}
	}
}

type Event struct {
	ID   int64           `json:"id"`
	At   time.Time       `json:"at"`
	Kind string          `json:"kind" enum:"input,output,tool,note"`
	Data json.RawMessage `json:"data"`
}

func (s *Service) Events(ctx context.Context, id uuid.UUID, after int64, limit int) ([]Event, error) {
	rows, err := s.q.ListRunEvents(ctx, dbq.ListRunEventsParams{RunID: id, After: after, MaxRows: int32(min(max(limit, 1), 1000))})
	out := make([]Event, len(rows))
	for i, e := range rows {
		out[i] = Event{ID: e.ID, At: e.At, Kind: e.Kind, Data: e.Data}
	}
	return out, err
}

// Briefing: what the runner needs to start the harness

//go:embed roles/*.md
var roleFiles embed.FS

var roleTemplates = template.Must(template.ParseFS(roleFiles, "roles/*.md"))

type Briefing struct {
	RunID uuid.UUID `json:"runId"`
	Role  string    `json:"role"`
	// Reads names the other repositories the run may read (D90, D91): the runner checks them out
	// next to the run's own, under neighbours/<name>, before the agent starts.
	Reads           []string  `json:"reads,omitempty"`
	Title           string    `json:"title"`
	Repo            string    `json:"repo"`
	Base            string    `json:"base"`
	Head            string    `json:"head"`
	Prompt          string    `json:"prompt"`
	Harness         string    `json:"harness"`
	Model           string    `json:"model"`
	ContextWindow   int       `json:"contextWindow"`
	ReasoningEffort string    `json:"reasoningEffort"`
	Deadline        time.Time `json:"deadline"`
	// ReadOnly roles (QA) get no file-editing tools.
	ReadOnly bool `json:"readOnly"`
	// Engineer runs: the branch to commit on, and who the commits are by.
	Branch         string `json:"branch,omitempty"`
	GitAuthorName  string `json:"gitAuthorName,omitempty"`
	GitAuthorEmail string `json:"gitAuthorEmail,omitempty"`
	// Reminder is what the runner tells an agent that stopped without submitting.
	Reminder string `json:"reminder"`
	// Dependencies are the requests the runner repeats before the agent starts (D99).
	Dependencies []DependencyReplay `json:"dependencies,omitempty"`
	// Continue: the run continues a paused task; the runner puts the paused change's commits on
	// the branch first (GET /run/v1/previous-change).
	Continue bool `json:"continue,omitempty"`
	// Parts are the changes in other repositories the run starts from (D92): the runner puts
	// each on the branch in the repository's checkout (GET /run/v1/previous-change?repo=).
	Parts []RepoPart `json:"parts,omitempty"`
}

// reminders tell an agent that stopped without submitting how to do it.
// crushToolPrefix is how Crush names an MCP server's tools: mcp__<server>__<tool>. The runner
// registers Zunft's MCP as "zunft", so search_memory is mcp__zunft__search_memory in a run.
// Prompts and reminders use these names, so the agent doesn't have to guess them.
const crushToolPrefix = "mcp__zunft__"

// reminders take the tool prefix as their argument.
var reminders = map[string]string{
	"engineer":  `You haven't submitted your result yet. Commit your change (git add -A && git commit -m "…"), then call the %[1]ssubmit_result tool now, once. Its arguments look like this: {"summary": "What you changed and why, and how you tested it."}. If the ticket is unclear, add "question": "What an engineer should decide."`,
	"indexer":   `You haven't submitted the summary yet. Call the %[1]ssubmit_summary tool now, once. Its arguments look like this: {"purpose": "What the repository is for, in 2 to 4 sentences.", "kind": "service", "languages": ["Go"], "build": "make build", "test": "go test ./...", "structure": [{"path": "cmd/api", "description": "the server's main"}], "offers": ["HTTP API /v1/invoices"], "uses": ["Postgres"], "services": [{"name": "billing-api", "workloads": ["payments/Deployment/billing-api"], "images": ["ghcr.io/example-org/billing-api"], "evidence": ["deploy/billing.yaml"]}], "connections": [{"to": "payments/ledger", "kind": "calls", "path": "deploy/billing.yaml", "line": 14, "quote": "http://ledger.payments.svc:8080", "note": "LEDGER_URL points at the ledger service."}], "unmatched": []}. Lists are lists of strings, except structure, services, connections and unmatched.`,
	"compactor": `You haven't submitted the check yet. Judge each finding with %[1]sjudge_finding if you haven't, then call the %[1]ssubmit_compaction tool now, once. Its arguments look like this: {"note": "Which repositories you read, and what you couldn't check."}.`,
	"auditor":   `You haven't submitted the audit yet. Report each problem you found with %[1]sreport_finding if you haven't, then call the %[1]ssubmit_audit tool now, once. Its arguments look like this: {"note": "What you looked at, and what you didn't get to."}.`,
	"architect": `You haven't submitted the design yet. Call the %[1]ssubmit_design tool now, once. Its arguments look like this: {"summary": "The problem and what you recommend.", "options": [{"title": "Verify in billing-api", "approach": "What changes where.", "pros": ["…"], "cons": ["…"], "evidence": [{"repo": "billing-api", "path": "internal/webhooks/handler.go", "line": 42, "quote": "func (h *Handler) Receive(", "note": "where webhooks come in"}]}], "recommended": 0, "risks": ["…"], "tickets": [{"title": "Verify webhook signatures", "repo": "billing-api", "description": "What the Engineer changes.", "done": ["Unsigned webhooks get a 401"]}]}.`,
	"qa":        `You haven't submitted your review yet. Call the %[1]ssubmit_review tool now, once. Its arguments look like this: {"verdict": "comment", "summary": "What the change does and your main points.", "comments": [{"path": "stats/stats.go", "line": 12, "severity": "major", "body": "What to change and why."}], "missingTests": ["Median with an empty slice"]}. comments is a list, and line is one number.`,
}

func (s *Service) Briefing(ctx context.Context, run Run) (Briefing, error) {
	repo, err := s.Repo(ctx, run.RepoID)
	if err != nil {
		return Briefing{}, err
	}
	b := Briefing{
		RunID: run.ID, Role: run.Role, Repo: repo.Name, Harness: run.Harness, Model: s.cfg.Model,
		ContextWindow: s.cfg.ContextWindow, ReasoningEffort: s.cfg.ReasoningEffort, Deadline: run.Deadline,
		ReadOnly: run.Role == "qa" || run.Role == "indexer" || run.Role == "auditor" || run.Role == "compactor" || run.Role == "architect", Reminder: fmt.Sprintf(reminders[run.Role], crushToolPrefix),
	}
	vars := map[string]string{"Repo": repo.Name, "Tools": crushToolPrefix, "Summary": s.summaryFor(ctx, repo.ID)}
	switch {
	case run.Role == "indexer":
		sum, err := s.q.SummaryForRun(ctx, &run.ID)
		if err != nil {
			return b, err
		}
		b.Base, b.Head = sum.CommitSha, sum.CommitSha
		b.Title = "Summary of " + repo.Name
		vars["Commit"], vars["DefaultBranch"] = sum.CommitSha, repo.DefaultBranch
		vars["Summary"] = "" // it writes the new one
		if s.known != nil {
			if vars["Known"], err = s.known(ctx, repo.ID); err != nil {
				return b, err
			}
		}
	case run.Role == "auditor" && run.FindingCheckID != nil:
		if err := s.findingCheckBriefing(ctx, run, repo, &b, vars); err != nil {
			return b, err
		}
	case run.Role == "auditor":
		a, err := s.q.RepoAuditForRun(ctx, &run.ID)
		if err != nil {
			return b, err
		}
		b.Base, b.Head = a.CommitSha, a.CommitSha
		b.Title = "Audit of " + repo.Name
		vars["Commit"], vars["DefaultBranch"] = a.CommitSha, repo.DefaultBranch
		if vars["Findings"], err = s.openFindingsFor(ctx, repo.ID); err != nil {
			return b, err
		}
		if vars["Dismissed"], err = s.dismissedFindingsFor(ctx, repo.ID); err != nil {
			return b, err
		}
		if s.neighbours != nil {
			if vars["Neighbours"], err = s.neighbours(ctx, repo.ID, "auditor"); err != nil {
				return b, err
			}
		}
	case run.Role == "compactor":
		c, err := s.compactorBriefing(ctx, run, vars)
		if err != nil {
			return b, err
		}
		b.Base, b.Head = c.Commit, c.Commit
		b.Title = "Findings of " + repo.Name + " against related repositories"
		vars["Commit"], vars["DefaultBranch"] = c.Commit, repo.DefaultBranch
	case run.Role == "architect" && run.DesignID != nil:
		if err := s.architectBriefing(ctx, run, repo, &b, vars); err != nil {
			return b, err
		}
	case run.ChangeSetID != nil:
		// QA reviews a change of Zunft's own before the ack (D102).
		if err := s.qaChangeBriefing(ctx, run, &b, vars); err != nil {
			return b, err
		}
	case run.ReviewRequestID != nil:
		rr, err := s.q.GetReviewRequest(ctx, *run.ReviewRequestID)
		if err != nil {
			return b, err
		}
		b.Base, b.Head = rr.Base, rr.Head
		vars["Title"], vars["Description"], vars["Base"], vars["Head"] = rr.Title, rr.Description, rr.Base, rr.Head
		b.Title = rr.Title
		// The repositories that call or use this one, which QA may read (D89, D91).
		if vars["Neighbours"], err = s.readsText(ctx, run.ID); err != nil {
			return b, err
		}
	case run.WorkItemID != nil:
		wi, err := s.q.GetWorkItem(ctx, *run.WorkItemID)
		if err != nil {
			return b, err
		}
		b.Base, b.Head = wi.Base, wi.Base
		b.Branch = BranchName(wi.ID, wi.Title)
		b.GitAuthorName, b.GitAuthorEmail = s.cfg.GitAuthorName, s.cfg.GitAuthorEmail
		vars["Title"], vars["Description"], vars["Base"], vars["Branch"] = wi.Title, wi.Description, wi.Base, b.Branch
		// A follow-up fix for failed checks: on the pull request's branch, at the commit that
		// failed, with what failed (step 5b).
		if c, err := s.q.CheckForRun(ctx, &run.ID); err == nil {
			pr, err := s.q.GetPullRequest(ctx, c.PullRequestID)
			if err != nil {
				return b, err
			}
			b.Base, b.Head, vars["Base"] = c.HeadSha, c.HeadSha, c.HeadSha
			vars["Checks"], vars["Pull"] = checksBriefing(checksFrom(c), pr), fmt.Sprint(pr.Number)
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return b, err
		}
		// A run that continues a paused task: from the paused change, told what people decided
		// on its dependencies (D99).
		if run.ContinuesRunID != nil {
			if base, ok, err := s.continuedBase(ctx, run); err != nil {
				return b, err
			} else if ok {
				b.Base, b.Head, vars["Base"], b.Continue = base, base, base, true
			}
			if vars["Continuation"], err = s.continuationText(ctx, *run.ContinuesRunID); err != nil {
				return b, err
			}
		}
		if b.Parts, err = s.partsFor(ctx, run); err != nil {
			return b, err
		}
		var changed []string
		for _, p := range b.Parts {
			changed = append(changed, p.Repo)
		}
		vars["ChangedRepos"] = strings.Join(changed, ", ")
		b.Title = wi.Title
		// The repositories related to this one, which the Engineer may read (D91).
		if vars["Neighbours"], err = s.readsText(ctx, run.ID); err != nil {
			return b, err
		}
	default:
		return b, errors.New("run without a review request or ticket")
	}
	if s.jira != nil && run.Role != "indexer" && run.Role != "auditor" && run.Role != "compactor" {
		if err := s.briefIssues(ctx, vars); err != nil {
			return b, err
		}
	}
	// Addresses in the ticket or the change's description may be fetched as they are.
	if err := s.AddWebURLs(ctx, run.ID, "briefing", URLsIn(vars["Title"]+"\n"+vars["Description"])); err != nil {
		return b, err
	}
	name := run.Role + ".md"
	if run.ChangeSetID != nil {
		name = "qa-change.md"
	}
	if run.FindingCheckID != nil {
		name = "auditor-check.md"
	}
	if run.PartID != nil {
		if name, err = s.partBriefing(ctx, run, vars); err != nil {
			return b, err
		}
	}
	reads, err := s.RunReads(ctx, run.ID)
	if err != nil {
		return b, err
	}
	if s.deps != nil {
		if b.Dependencies, err = s.dependencyReplays(ctx, run); err != nil {
			return b, err
		}
	}
	for _, r := range reads {
		b.Reads = append(b.Reads, r.Name)
	}
	var prompt bytes.Buffer
	err = roleTemplates.ExecuteTemplate(&prompt, name, vars)
	b.Prompt = prompt.String()
	return b, err
}

// The most of one issue a run's briefing carries, in characters.
const briefingIssueSize = 4000

// briefIssues adds the Jira issues the task's title, description and branch mention, and whether
// any project is connected, for the hint to search_jira.
func (s *Service) briefIssues(ctx context.Context, vars map[string]string) error {
	connected, err := s.jira.Connected(ctx)
	if err != nil || !connected {
		return err
	}
	vars["Jira"] = "yes"
	issues, more, err := s.jira.Mentioned(ctx, vars["Title"], vars["Description"], vars["Head"])
	if err != nil {
		return err
	}
	var parts []string
	for _, is := range issues {
		parts = append(parts, strings.TrimSpace(is.Text(briefingIssueSize)))
	}
	if len(more) > 0 {
		parts = append(parts, "Also mentioned: "+strings.Join(more, ", ")+". Read them with "+crushToolPrefix+"get_jira_issue.")
	}
	vars["Issues"] = strings.Join(parts, "\n\n")
	return nil
}
