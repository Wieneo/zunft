// Package dependencies gets runs the dependencies they ask for (D99). Runs have no internet. An agent asks for a command to run with
// the dependency files it names; the worker runs it in a fetch sandbox that reaches the internet
// but holds none of the code, and the runner unpacks what the command wrote into the run. Zunft
// knows no language or package format: the agent picks the command and the files.
//
// A request goes through on its own when its command is approved (by the deployment for every
// repository, or by a person for this one), and its files are the run's base commit's or contents
// a person approved. Otherwise a person decides in the run's case whenever they get to it: the
// run doesn't wait. An Engineer run then ends with its change paused, and once every decision is
// in, a new run continues the task, with what was approved in its sandbox.
//
// Agents word the command that installs the same dependencies each in their own way, so one
// decision settles more than the request it is made on (D120): approving also lets the requests
// through that then need no one, and replaces those for other commands whose files the approved
// one covers; a rejection is remembered for the same command with the same files. Agents are told
// the approved commands, so they ask in the words that need no one.
package dependencies

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zunft/internal/core"
	"zunft/internal/db/dbq"
	"zunft/internal/enum"
	"zunft/internal/runs"
)

// FetchTokenPrefix starts a fetch sandbox's token, so it's never mistaken for a run's.
const FetchTokenPrefix = "zft_"

const (
	maxDependencyCommand = 1000
	maxDependencyReason  = 2000
	// maxAgentReason is what a person sees of an agent's reason without unfolding it in the UI
	// (D121); a person's reason for a decision keeps maxDependencyReason.
	maxAgentReason     = 300
	maxDependencyPaths = 20
	// MaxDependencyBytes is the most a request's files may hold together.
	MaxDependencyBytes = 4 << 20
)

// DependencyQueue starts the worker's part of a request: comparing its files with the base
// commit, and the fetch.
type DependencyQueue interface {
	EnqueueDependencyCheck(ctx context.Context, tx pgx.Tx, id uuid.UUID) error
	EnqueueDependencyFetch(ctx context.Context, tx pgx.Tx, id uuid.UUID) error
}

type Service struct {
	pool *pgxpool.Pool
	q    *dbq.Queries
	runs *runs.Service
	log  *slog.Logger
	// deps starts the worker's part of requests; nil: runs can't ask for any.
	deps DependencyQueue
	// settled continues what waited for a run's requests.
	settled func(ctx context.Context, runID uuid.UUID) error
	// everywhere are the commands the deployment approves for every repository (D120).
	everywhere []string
}

// New makes the service and lets a run's briefing name the requests its runner repeats before
// the agent starts, and the commands approved for its repository. Runs can ask for dependencies
// once Enable gave it a queue.
func New(pool *pgxpool.Pool, rs *runs.Service, log *slog.Logger) *Service {
	s := &Service{pool: pool, q: dbq.New(pool), runs: rs, log: log}
	rs.WithDependencies(s.brief)
	return s
}

// Enable lets runs ask for dependencies; without it, they can't.
func (s *Service) Enable(q DependencyQueue) { s.deps = q }

// ApproveEverywhere sets the commands that need no person's approval in any repository when
// their files are unchanged, as the deployment lists them (D120).
func (s *Service) ApproveEverywhere(commands []string) { s.everywhere = commands }

// CommandsEverywhere are the commands the deployment approves for every repository.
func (s *Service) CommandsEverywhere() []string { return s.everywhere }

// commandApproved reports whether a command needs no person in a repository: the deployment
// approves it everywhere, or a person approved it for this repository.
func (s *Service) commandApproved(ctx context.Context, q *dbq.Queries, repo uuid.UUID, command string) (bool, error) {
	if slices.Contains(s.everywhere, command) {
		return true, nil
	}
	return q.DependencyCommandApproved(ctx, dbq.DependencyCommandApprovedParams{RepoID: repo, Command: command})
}

// ApprovedCommand is a command that goes through without a person when its files are unchanged.
type ApprovedCommand struct {
	Command string
	// Paths are the files it last ran with in the repository; none when it hasn't run there.
	Paths []string
}

// The most commands approved for a repository that agents are told: the newest.
const maxApprovedTold = 10

// ApprovedCommands lists the commands that need no person in a repository: those people approved
// for it, the newest first, then the deployment's for every repository.
func (s *Service) ApprovedCommands(ctx context.Context, repo uuid.UUID) ([]ApprovedCommand, error) {
	rows, err := s.q.ApprovedDependencyCommands(ctx, dbq.ApprovedDependencyCommandsParams{RepoID: repo, MaxRows: maxApprovedTold})
	if err != nil {
		return nil, err
	}
	var out []ApprovedCommand
	for _, r := range rows {
		out = append(out, ApprovedCommand{Command: r.Command, Paths: r.Paths})
	}
	for _, c := range s.everywhere {
		if !slices.ContainsFunc(out, func(a ApprovedCommand) bool { return a.Command == c }) {
			out = append(out, ApprovedCommand{Command: c})
		}
	}
	return out, nil
}

// CommandList writes commands for an agent, each as it has to be asked for: `go mod download`
// (with go.mod, go.sum), `npm ci`.
func CommandList(commands []ApprovedCommand) string {
	parts := make([]string, len(commands))
	for i, c := range commands {
		parts[i] = "`" + c.Command + "`"
		if len(c.Paths) > 0 {
			parts[i] += " (with " + strings.Join(c.Paths, ", ") + ")"
		}
	}
	return strings.Join(parts, ", ")
}

// WhenSettled sets what continues the work that waited for a run's dependency requests, once
// every decision on them is in and their fetches are done. It's called whenever one of those
// happens, so it must be safe to call again.
func (s *Service) WhenSettled(f func(ctx context.Context, runID uuid.UUID) error) { s.settled = f }

// settle continues what waited for a run's dependency requests.
func (s *Service) settle(ctx context.Context, runID uuid.UUID) error {
	if s.settled == nil {
		return nil
	}
	return s.settled(ctx, runID)
}

// DependencyInput is what an agent asks for.
type DependencyInput struct {
	Command string
	Paths   []string
	Reason  string
}

// DependencyFile is one of a request's files, as the run had it.
type DependencyFile struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

// FileChange is one of a request's files against the run's base commit.
type FileChange struct {
	Path   string `json:"path"`
	Change string `json:"change" enum:"unchanged,changed,new"`
	// Diff is a unified diff from the base commit's file; empty when it's unchanged.
	Diff string `json:"diff,omitempty"`
}

type DependencyRequest struct {
	ID     uuid.UUID `json:"id"`
	RunID  uuid.UUID `json:"runId"`
	RepoID uuid.UUID `json:"repoId"`
	// Repo, Role, RunStatus, WorkItemID and CaseID are filled where requests are listed for people.
	Repo       string         `json:"repo"`
	Role       string         `json:"role"`
	RunStatus  enum.RunStatus `json:"runStatus"`
	WorkItemID *uuid.UUID     `json:"workItemId"`
	// CaseID is the open case that lists the request among its decisions: the case of the ticket,
	// review or design its run works on, or of the finding the Auditor checks again. Without one
	// Work lists the request on its own (D125), so that every request that waits is in one place.
	CaseID    *uuid.UUID            `json:"caseId" doc:"The open case that lists the request among its decisions. None: the run belongs to no case (the Indexer's, an audit), or its case ended, and Work lists the request on its own"`
	Command   string                `json:"command"`
	Paths     []string              `json:"paths"`
	Reason    string                `json:"reason"`
	Replay    bool                  `json:"replay" doc:"Repeated by the runner before the agent started"`
	Status    enum.DependencyStatus `json:"status" enum:"files,checking,waiting,approved,fetching,ready,delivered,failed,rejected,skipped,cancelled,replaced"`
	Changes   []FileChange          `json:"changes"`
	BaseSHA   string                `json:"baseSha"`
	Automatic bool                  `json:"automatic" doc:"Went through without a person"`
	// CommandApproved: the command needs no one's approval in the repository: a person approved it
	// there before, or the deployment approves it everywhere.
	CommandApproved bool `json:"commandApproved"`
	// Settles is filled where requests are listed for people.
	Settles        []SettledRequest `json:"settles" doc:"The repository's other waiting requests that approving this one settles: those for the same command that then need no one, and those for other commands whose files this one covers"`
	DecidedAt      *time.Time       `json:"decidedAt"`
	DecisionReason string           `json:"decisionReason"`
	ExitCode       *int             `json:"exitCode"`
	Output         string           `json:"output"`
	Error          string           `json:"error"`
	ResultBytes    int64            `json:"resultBytes"`
	CreatedAt      time.Time        `json:"createdAt"`
	UpdatedAt      time.Time        `json:"updatedAt"`

	ContentKey string     `json:"-"`
	CacheKey   string     `json:"-"`
	Holder     string     `json:"-"`
	HolderURL  string     `json:"-"`
	DecidedBy  *uuid.UUID `json:"-"`
	// ReplacedBy is the request for an approved command that covers this one's files.
	ReplacedBy *uuid.UUID `json:"-"`
	// What the run works on besides a ticket, and its case whether open or not: a case shows the
	// request with the part of it that the run belongs to. Filled with CaseID.
	ReviewRequestID *uuid.UUID `json:"-"`
	DesignID        *uuid.UUID `json:"-"`
	RunCaseID       *uuid.UUID `json:"-"`
}

// SettledRequest is another request that a decision settles with the one it is made on.
type SettledRequest struct {
	ID      uuid.UUID             `json:"id"`
	RunID   uuid.UUID             `json:"runId"`
	Role    string                `json:"role"`
	Command string                `json:"command"`
	Outcome enum.DependencyStatus `json:"outcome" enum:"approved,replaced" doc:"approved: the same command, which then needs no one; replaced: another command, which isn't run"`
}

func dependencyRequestFrom(d dbq.DependencyRequest) DependencyRequest {
	out := DependencyRequest{
		ID: d.ID, RunID: d.RunID, RepoID: d.RepoID, Command: d.Command, Paths: d.Paths, Reason: d.Reason, Replay: d.Replay,
		Status: d.Status, BaseSHA: d.BaseSha, Automatic: d.Automatic, DecidedAt: d.DecidedAt, DecisionReason: d.DecisionReason,
		Output: d.Output, Error: d.Error, ResultBytes: d.ResultBytes, CreatedAt: d.CreatedAt, UpdatedAt: d.UpdatedAt,
		ContentKey: d.ContentKey, CacheKey: d.CacheKey, Holder: d.Holder, HolderURL: d.HolderUrl, DecidedBy: d.DecidedBy,
		ReplacedBy: d.ReplacedBy, Changes: []FileChange{}, Settles: []SettledRequest{},
	}
	if out.Paths == nil {
		out.Paths = []string{}
	}
	if d.ExitCode != nil {
		n := int(*d.ExitCode)
		out.ExitCode = &n
	}
	_ = json.Unmarshal(d.Changes, &out.Changes)
	return out
}

// Final reports whether nothing more happens to the request.
func (d DependencyRequest) Final() bool {
	switch d.Status {
	case enum.DependencyDelivered, enum.DependencyFailed, enum.DependencyRejected, enum.DependencySkipped, enum.DependencyCancelled, enum.DependencyReplaced:
		return true
	}
	return d.Status == enum.DependencyReady && !d.Automatic
}

func (s *Service) depsOn() error {
	if s.deps == nil {
		return core.Invalid("Runs can't get dependencies in this deployment.")
	}
	return nil
}

// cleanPaths checks the files a request names: relative paths inside the repository, outside
// .git, at most 20; sorted, without duplicates.
func cleanPaths(in []string) ([]string, error) {
	var out []string
	for _, p := range in {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		c := path.Clean(strings.TrimPrefix(p, "./"))
		if path.IsAbs(c) || c == "." || c == ".." || strings.HasPrefix(c, "../") || strings.Contains(c, "\\") {
			return nil, core.Invalid(fmt.Sprintf("%q isn't a path inside the repository; give paths relative to its root, e.g. go.mod.", p))
		}
		if c == ".git" || strings.HasPrefix(c, ".git/") || strings.Contains(c, "/.git/") {
			return nil, core.Invalid(fmt.Sprintf("%q is inside .git.", p))
		}
		out = append(out, c)
	}
	slices.Sort(out)
	out = slices.Compact(out)
	if len(out) == 0 {
		return nil, core.Invalid("Name the dependency files the command reads, e.g. go.mod and go.sum, or package.json and package-lock.json.")
	}
	if len(out) > maxDependencyPaths {
		return nil, core.Invalid(fmt.Sprintf("At most %d files.", maxDependencyPaths))
	}
	return out, nil
}

// RequestDependencies records what a run asks for. Asking again for the same command and files
// while that request is open returns it, and so does asking again for one that an approved
// command replaced. A replay is the runner repeating an earlier request before the agent starts;
// it never waits for a person.
func (s *Service) RequestDependencies(ctx context.Context, run runs.Run, in DependencyInput, replay bool) (DependencyRequest, error) {
	if err := s.depsOn(); err != nil {
		return DependencyRequest{}, err
	}
	command := strings.TrimSpace(in.Command)
	if command == "" || len(command) > maxDependencyCommand {
		return DependencyRequest{}, core.Invalid(fmt.Sprintf("The command must be 1 to %d characters, e.g. go mod download.", maxDependencyCommand))
	}
	paths, err := cleanPaths(in.Paths)
	if err != nil {
		return DependencyRequest{}, err
	}
	reason := strings.TrimSpace(in.Reason)
	if long, ok := core.TooLong("The reason", reason, maxAgentReason); ok {
		return DependencyRequest{}, core.Invalid(long + ".")
	}
	if open, err := s.q.OpenDependencyRequest(ctx, dbq.OpenDependencyRequestParams{RunID: run.ID, Command: command, Paths: paths}); err == nil {
		return dependencyRequestFrom(open), nil
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return DependencyRequest{}, err
	}
	d, err := s.q.InsertDependencyRequest(ctx, dbq.InsertDependencyRequestParams{
		RunID: run.ID, RepoID: run.RepoID, Command: command, Paths: paths, Reason: reason, Replay: replay,
	})
	if err != nil {
		return DependencyRequest{}, err
	}
	what := "Asked for dependencies"
	if replay {
		what = "Repeating the repository's last dependencies"
	}
	s.runs.Note(ctx, run.ID, fmt.Sprintf("%s: `%s` with %s.", what, command, strings.Join(paths, ", ")))
	return dependencyRequestFrom(d), nil
}

// DependencyRequest returns one request.
func (s *Service) DependencyRequest(ctx context.Context, id uuid.UUID) (DependencyRequest, error) {
	d, err := s.q.GetDependencyRequest(ctx, id)
	return dependencyRequestFrom(d), core.NotFound(err)
}

// RunnerDependencyWork is what the runner has to do for a request: send its files, or unpack its
// result from URL.
type RunnerDependencyWork struct {
	ID     uuid.UUID             `json:"id"`
	Status enum.DependencyStatus `json:"status"`
	Paths  []string              `json:"paths"`
	URL    string                `json:"url,omitempty"`
}

func (s *Service) DependencyWork(ctx context.Context, run runs.Run) ([]RunnerDependencyWork, error) {
	rows, err := s.q.RunnerDependencyWork(ctx, run.ID)
	out := make([]RunnerDependencyWork, len(rows))
	for i, d := range rows {
		out[i] = RunnerDependencyWork{ID: d.ID, Status: d.Status, Paths: d.Paths}
		if d.Status == enum.DependencyReady {
			out[i].URL = d.HolderUrl + "/deps/v1/" + d.ID.String() + "/result"
		}
	}
	return out, err
}

// ownRequest returns a request of the run.
func (s *Service) ownRequest(ctx context.Context, run runs.Run, id uuid.UUID) (dbq.DependencyRequest, error) {
	d, err := s.q.GetDependencyRequest(ctx, id)
	if err != nil {
		return d, core.NotFound(err)
	}
	if d.RunID != run.ID {
		return d, core.ErrNotFound
	}
	return d, nil
}

// UploadDependencyFiles takes the request's files from the runner, as the run has them; missing
// names the paths it doesn't have, which fails the request.
func (s *Service) UploadDependencyFiles(ctx context.Context, run runs.Run, id uuid.UUID, files []DependencyFile, missing []string) (DependencyRequest, error) {
	d, err := s.ownRequest(ctx, run, id)
	if err != nil {
		return DependencyRequest{}, err
	}
	if d.Status != enum.DependencyFiles {
		return dependencyRequestFrom(d), nil // sent already
	}
	if len(missing) > 0 {
		return s.FailDependencies(ctx, id, "The run has no "+strings.Join(missing, ", ")+": name files that exist in the repository.")
	}
	byPath := map[string]DependencyFile{}
	total := 0
	for _, f := range files {
		if !slices.Contains(d.Paths, f.Path) {
			return DependencyRequest{}, core.Invalid(f.Path + " isn't one of the request's files.")
		}
		if !utf8.ValidString(f.Content) {
			return s.FailDependencies(ctx, id, f.Path+" isn't a text file; dependency files are text.")
		}
		total += len(f.Content)
		byPath[f.Path] = f
	}
	if total > MaxDependencyBytes {
		return s.FailDependencies(ctx, id, fmt.Sprintf("The files hold %d KB; at most %d KB are allowed.", total/1024, MaxDependencyBytes/1024))
	}
	ordered := make([]DependencyFile, 0, len(d.Paths))
	for _, p := range d.Paths {
		f, ok := byPath[p]
		if !ok {
			return DependencyRequest{}, core.Invalid("The upload lacks " + p + ".")
		}
		ordered = append(ordered, f)
	}
	b, err := json.Marshal(ordered)
	if err != nil {
		return DependencyRequest{}, err
	}
	var out DependencyRequest
	err = dbq.InTx(ctx, s.pool, func(tx pgx.Tx, q *dbq.Queries) error {
		u, err := q.SetDependencyFiles(ctx, dbq.SetDependencyFilesParams{ID: id, RunID: run.ID, Files: b})
		if errors.Is(err, pgx.ErrNoRows) {
			return core.Invalid("The request has its files already.")
		}
		if err != nil {
			return err
		}
		out = dependencyRequestFrom(u)
		return s.deps.EnqueueDependencyCheck(ctx, tx, id)
	})
	return out, err
}

// DependencyFiles returns a request's files, as the run had them.
func (s *Service) DependencyFiles(ctx context.Context, id uuid.UUID) ([]DependencyFile, error) {
	d, err := s.q.GetDependencyRequest(ctx, id)
	if err != nil {
		return nil, core.NotFound(err)
	}
	var files []DependencyFile
	err = json.Unmarshal(d.Files, &files)
	return files, err
}

// DependencyKeys names what a request asks for (its repository, command and files), and its
// result in the workers' caches: that, and the runner image the command runs in.
func DependencyKeys(repo uuid.UUID, command string, files []DependencyFile, image string) (content, cache string) {
	h := sha256.New()
	fmt.Fprintf(h, "%s\n%s\n", repo, command)
	for _, f := range files {
		fmt.Fprintf(h, "%s\x00%d\x00%s", f.Path, len(f.Content), f.Content)
	}
	content = hex.EncodeToString(h.Sum(nil))
	c := sha256.Sum256([]byte(content + "\n" + image))
	return content, hex.EncodeToString(c[:])
}

// DependencyCheck is the worker's comparison of a request's files with the run's base commit.
type DependencyCheck struct {
	BaseSHA    string
	Changes    []FileChange
	ContentKey string
	CacheKey   string
}

// RecordDependencyCheck decides how a request goes on. It goes through on its own when its
// command is approved for the repository and its files are the base commit's, or contents a
// person approved with that command; then the fetch starts, and what the run asked for before in
// other words, for files this request covers, stops waiting for a person. A command with files
// that a person rejected before is rejected again without asking. Otherwise a person decides,
// except for a replay, which is skipped.
func (s *Service) RecordDependencyCheck(ctx context.Context, id uuid.UUID, c DependencyCheck) (DependencyRequest, error) {
	var out DependencyRequest
	var why string
	var withdrawn []dbq.DependencyRequest
	err := dbq.InTx(ctx, s.pool, func(tx pgx.Tx, q *dbq.Queries) error {
		d, err := q.GetDependencyRequest(ctx, id)
		if err != nil {
			return core.NotFound(err)
		}
		commandOK, err := s.commandApproved(ctx, q, d.RepoID, d.Command)
		if err != nil {
			return err
		}
		// A person's last decision on this command with these files.
		contentOK, rejected := false, ""
		switch last, err := q.LatestDependencyDecision(ctx, dbq.LatestDependencyDecisionParams{RepoID: d.RepoID, ContentKey: c.ContentKey}); {
		case errors.Is(err, pgx.ErrNoRows):
		case err != nil:
			return err
		case last.Status == enum.DependencyRejected:
			rejected = rememberedRejection(last)
		default:
			contentOK = true
		}
		same := allUnchanged(c.Changes)
		automatic := commandOK && (same || contentOK)
		status, reason := enum.DependencyWaiting, ""
		switch {
		case automatic:
			status = enum.DependencyApproved
		case d.Replay:
			status = enum.DependencySkipped
		case rejected != "":
			status, reason = enum.DependencyRejected, rejected
		}
		switch {
		case !commandOK:
			why = "the command is new for this repository"
		case !same:
			why = "the files differ from the base commit"
		}
		changes, err := json.Marshal(c.Changes)
		if err != nil {
			return err
		}
		u, err := q.RecordDependencyCheck(ctx, dbq.RecordDependencyCheckParams{
			ID: id, Status: status, Changes: changes, BaseSha: c.BaseSHA, ContentKey: c.ContentKey, CacheKey: c.CacheKey,
			Automatic: automatic, DecisionReason: reason,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return core.Invalid("The request isn't being checked.")
		}
		if err != nil {
			return err
		}
		out = dependencyRequestFrom(u)
		out.CommandApproved = commandOK
		if !automatic {
			return nil
		}
		// The run asked in other words before, and that waits for a person: it needn't any more.
		others, err := q.OtherWaitingDependencyRequests(ctx, dbq.OtherWaitingDependencyRequestsParams{RepoID: u.RepoID, ID: u.ID})
		if err != nil {
			return err
		}
		for _, w := range others {
			if w.RunID != u.RunID || !covers(u, w) {
				continue
			}
			r, err := q.ReplaceDependencyRequest(ctx, dbq.ReplaceDependencyRequestParams{ID: w.ID, ReplacedBy: &u.ID})
			if err != nil {
				return err
			}
			withdrawn = append(withdrawn, r)
		}
		return s.deps.EnqueueDependencyFetch(ctx, tx, id)
	})
	if err != nil {
		return out, err
	}
	switch out.Status {
	case enum.DependencyApproved:
		s.runs.Note(ctx, out.RunID, "The dependencies go through without a person: the command is approved for this repository, with these files. Fetching.")
	case enum.DependencyWaiting:
		s.runs.Note(ctx, out.RunID, "The dependencies wait for an engineer's approval in the run's case: "+why+".")
	case enum.DependencySkipped:
		s.runs.Note(ctx, out.RunID, "Not repeated: "+why+", so it would need an engineer's approval.")
	case enum.DependencyRejected:
		s.runs.Note(ctx, out.RunID, "Rejected without asking again: "+out.DecisionReason+" An engineer can take that back on the repository's page.")
	}
	for _, w := range withdrawn {
		s.runs.Note(ctx, w.RunID, fmt.Sprintf("`%s` no longer waits for an engineer: the approved `%s` covers its files.", w.Command, out.Command))
	}
	return out, nil
}

func allUnchanged(changes []FileChange) bool {
	return !slices.ContainsFunc(changes, func(f FileChange) bool { return f.Change != "unchanged" })
}

// rememberedRejection says who rejected the same command with the same files before, and why.
func rememberedRejection(last dbq.LatestDependencyDecisionRow) string {
	who := cmp.Or(last.DecidedByName, "An engineer")
	text := who + " rejected this command with these files"
	if last.DecidedAt != nil {
		text += " on " + last.DecidedAt.Format("2 January 2006")
	}
	text += "."
	if r := strings.TrimSpace(last.DecisionReason); r != "" {
		text += " Their reason: " + r
	}
	return text
}

// covers reports whether a request for an approved command makes another one needless: every
// file the other names is among its files, and either unchanged from the other's base commit
// (the approved command then goes through with it on its own) or with the same content.
func covers(approved, other dbq.DependencyRequest) bool {
	var files, otherFiles []DependencyFile
	var changes []FileChange
	if json.Unmarshal(approved.Files, &files) != nil || json.Unmarshal(other.Files, &otherFiles) != nil ||
		json.Unmarshal(other.Changes, &changes) != nil || len(otherFiles) == 0 {
		return false
	}
	content := map[string]string{}
	for _, f := range files {
		content[f.Path] = f.Content
	}
	unchanged := map[string]bool{}
	for _, c := range changes {
		unchanged[c.Path] = c.Change == "unchanged"
	}
	for _, f := range otherFiles {
		if c, ok := content[f.Path]; !ok || (!unchanged[f.Path] && c != f.Content) {
			return false
		}
	}
	return true
}

// auditActions names, for the audit log, what a decision did to a request.
var auditActions = map[enum.DependencyStatus]string{enum.DependencyApproved: "dependencies.approve", enum.DependencyRejected: "dependencies.reject", enum.DependencyReplaced: "dependencies.replace"}

// settles says what a decision on one waiting request does to another in the same repository.
// An approval approves a request for the same command that then needs no one (its files are its
// base commit's, or the ones just approved), and replaces one for another command whose files
// the approved one covers. A rejection rejects a request for the same command with the same
// files. "" is: nothing, it stays with a person.
func settles(decided, other dbq.DependencyRequest, approve bool) enum.DependencyStatus {
	var changes []FileChange
	if json.Unmarshal(other.Changes, &changes) != nil {
		return ""
	}
	same := other.ContentKey != "" && other.ContentKey == decided.ContentKey
	switch {
	case !approve && same:
		return enum.DependencyRejected
	case !approve:
		return ""
	case other.Command == decided.Command && (same || allUnchanged(changes)):
		return enum.DependencyApproved
	case other.Command != decided.Command && covers(decided, other):
		return enum.DependencyReplaced
	}
	return ""
}

// DecideDependencies is a person's decision on a waiting request. Approving also approves its
// command for the repository, and starts the fetch. The decision settles the repository's other
// waiting requests it answers too (settles), so nobody decides the same thing once per run and
// once per way of wording the command.
func (s *Service) DecideDependencies(ctx context.Context, by core.User, id uuid.UUID, approve bool, reason string) (DependencyRequest, error) {
	if err := s.depsOn(); err != nil {
		return DependencyRequest{}, err
	}
	reason = strings.TrimSpace(reason)
	if len(reason) > maxDependencyReason {
		return DependencyRequest{}, core.Invalid(fmt.Sprintf("The reason must be at most %d characters.", maxDependencyReason))
	}
	status, action := enum.DependencyRejected, "dependencies.reject"
	if approve {
		status, action = enum.DependencyApproved, "dependencies.approve"
	}
	var out DependencyRequest
	var along []dbq.DependencyRequest
	err := dbq.InTx(ctx, s.pool, func(tx pgx.Tx, q *dbq.Queries) error {
		d, err := q.DecideDependencyRequest(ctx, dbq.DecideDependencyRequestParams{ID: id, Status: status, DecidedBy: &by.ID, DecisionReason: reason})
		if errors.Is(err, pgx.ErrNoRows) {
			if _, gerr := q.GetDependencyRequest(ctx, id); gerr != nil {
				return core.NotFound(gerr)
			}
			return core.Invalid("This request doesn't wait for a decision any more.")
		}
		if err != nil {
			return err
		}
		out = dependencyRequestFrom(d)
		if err := core.WriteAudit(ctx, q, core.UserActor(by), action, id.String(), map[string]any{
			"run": d.RunID.String(), "command": d.Command, "paths": d.Paths, "reason": reason,
		}); err != nil {
			return err
		}
		if approve {
			if err := q.ApproveDependencyCommand(ctx, dbq.ApproveDependencyCommandParams{RepoID: d.RepoID, Command: d.Command, ApprovedBy: &by.ID}); err != nil {
				return err
			}
			if err := s.deps.EnqueueDependencyFetch(ctx, tx, id); err != nil {
				return err
			}
		}
		others, err := q.OtherWaitingDependencyRequests(ctx, dbq.OtherWaitingDependencyRequestsParams{RepoID: d.RepoID, ID: d.ID})
		if err != nil {
			return err
		}
		for _, w := range others {
			var u dbq.DependencyRequest
			outcome := settles(d, w, approve)
			switch outcome {
			case "":
				continue
			case enum.DependencyReplaced:
				u, err = q.ReplaceDependencyRequest(ctx, dbq.ReplaceDependencyRequestParams{ID: w.ID, ReplacedBy: &d.ID, DecidedBy: &by.ID})
			default:
				u, err = q.DecideDependencyRequest(ctx, dbq.DecideDependencyRequestParams{ID: w.ID, Status: outcome, DecidedBy: &by.ID, DecisionReason: reason})
			}
			if err != nil {
				return err
			}
			if err := core.WriteAudit(ctx, q, core.UserActor(by), auditActions[outcome], w.ID.String(), map[string]any{
				"run": w.RunID.String(), "command": w.Command, "paths": w.Paths, "reason": reason, "with": id.String(),
			}); err != nil {
				return err
			}
			if outcome == enum.DependencyApproved {
				if err := s.deps.EnqueueDependencyFetch(ctx, tx, w.ID); err != nil {
					return err
				}
			}
			along = append(along, u)
		}
		return nil
	})
	if err != nil {
		return out, err
	}
	files := strings.Join(out.Paths, ", ")
	if approve {
		s.runs.Note(ctx, out.RunID, fmt.Sprintf("%s approved the dependencies (`%s`). Fetching.", by.DisplayName, out.Command))
		for _, w := range along {
			if w.Status == enum.DependencyReplaced {
				// Its task continues once the approved command is fetched (settleAfter).
				s.runs.Note(ctx, w.RunID, fmt.Sprintf("%s approved `%s` with %s for this repository, which covers the files of `%s`: that isn't run.", by.DisplayName, out.Command, files, w.Command))
			} else {
				s.runs.Note(ctx, w.RunID, fmt.Sprintf("%s approved `%s` for this repository, and these dependencies with it. Fetching.", by.DisplayName, out.Command))
			}
		}
		return out, nil
	}
	note := fmt.Sprintf("%s rejected the dependencies (`%s`).", by.DisplayName, out.Command)
	if reason != "" {
		note += " " + reason
	}
	s.runs.Note(ctx, out.RunID, note)
	err = s.settle(ctx, out.RunID)
	for _, w := range along {
		s.runs.Note(ctx, w.RunID, note)
		err = cmp.Or(err, s.settle(ctx, w.RunID))
	}
	return out, err
}

// WaitingDependencyRequests lists the requests that wait for a person, oldest first, each with
// the others that approving it settles and with the open case that shows it, if one does.
func (s *Service) WaitingDependencyRequests(ctx context.Context) ([]DependencyRequest, error) {
	rows, err := s.q.WaitingDependencyRequests(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]DependencyRequest, len(rows))
	asked := make([]dbq.DependencyRequest, len(rows))
	for i, r := range rows {
		asked[i] = dbq.DependencyRequest{
			ID: r.ID, RunID: r.RunID, RepoID: r.RepoID, Command: r.Command, Paths: r.Paths, Reason: r.Reason, Replay: r.Replay,
			Status: r.Status, Files: r.Files, Changes: r.Changes, BaseSha: r.BaseSha, ContentKey: r.ContentKey, CacheKey: r.CacheKey,
			Automatic: r.Automatic, DecidedBy: r.DecidedBy, DecidedAt: r.DecidedAt, DecisionReason: r.DecisionReason,
			ExitCode: r.ExitCode, Output: r.Output, Error: r.Error, ResultBytes: r.ResultBytes, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
		}
		d := dependencyRequestFrom(asked[i])
		d.Repo, d.Role, d.RunStatus, d.WorkItemID = r.RepoName, r.RunRole, r.RunStatus, r.RunWorkItemID
		d.ReviewRequestID, d.DesignID, d.RunCaseID = r.RunReviewRequestID, r.RunDesignID, r.CaseID
		if enum.CaseStatus(r.CaseStatus) == enum.CaseOpen {
			d.CaseID = r.CaseID
		}
		if d.CommandApproved, err = s.commandApproved(ctx, s.q, r.RepoID, r.Command); err != nil {
			return nil, err
		}
		out[i] = d
	}
	for i := range out {
		for j, w := range asked {
			if i == j || w.RepoID != asked[i].RepoID {
				continue
			}
			if outcome := settles(asked[i], w, true); outcome != "" {
				out[i].Settles = append(out[i].Settles, SettledRequest{ID: w.ID, RunID: w.RunID, Role: rows[j].RunRole, Command: w.Command, Outcome: outcome})
			}
		}
	}
	return out, nil
}

// RepoDecisions is what holds for a repository's dependency requests without asking anyone: the
// commands approved for it, the deployment's for every repository, and the rejections that
// answer later requests. Engineers take the repository's own back on its page (D123).
type RepoDecisions struct {
	Commands   []RepoCommand   `json:"commands" doc:"Commands people approved for the repository, the newest first"`
	Everywhere []string        `json:"everywhere" doc:"Commands the deployment approves in every repository"`
	Rejections []RepoRejection `json:"rejections" doc:"Rejections that answer the same command with the same files again, the newest first"`
}

type RepoCommand struct {
	Command string `json:"command"`
	// Paths are the files it last ran with.
	Paths      []string  `json:"paths"`
	ApprovedBy string    `json:"approvedBy"`
	ApprovedAt time.Time `json:"approvedAt"`
}

type RepoRejection struct {
	// ID is the rejected request; forgetting it forgets every rejection of the same.
	ID         uuid.UUID  `json:"id"`
	Command    string     `json:"command"`
	Paths      []string   `json:"paths"`
	Reason     string     `json:"reason"`
	RejectedBy string     `json:"rejectedBy"`
	RejectedAt *time.Time `json:"rejectedAt"`
}

// RepoDecisions returns what holds for a repository's dependency requests without asking.
func (s *Service) RepoDecisions(ctx context.Context, repo uuid.UUID) (RepoDecisions, error) {
	out := RepoDecisions{Commands: []RepoCommand{}, Everywhere: slices.Clone(s.everywhere), Rejections: []RepoRejection{}}
	if out.Everywhere == nil {
		out.Everywhere = []string{}
	}
	if _, err := s.runs.Repo(ctx, repo); err != nil {
		return out, err
	}
	commands, err := s.q.DependencyCommandsOfRepo(ctx, repo)
	if err != nil {
		return out, err
	}
	for _, c := range commands {
		out.Commands = append(out.Commands, RepoCommand{Command: c.Command, Paths: c.Paths, ApprovedBy: c.ApprovedByName, ApprovedAt: c.ApprovedAt})
	}
	decisions, err := s.q.LatestDependencyDecisionsOfRepo(ctx, repo)
	if err != nil {
		return out, err
	}
	for _, d := range decisions {
		if d.Status == enum.DependencyRejected {
			out.Rejections = append(out.Rejections, RepoRejection{ID: d.ID, Command: d.Command, Paths: d.Paths, Reason: d.DecisionReason, RejectedBy: d.DecidedByName, RejectedAt: d.DecidedAt})
		}
	}
	slices.SortFunc(out.Rejections, func(a, b RepoRejection) int {
		if a.RejectedAt == nil || b.RejectedAt == nil {
			return 0
		}
		return b.RejectedAt.Compare(*a.RejectedAt)
	})
	return out, nil
}

// RemoveCommand takes back a command's approval for a repository: asked for again, it waits for
// an engineer like a new one.
func (s *Service) RemoveCommand(ctx context.Context, by core.User, repo uuid.UUID, command string) error {
	return dbq.InTx(ctx, s.pool, func(_ pgx.Tx, q *dbq.Queries) error {
		n, err := q.RemoveDependencyCommand(ctx, dbq.RemoveDependencyCommandParams{RepoID: repo, Command: command})
		if err != nil {
			return err
		}
		if n == 0 {
			return core.Invalid("This command isn't approved for the repository any more.")
		}
		return core.WriteAudit(ctx, q, core.UserActor(by), "dependencies.remove_command", repo.String(), map[string]any{"command": command})
	})
}

// ForgetRejection takes a remembered rejection back: the same command with the same files waits
// for an engineer again. It returns the rejection's repository.
func (s *Service) ForgetRejection(ctx context.Context, by core.User, id uuid.UUID) (uuid.UUID, error) {
	var repo uuid.UUID
	err := dbq.InTx(ctx, s.pool, func(_ pgx.Tx, q *dbq.Queries) error {
		rows, err := q.ForgetDependencyRejection(ctx, id)
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			if _, gerr := q.GetDependencyRequest(ctx, id); gerr != nil {
				return core.NotFound(gerr)
			}
			return core.Invalid("This rejection was taken back already.")
		}
		repo = rows[0].RepoID
		return core.WriteAudit(ctx, q, core.UserActor(by), "dependencies.forget_rejection", id.String(), map[string]any{
			"repo": repo.String(), "command": rows[0].Command, "paths": rows[0].Paths, "requests": len(rows),
		})
	})
	return repo, err
}

// CountWaitingDependencyRequests is how many requests wait for a person.
func (s *Service) CountWaitingDependencyRequests(ctx context.Context) (int, error) {
	n, err := s.q.CountWaitingDependencyRequests(ctx)
	return int(n), err
}

// StartDependencyFetch moves an approved request to fetching, and returns the fetch sandbox's
// token, once.
func (s *Service) StartDependencyFetch(ctx context.Context, id uuid.UUID) (DependencyRequest, string, error) {
	secret, hash, err := newFetchToken()
	if err != nil {
		return DependencyRequest{}, "", err
	}
	d, err := s.q.StartDependencyFetch(ctx, dbq.StartDependencyFetchParams{ID: id, FetchTokenHash: hash})
	if err != nil {
		return DependencyRequest{}, "", core.NotFound(err)
	}
	return dependencyRequestFrom(d), secret, nil
}

func newFetchToken() (secret string, hash []byte, err error) {
	b := make([]byte, 20)
	if _, err := rand.Read(b); err != nil {
		return "", nil, err
	}
	secret = FetchTokenPrefix + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b))
	h := sha256.Sum256([]byte(secret))
	return secret, h[:], nil
}

// FetchForToken returns the request a fetch sandbox's token belongs to, while it's fetching.
func (s *Service) FetchForToken(ctx context.Context, secret string) (DependencyRequest, error) {
	if !strings.HasPrefix(secret, FetchTokenPrefix) {
		return DependencyRequest{}, core.ErrNotFound
	}
	h := sha256.Sum256([]byte(secret))
	d, err := s.q.GetDependencyRequestByFetchToken(ctx, h[:])
	return dependencyRequestFrom(d), core.NotFound(err)
}

// RunForFetchToken returns the run whose request a fetch sandbox works on: the git proxy lets the
// sandbox fetch what that run may read.
func (s *Service) RunForFetchToken(ctx context.Context, secret string) (runs.Run, error) {
	d, err := s.FetchForToken(ctx, secret)
	if err != nil {
		return runs.Run{}, err
	}
	return s.runs.Run(ctx, d.RunID)
}

// FetchResult is what a fetch left: on which worker, how large, and how the command ended.
type FetchResult struct {
	Holder    string
	HolderURL string
	Bytes     int64
	ExitCode  int
	Output    string
}

// FinishDependencyFetch records a fetch's result. A request a person decided continues its task.
func (s *Service) FinishDependencyFetch(ctx context.Context, id uuid.UUID, r FetchResult) (DependencyRequest, error) {
	exit := int32(r.ExitCode)
	d, err := s.q.FinishDependencyFetch(ctx, dbq.FinishDependencyFetchParams{
		ID: id, Holder: r.Holder, HolderUrl: r.HolderURL, ResultBytes: r.Bytes, ExitCode: &exit, Output: TailString(r.Output, 16000),
	})
	if err != nil {
		return DependencyRequest{}, core.NotFound(err)
	}
	out := dependencyRequestFrom(d)
	s.runs.Note(ctx, out.RunID, fmt.Sprintf("Fetched: `%s` ended with exit code %d and wrote %s.", out.Command, r.ExitCode, sizeText(r.Bytes)))
	return out, s.settleAfter(ctx, out.ID, out.RunID, out.DecidedBy != nil)
}

// settleAfter continues what waited for a request whose fetch ended, cleanly or not: its run's
// task when a person decided it, and the tasks of the runs whose requests it replaced.
func (s *Service) settleAfter(ctx context.Context, id, runID uuid.UUID, decided bool) error {
	var err error
	if decided {
		err = s.settle(ctx, runID)
	}
	replaced, rerr := s.q.RunsOfReplacedDependencyRequests(ctx, &id)
	err = cmp.Or(err, rerr)
	for _, r := range replaced {
		if r != runID || !decided {
			err = cmp.Or(err, s.settle(ctx, r))
		}
	}
	return err
}

func sizeText(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%d KB", n/(1<<10))
	}
	return fmt.Sprintf("%d bytes", n)
}

// FailDependencies ends a request that couldn't be carried out.
func (s *Service) FailDependencies(ctx context.Context, id uuid.UUID, reason string) (DependencyRequest, error) {
	d, err := s.q.FailDependencyRequest(ctx, dbq.FailDependencyRequestParams{ID: id, Error: TailString(reason, 4000)})
	if errors.Is(err, pgx.ErrNoRows) {
		return s.DependencyRequest(ctx, id) // ended already
	}
	if err != nil {
		return DependencyRequest{}, err
	}
	out := dependencyRequestFrom(d)
	s.runs.Note(ctx, out.RunID, "The dependencies failed: "+reason)
	return out, s.settleAfter(ctx, out.ID, out.RunID, out.DecidedBy != nil)
}

// CachedDependencyResult returns an earlier request whose result, the same as this one's would
// be, the holder keeps.
func (s *Service) CachedDependencyResult(ctx context.Context, d DependencyRequest, holder string) (*DependencyRequest, error) {
	c, err := s.q.CachedDependencyResult(ctx, dbq.CachedDependencyResultParams{CacheKey: d.CacheKey, Holder: holder, ID: d.ID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := dependencyRequestFrom(c)
	return &out, nil
}

// DeliveredDependencies records that the runner unpacked a result into its run, or why it
// couldn't.
func (s *Service) DeliveredDependencies(ctx context.Context, run runs.Run, id uuid.UUID, problem string) (DependencyRequest, error) {
	status := enum.DependencyDelivered
	if problem = strings.TrimSpace(problem); problem != "" {
		status = enum.DependencyFailed
	}
	d, err := s.q.DeliverDependencyRequest(ctx, dbq.DeliverDependencyRequestParams{ID: id, RunID: run.ID, Status: status, Error: TailString(problem, 4000)})
	if errors.Is(err, pgx.ErrNoRows) {
		if _, oerr := s.ownRequest(ctx, run, id); oerr != nil {
			return DependencyRequest{}, oerr
		}
		return DependencyRequest{}, core.Invalid("The request has no result to unpack.")
	}
	if err != nil {
		return DependencyRequest{}, err
	}
	out := dependencyRequestFrom(d)
	if problem != "" {
		s.runs.Note(ctx, run.ID, "The runner couldn't unpack the dependencies: "+problem)
	} else {
		s.runs.Note(ctx, run.ID, "The dependencies are unpacked in the sandbox.")
	}
	return out, nil
}

// WaitForDependencies waits until the request is done with done, the run ends, or max passed.
// Time the run waits here doesn't count against its time limit, as time waiting for the model
// doesn't (D84).
func (s *Service) WaitForDependencies(ctx context.Context, run runs.Run, id uuid.UUID, done func(DependencyRequest) bool, max time.Duration) (DependencyRequest, error) {
	start := time.Now()
	defer func() { _ = s.runs.ExtendDeadline(context.WithoutCancel(ctx), run.ID, time.Since(start)) }()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		d, err := s.DependencyRequest(ctx, id)
		if err != nil || done(d) || time.Since(start) >= max {
			return d, err
		}
		if r, err := s.runs.Run(ctx, run.ID); err == nil && r.Status != enum.RunRunning {
			return d, nil
		}
		select {
		case <-ctx.Done():
			return d, ctx.Err()
		case <-tick.C:
		}
	}
}

// brief is what a run's briefing says about dependencies: what its runner repeats before the
// agent starts, and which commands people approved for its repository. Nothing where runs can't
// ask for dependencies.
func (s *Service) brief(ctx context.Context, run runs.Run) (runs.DependencyBrief, error) {
	if s.deps == nil {
		return runs.DependencyBrief{}, nil
	}
	replays, err := s.dependencyReplays(ctx, run)
	if err != nil {
		return runs.DependencyBrief{}, err
	}
	rows, err := s.q.ApprovedDependencyCommands(ctx, dbq.ApprovedDependencyCommandsParams{RepoID: run.RepoID, MaxRows: maxApprovedTold})
	if err != nil {
		return runs.DependencyBrief{}, err
	}
	approved := make([]ApprovedCommand, len(rows))
	for i, r := range rows {
		approved[i] = ApprovedCommand{Command: r.Command, Paths: r.Paths}
	}
	return runs.DependencyBrief{Replays: replays, Prompt: briefText(approved, replays)}, nil
}

// briefText tells an agent, in its prompt, which commands engineers approved for the repository
// and which of them ran before it started. The commands approved in every repository are in the
// tool's description.
func briefText(approved []ApprovedCommand, replays []runs.DependencyReplay) string {
	var parts []string
	if len(approved) > 0 {
		parts = append(parts, "Engineers approved for this repository: "+CommandList(approved)+
			". Asked for exactly as written, with unchanged files, these go through at once, like the commands the tool's description names; "+
			"any other command waits for an engineer. So use one of them when it installs what you need.")
	}
	if len(replays) > 0 {
		ran := make([]ApprovedCommand, len(replays))
		for i, r := range replays {
			ran[i] = ApprovedCommand{Command: r.Command, Paths: r.Paths}
		}
		parts = append(parts, "Zunft repeats "+CommandList(ran)+" before you start: unless the files changed since, what that wrote is in your sandbox already.")
	}
	return strings.Join(parts, " ")
}

// dependencyReplays are what a run repeats before its agent starts: for a run that continues
// another, every request that run fetched cleanly, in order, and for one of its requests that an
// approved command replaced, that command; else the repository's last one. Each goes through
// only without a person: with the base commit's files, or contents approved.
func (s *Service) dependencyReplays(ctx context.Context, run runs.Run) ([]runs.DependencyReplay, error) {
	clean := func(d dbq.DependencyRequest) bool {
		return (d.Status == enum.DependencyReady || d.Status == enum.DependencyDelivered) && d.ExitCode != nil && *d.ExitCode == 0
	}
	var rows []dbq.DependencyRequest
	if run.ContinuesRunID != nil {
		all, err := s.q.DependencyRequestsForRun(ctx, *run.ContinuesRunID)
		if err != nil {
			return nil, err
		}
		for _, d := range all {
			if d.Status == enum.DependencyReplaced && d.ReplacedBy != nil {
				if d, err = s.q.GetDependencyRequest(ctx, *d.ReplacedBy); err != nil {
					return nil, err
				}
			}
			if clean(d) {
				rows = append(rows, d)
			}
		}
	}
	if len(rows) == 0 {
		d, err := s.q.LatestFetchedDependencyRequest(ctx, run.RepoID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		rows = append(rows, d)
	}
	var out []runs.DependencyReplay
	seen := map[string]bool{}
	for _, d := range rows {
		k := d.Command + "\x00" + strings.Join(d.Paths, "\x00")
		if !seen[k] {
			seen[k] = true
			out = append(out, runs.DependencyReplay{Command: d.Command, Paths: d.Paths})
		}
	}
	return out, nil
}

// PausesForDependencies reports whether an Engineer run's change waits for a person's decision
// on its dependencies.
func (s *Service) PausesForDependencies(ctx context.Context, q *dbq.Queries, run runs.Run) (bool, error) {
	n, err := q.PersonDependencyRequestsForRun(ctx, run.ID)
	return n > 0, err
}

// SweepDependencies cancels requests whose run ended before it sent their files, and fails
// fetches that outlived their time limit (their worker stopped); those a person decided continue
// their task.
func (s *Service) SweepDependencies(ctx context.Context, fetchTimeout time.Duration) error {
	if _, err := s.q.CancelDependencyFilesOfEndedRuns(ctx); err != nil {
		return err
	}
	stuck, err := s.q.FailStuckDependencyFetches(ctx, (fetchTimeout + 5*time.Minute).Seconds())
	if err != nil {
		return err
	}
	for _, d := range stuck {
		if err := s.settleAfter(ctx, d.ID, d.RunID, true); err != nil {
			return err
		}
	}
	return nil
}

// TailString is the end of s, at most n bytes of it.
func TailString(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return "…" + s[len(s)-n:]
}
