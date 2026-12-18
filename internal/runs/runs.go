// Package runs is what every agent run shares: the repositories runs work on, the run lifecycle
// with its token, budget and transcript, the kinds of run there are, the briefing a runner
// starts from, and what a run may read. What an agent does with its runs is in the agent's own
// package (indexer, audit, compactor, architect, engineer, qa), which registers the work of its
// kinds here (Handle) and builds on this package; this one knows none of them (D107).
package runs

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zunft/internal/core"
	"zunft/internal/db/dbq"
	"zunft/internal/enum"
	"zunft/internal/jira"
)

// TokenPrefix marks run tokens, so they're never mistaken for personal tokens.
const TokenPrefix = "zrt_"

// Config holds the settings for runs, the agents' included: each agent's package reads its own
// from here.
type Config struct {
	Backend         string        // where runs execute: "process" (the runner on this machine)
	Harness         string        // "opencode"
	TokenBudget     int           // model tokens per run
	QATimeout       time.Duration // time limit of a QA run
	EngineerTimeout time.Duration // time limit of an Engineer run
	// QABeforeAck: QA reviews each checked change set before it waits for the ack (D102).
	QABeforeAck bool
	// ArchitectTimeout is the time limit of an Architect run (D103).
	ArchitectTimeout time.Duration
	// OpenCodeReview: run alibaba/open-code-review (native mode) in parallel to QA's review of a
	// pull request, and merge its findings into QA's review before it is posted (D134). Needs
	// the ocr CLI and config/ocr in the runner image (and your laptop's runner, when working on it).
	ReviewOCR bool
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
	// all of a split review's runs may use together.
	ReviewPartTokens  int
	ReviewMaxParts    int
	ReviewParallel    int
	ReviewTokenBudget int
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

// Enqueuer starts background work in the same transaction that creates it: a run, and what
// follows when one ended. The agents' packages have queues of their own for their work.
type Enqueuer interface {
	EnqueueRun(ctx context.Context, tx pgx.Tx, runID uuid.UUID) error
	// EnqueueRunEnded queues what follows a run's end (recording what it reported, moving on
	// what waited for it). Whatever ends a run queues it in the transaction that ends the run,
	// so it happens for every run, also when the process ending it dies right after.
	EnqueueRunEnded(ctx context.Context, tx pgx.Tx, runID uuid.UUID) error
}

type Service struct {
	pool  *pgxpool.Pool
	q     *dbq.Queries
	cfg   Config
	queue Enqueuer
	log   *slog.Logger
	// work is what each kind's package does for its runs (Handle).
	work map[Kind]Work
	// jira: the Jira issues a task mentions go into its briefing (step 9d); nil: no Jira.
	jira *jira.Service
	// reads: the repositories a run may read besides its own (D91); nil: none.
	reads func(ctx context.Context, repo uuid.UUID, role string) ([]ReadRepo, error)
	// summaries: what the Indexer wrote about repositories, for briefings; nil: nothing.
	summaries Summaries
	// dependencies: what a run's briefing says about dependencies (D99, D120); nil: nothing.
	dependencies func(ctx context.Context, run Run) (DependencyBrief, error)
}

// WithJira lets briefings carry the Jira issues a task mentions.
func (s *Service) WithJira(j *jira.Service) { s.jira = j }

// Summaries is what the Indexer wrote about repositories, as briefings use it. The Indexer's
// package builds on this one, so it comes in from outside.
type Summaries interface {
	// BriefingText is a repository's newest summary as text for a briefing; "" without one.
	BriefingText(ctx context.Context, repo uuid.UUID) string
	// Facts is what the newest finished summary of each repository says, by repository.
	Facts(ctx context.Context) (map[uuid.UUID]RepoFacts, error)
}

// RepoFacts is what the Indexer wrote about a repository that other packages build on: what it
// is for, and what it uses.
type RepoFacts struct {
	Purpose string
	Uses    []string
}

// WithSummaries lets briefings say what the Indexer wrote about a run's repository and about
// those it may read.
func (s *Service) WithSummaries(sum Summaries) { s.summaries = sum }

// RepoFacts is what the Indexer wrote about each repository it has summarized, by repository.
func (s *Service) RepoFacts(ctx context.Context) (map[uuid.UUID]RepoFacts, error) {
	if s.summaries == nil {
		return map[uuid.UUID]RepoFacts{}, nil
	}
	return s.summaries.Facts(ctx)
}

// WithDependencies lets a run's briefing name the dependency requests its runner repeats before
// the agent starts (D99), and tell the agent which commands are approved for its repository (D120).
func (s *Service) WithDependencies(f func(ctx context.Context, run Run) (DependencyBrief, error)) {
	s.dependencies = f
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
	if cfg.ReviewTokenBudget <= 0 {
		cfg.ReviewTokenBudget = 10_000_000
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
	return &Service{pool: pool, q: dbq.New(pool), cfg: cfg, queue: queue, log: log, work: map[Kind]Work{}}
}

func (s *Service) Config() Config { return s.cfg }

// ErrRunsOff: this deployment doesn't run agents (ZUNFT_RUN_BACKEND=none).
var ErrRunsOff = core.Invalid("Agent runs are off in this deployment (ZUNFT_RUN_BACKEND=none).")

// RoleOn reports whether runs of a role may start: runs are on, and ZUNFT_RUN_ROLES names the
// role or nothing.
func (s *Service) RoleOn(role string) bool {
	return s.cfg.Backend != "none" && (len(s.cfg.Roles) == 0 || slices.Contains(s.cfg.Roles, role))
}

// OffErr says why runs of a role may not start.
func (s *Service) OffErr(role string) error {
	if s.cfg.Backend == "none" {
		return ErrRunsOff
	}
	return core.Invalid(RoleName(role) + " runs are off in this deployment (ZUNFT_RUN_ROLES).")
}

var gitRef = regexp.MustCompile(`^[A-Za-z0-9._/@^~-]+$`)

// ValidRef reports whether s can be a branch, tag or commit to hand to git.
func ValidRef(s string) bool { return gitRef.MatchString(s) && !strings.HasPrefix(s, "-") }

type Run struct {
	ID              uuid.UUID      `json:"id"`
	Role            string         `json:"role" enum:"qa,engineer,indexer,auditor,compactor,architect"`
	Status          enum.RunStatus `json:"status" enum:"queued,running,succeeded,failed,cancelled,timed_out"`
	RepoID          uuid.UUID      `json:"repoId"`
	ReviewRequestID *uuid.UUID     `json:"reviewRequestId"`
	WorkItemID      *uuid.UUID     `json:"workItemId"`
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
	// Reason: why the run was started. It is set once, when the run is created.
	Reason enum.RunReason `json:"reason" enum:"start,checks,conflict,dependencies,answer,revision" doc:"start: its work from the start, also when started again or retried; checks: the Engineer fixes failed checks of the task's pull request; conflict: it rebases a branch that can't merge; dependencies, answer, revision: it goes on from an earlier run's commits, after a decision on dependencies, an answer to its question, or QA's request for changes"`
	// ContinuesRunID: the Engineer run whose commits this one goes on from, for a reason that
	// continues one (D99, D100, D102).
	ContinuesRunID *uuid.UUID `json:"continuesRunId"`
	// ChangeSetID: the change set a QA run reviews before the ack (D102).
	ChangeSetID *uuid.UUID `json:"changeSetId"`
	// DesignID: the design an Architect run drafts (D103).
	DesignID *uuid.UUID `json:"designId"`
	// FindingCheckID: the check of one finding an Auditor run makes (D104).
	FindingCheckID *uuid.UUID `json:"findingCheckId"`
}

func RunFrom(r dbq.Run) Run {
	return Run{
		ID: r.ID, Role: r.Role, Status: r.Status, RepoID: r.RepoID, ReviewRequestID: r.ReviewRequestID, WorkItemID: r.WorkItemID, PartID: r.ReviewPartID,
		TokenBudget: int(r.TokenBudget), TokensUsed: int(r.TokensUsed), Backend: r.Backend, Harness: r.Harness,
		CreatedAt: r.CreatedAt, StartedAt: r.StartedAt, SubmittedAt: r.SubmittedAt, FinishedAt: r.FinishedAt,
		Deadline: r.Deadline, TimeLimitSeconds: int(r.TimeLimitSeconds), Error: r.Error, Reason: r.Reason, ContinuesRunID: r.ContinuesRunID,
		ChangeSetID: r.ChangeSetID, DesignID: r.DesignID, FindingCheckID: r.FindingCheckID,
	}
}

// Actor is the run as the author of what it does, in the audit log and in memory.
func (r Run) Actor() core.Actor {
	return core.Actor{Kind: "agent", ID: r.ID.String(), Name: RoleName(r.Role) + " run"}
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
func (r Run) Active() bool { return r.Status == enum.RunRunning && time.Now().Before(r.Deadline) }

func (s *Service) Run(ctx context.Context, id uuid.UUID) (Run, error) {
	r, err := s.q.GetRun(ctx, id)
	return RunFrom(r), core.NotFound(err)
}

func (s *Service) ListRuns(ctx context.Context, limit int) ([]Run, error) {
	rows, err := s.q.ListRuns(ctx, int32(min(max(limit, 1), 200)))
	out := make([]Run, len(rows))
	for i, r := range rows {
		out[i] = RunFrom(r)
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
		return Run{}, "", core.NotFound(err)
	}
	return RunFrom(r), secret, nil
}

// Finish ends a run: succeeded when it submitted its result, else failed with the reason.
// A run that ended already (cancelled, timed out) keeps its outcome.
func (s *Service) Finish(ctx context.Context, id uuid.UUID, status enum.RunStatus, reason string) (Run, error) {
	var out Run
	err := dbq.InTx(ctx, s.pool, func(tx pgx.Tx, q *dbq.Queries) error {
		r, err := q.FinishRun(ctx, dbq.FinishRunParams{ID: id, Status: status, Error: reason})
		if err != nil {
			return err
		}
		out = RunFrom(r)
		return s.queue.EnqueueRunEnded(ctx, tx, id)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return s.Run(ctx, id)
	}
	if err == nil {
		s.Note(ctx, id, fmt.Sprintf("Run ended: %s.", strings.ReplaceAll(string(status), "_", " ")))
	}
	return out, err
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
		out = RunFrom(r)
		if err := core.WriteAudit(ctx, q, core.UserActor(by), "run.cancel", id.String(), nil); err != nil {
			return err
		}
		return s.queue.EnqueueRunEnded(ctx, tx, id)
	})
	return out, err
}

// Stop cancels a run that is queued or running because what it was started for is gone, in the
// caller's transaction: why is shown as the run's error. false: the run had ended already.
func (s *Service) Stop(ctx context.Context, tx pgx.Tx, actor core.Actor, id uuid.UUID, why string) (bool, error) {
	q := s.q.WithTx(tx)
	if _, err := q.CancelRun(ctx, dbq.CancelRunParams{ID: id, Error: why}); errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	if err := core.WriteAudit(ctx, q, actor, "run.cancel", id.String(), map[string]any{"why": why}); err != nil {
		return false, err
	}
	return true, s.queue.EnqueueRunEnded(ctx, tx, id)
}

// errNoKind: the run isn't attached to anything Zunft knows how to work on.
var errNoKind = errors.New("run without a review request, ticket or other work")

// Change returns what a run works on: its repository, the commit it starts from and the head of
// the change it looks at.
func (s *Service) Change(ctx context.Context, run Run) (repo Repo, base, head string, err error) {
	if repo, err = s.Repo(ctx, run.RepoID); err != nil {
		return
	}
	w, err := s.workOf(run)
	if err != nil {
		return repo, "", "", err
	}
	base, head, err = s.change(ctx, w, run, repo)
	return
}

// change is what a run works on, as its kind's package says; without a word from it, the
// repository as it is now.
func (s *Service) change(ctx context.Context, w Work, run Run, repo Repo) (base, head string, err error) {
	if w.Change == nil {
		return repo.DefaultBranch, repo.DefaultBranch, nil
	}
	return w.Change(ctx, run, repo)
}

// ExpireOverdue ends runs that outlived their deadline, e.g. because their worker died.
func (s *Service) ExpireOverdue(ctx context.Context) (int, error) {
	n := 0
	err := dbq.InTx(ctx, s.pool, func(tx pgx.Tx, q *dbq.Queries) error {
		ids, err := q.ExpireRunsPastDeadline(ctx)
		if err != nil {
			return err
		}
		for _, id := range ids {
			if err := s.queue.EnqueueRunEnded(ctx, tx, id); err != nil {
				return err
			}
		}
		n = len(ids)
		return nil
	})
	return n, err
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
		return Run{}, core.NotFound(err)
	}
	run := RunFrom(r)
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
