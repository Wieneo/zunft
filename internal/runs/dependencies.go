package runs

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
	"path"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zunft/internal/core"
	"zunft/internal/db/dbq"
)

// Dependencies on request (D99). Runs have no internet. An agent asks for a command to run with
// the dependency files it names; the worker runs it in a fetch sandbox that reaches the internet
// but holds none of the code, and the runner unpacks what the command wrote into the run. Zunft
// knows no language or package format: the agent picks the command and the files.
//
// A request goes through on its own when a person approved its command for the repository
// before, and its files are the run's base commit's or contents a person approved. Otherwise a
// person decides in the Inbox whenever they get to it: the run doesn't wait. An Engineer run then
// ends with its change paused, and once every decision is in, a new run continues the task, with
// what was approved in its sandbox.

// FetchTokenPrefix starts a fetch sandbox's token, so it's never mistaken for a run's.
const FetchTokenPrefix = "zft_"

const (
	maxDependencyCommand = 1000
	maxDependencyReason  = 2000
	maxDependencyPaths   = 20
	// MaxDependencyBytes is the most a request's files may hold together.
	MaxDependencyBytes = 4 << 20
)

// DependencyQueue starts the worker's part of a request: comparing its files with the base
// commit, and the fetch.
type DependencyQueue interface {
	EnqueueDependencyCheck(ctx context.Context, tx pgx.Tx, id uuid.UUID) error
	EnqueueDependencyFetch(ctx context.Context, tx pgx.Tx, id uuid.UUID) error
}

// WithDependencies lets runs ask for dependencies; without it, they can't.
func (s *Service) WithDependencies(q DependencyQueue) { s.deps = q }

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
	// Repo, Role, RunStatus and WorkItemID are filled where requests are listed for people.
	Repo       string       `json:"repo"`
	Role       string       `json:"role"`
	RunStatus  string       `json:"runStatus"`
	WorkItemID *uuid.UUID   `json:"workItemId"`
	Command    string       `json:"command"`
	Paths      []string     `json:"paths"`
	Reason     string       `json:"reason"`
	Replay     bool         `json:"replay" doc:"Repeated by the runner before the agent started"`
	Status     string       `json:"status" enum:"files,checking,waiting,approved,fetching,ready,delivered,failed,rejected,skipped,cancelled"`
	Changes    []FileChange `json:"changes"`
	BaseSHA    string       `json:"baseSha"`
	Automatic  bool         `json:"automatic" doc:"Went through without a person"`
	// CommandApproved: a person approved this command for the repository before.
	CommandApproved bool       `json:"commandApproved"`
	DecidedAt       *time.Time `json:"decidedAt"`
	DecisionReason  string     `json:"decisionReason"`
	ExitCode        *int       `json:"exitCode"`
	Output          string     `json:"output"`
	Error           string     `json:"error"`
	ResultBytes     int64      `json:"resultBytes"`
	CreatedAt       time.Time  `json:"createdAt"`
	UpdatedAt       time.Time  `json:"updatedAt"`

	ContentKey string     `json:"-"`
	CacheKey   string     `json:"-"`
	Holder     string     `json:"-"`
	HolderURL  string     `json:"-"`
	DecidedBy  *uuid.UUID `json:"-"`
}

func dependencyRequestFrom(d dbq.DependencyRequest) DependencyRequest {
	out := DependencyRequest{
		ID: d.ID, RunID: d.RunID, RepoID: d.RepoID, Command: d.Command, Paths: d.Paths, Reason: d.Reason, Replay: d.Replay,
		Status: d.Status, BaseSHA: d.BaseSha, Automatic: d.Automatic, DecidedAt: d.DecidedAt, DecisionReason: d.DecisionReason,
		Output: d.Output, Error: d.Error, ResultBytes: d.ResultBytes, CreatedAt: d.CreatedAt, UpdatedAt: d.UpdatedAt,
		ContentKey: d.ContentKey, CacheKey: d.CacheKey, Holder: d.Holder, HolderURL: d.HolderUrl, DecidedBy: d.DecidedBy,
		Changes: []FileChange{},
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
	case "delivered", "failed", "rejected", "skipped", "cancelled":
		return true
	}
	return d.Status == "ready" && !d.Automatic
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
// while that request is open returns it. A replay is the runner repeating an earlier request
// before the agent starts; it never waits for a person.
func (s *Service) RequestDependencies(ctx context.Context, run Run, in DependencyInput, replay bool) (DependencyRequest, error) {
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
	if len(reason) > maxDependencyReason {
		return DependencyRequest{}, core.Invalid(fmt.Sprintf("The reason must be at most %d characters.", maxDependencyReason))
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
	s.Note(ctx, run.ID, fmt.Sprintf("%s: `%s` with %s.", what, command, strings.Join(paths, ", ")))
	return dependencyRequestFrom(d), nil
}

// DependencyRequest returns one request.
func (s *Service) DependencyRequest(ctx context.Context, id uuid.UUID) (DependencyRequest, error) {
	d, err := s.q.GetDependencyRequest(ctx, id)
	return dependencyRequestFrom(d), notFound(err)
}

// RunnerDependencyWork is what the runner has to do for a request: send its files, or unpack its
// result from URL.
type RunnerDependencyWork struct {
	ID     uuid.UUID `json:"id"`
	Status string    `json:"status"`
	Paths  []string  `json:"paths"`
	URL    string    `json:"url,omitempty"`
}

func (s *Service) DependencyWork(ctx context.Context, run Run) ([]RunnerDependencyWork, error) {
	rows, err := s.q.RunnerDependencyWork(ctx, run.ID)
	out := make([]RunnerDependencyWork, len(rows))
	for i, d := range rows {
		out[i] = RunnerDependencyWork{ID: d.ID, Status: d.Status, Paths: d.Paths}
		if d.Status == "ready" {
			out[i].URL = d.HolderUrl + "/deps/v1/" + d.ID.String() + "/result"
		}
	}
	return out, err
}

// ownRequest returns a request of the run.
func (s *Service) ownRequest(ctx context.Context, run Run, id uuid.UUID) (dbq.DependencyRequest, error) {
	d, err := s.q.GetDependencyRequest(ctx, id)
	if err != nil {
		return d, notFound(err)
	}
	if d.RunID != run.ID {
		return d, core.ErrNotFound
	}
	return d, nil
}

// UploadDependencyFiles takes the request's files from the runner, as the run has them; missing
// names the paths it doesn't have, which fails the request.
func (s *Service) UploadDependencyFiles(ctx context.Context, run Run, id uuid.UUID, files []DependencyFile, missing []string) (DependencyRequest, error) {
	d, err := s.ownRequest(ctx, run, id)
	if err != nil {
		return DependencyRequest{}, err
	}
	if d.Status != "files" {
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
	err = s.inTx(ctx, func(tx pgx.Tx, q *dbq.Queries) error {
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
		return nil, notFound(err)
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
// command was approved for the repository and its files are the base commit's, or contents a
// person approved with that command; then the fetch starts. Otherwise a person decides, except
// for a replay, which is skipped.
func (s *Service) RecordDependencyCheck(ctx context.Context, id uuid.UUID, c DependencyCheck) (DependencyRequest, error) {
	var out DependencyRequest
	var why string
	err := s.inTx(ctx, func(tx pgx.Tx, q *dbq.Queries) error {
		d, err := q.GetDependencyRequest(ctx, id)
		if err != nil {
			return notFound(err)
		}
		commandOK, err := q.DependencyCommandApproved(ctx, dbq.DependencyCommandApprovedParams{RepoID: d.RepoID, Command: d.Command})
		if err != nil {
			return err
		}
		contentOK, err := q.DependencyContentApproved(ctx, dbq.DependencyContentApprovedParams{RepoID: d.RepoID, ContentKey: c.ContentKey})
		if err != nil {
			return err
		}
		same := !slices.ContainsFunc(c.Changes, func(f FileChange) bool { return f.Change != "unchanged" })
		automatic := commandOK && (same || contentOK)
		status := "waiting"
		switch {
		case automatic:
			status = "approved"
		case d.Replay:
			status = "skipped"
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
			ID: id, Status: status, Changes: changes, BaseSha: c.BaseSHA, ContentKey: c.ContentKey, CacheKey: c.CacheKey, Automatic: automatic,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return core.Invalid("The request isn't being checked.")
		}
		if err != nil {
			return err
		}
		out = dependencyRequestFrom(u)
		out.CommandApproved = commandOK
		if automatic {
			return s.deps.EnqueueDependencyFetch(ctx, tx, id)
		}
		return nil
	})
	if err != nil {
		return out, err
	}
	switch out.Status {
	case "approved":
		s.Note(ctx, out.RunID, "The dependencies go through without a person: the command was approved for this repository, with these files. Fetching.")
	case "waiting":
		s.Note(ctx, out.RunID, "The dependencies wait for an engineer's approval in the Inbox: "+why+".")
	case "skipped":
		s.Note(ctx, out.RunID, "Not repeated: "+why+", so it would need an engineer's approval.")
	}
	return out, nil
}

// DecideDependencies is a person's decision on a waiting request. Approving also approves its
// command for the repository, and starts the fetch.
func (s *Service) DecideDependencies(ctx context.Context, by core.User, id uuid.UUID, approve bool, reason string) (DependencyRequest, error) {
	if err := s.depsOn(); err != nil {
		return DependencyRequest{}, err
	}
	reason = strings.TrimSpace(reason)
	if len(reason) > maxDependencyReason {
		return DependencyRequest{}, core.Invalid(fmt.Sprintf("The reason must be at most %d characters.", maxDependencyReason))
	}
	status, action := "rejected", "dependencies.reject"
	if approve {
		status, action = "approved", "dependencies.approve"
	}
	var out DependencyRequest
	err := s.inTx(ctx, func(tx pgx.Tx, q *dbq.Queries) error {
		d, err := q.DecideDependencyRequest(ctx, dbq.DecideDependencyRequestParams{ID: id, Status: status, DecidedBy: &by.ID, DecisionReason: reason})
		if errors.Is(err, pgx.ErrNoRows) {
			if _, gerr := q.GetDependencyRequest(ctx, id); gerr != nil {
				return notFound(gerr)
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
		if !approve {
			return nil
		}
		if err := q.ApproveDependencyCommand(ctx, dbq.ApproveDependencyCommandParams{RepoID: d.RepoID, Command: d.Command, ApprovedBy: &by.ID}); err != nil {
			return err
		}
		return s.deps.EnqueueDependencyFetch(ctx, tx, id)
	})
	if err != nil {
		return out, err
	}
	if approve {
		s.Note(ctx, out.RunID, fmt.Sprintf("%s approved the dependencies (`%s`). Fetching.", by.DisplayName, out.Command))
		return out, nil
	}
	note := fmt.Sprintf("%s rejected the dependencies (`%s`).", by.DisplayName, out.Command)
	if reason != "" {
		note += " " + reason
	}
	s.Note(ctx, out.RunID, note)
	return out, s.ContinueAfterDependencies(ctx, out.RunID)
}

// WaitingDependencyRequests lists the requests that wait for a person, oldest first.
func (s *Service) WaitingDependencyRequests(ctx context.Context) ([]DependencyRequest, error) {
	rows, err := s.q.WaitingDependencyRequests(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]DependencyRequest, len(rows))
	for i, r := range rows {
		d := dependencyRequestFrom(dbq.DependencyRequest{
			ID: r.ID, RunID: r.RunID, RepoID: r.RepoID, Command: r.Command, Paths: r.Paths, Reason: r.Reason, Replay: r.Replay,
			Status: r.Status, Files: r.Files, Changes: r.Changes, BaseSha: r.BaseSha, ContentKey: r.ContentKey, CacheKey: r.CacheKey,
			Automatic: r.Automatic, DecidedBy: r.DecidedBy, DecidedAt: r.DecidedAt, DecisionReason: r.DecisionReason,
			ExitCode: r.ExitCode, Output: r.Output, Error: r.Error, ResultBytes: r.ResultBytes, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
		})
		d.Repo, d.Role, d.RunStatus, d.WorkItemID = r.RepoName, r.RunRole, r.RunStatus, r.RunWorkItemID
		if d.CommandApproved, err = s.q.DependencyCommandApproved(ctx, dbq.DependencyCommandApprovedParams{RepoID: r.RepoID, Command: r.Command}); err != nil {
			return nil, err
		}
		out[i] = d
	}
	return out, nil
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
		return DependencyRequest{}, "", notFound(err)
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
	return dependencyRequestFrom(d), notFound(err)
}

// RunForFetchToken returns the run whose request a fetch sandbox works on: the git proxy lets the
// sandbox fetch what that run may read.
func (s *Service) RunForFetchToken(ctx context.Context, secret string) (Run, error) {
	d, err := s.FetchForToken(ctx, secret)
	if err != nil {
		return Run{}, err
	}
	return s.Run(ctx, d.RunID)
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
		ID: id, Holder: r.Holder, HolderUrl: r.HolderURL, ResultBytes: r.Bytes, ExitCode: &exit, Output: tailString(r.Output, 16000),
	})
	if err != nil {
		return DependencyRequest{}, notFound(err)
	}
	out := dependencyRequestFrom(d)
	s.Note(ctx, out.RunID, fmt.Sprintf("Fetched: `%s` ended with exit code %d and wrote %s.", out.Command, r.ExitCode, sizeText(r.Bytes)))
	if !out.Automatic {
		return out, s.ContinueAfterDependencies(ctx, out.RunID)
	}
	return out, nil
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
	d, err := s.q.FailDependencyRequest(ctx, dbq.FailDependencyRequestParams{ID: id, Error: tailString(reason, 4000)})
	if errors.Is(err, pgx.ErrNoRows) {
		return s.DependencyRequest(ctx, id) // ended already
	}
	if err != nil {
		return DependencyRequest{}, err
	}
	out := dependencyRequestFrom(d)
	s.Note(ctx, out.RunID, "The dependencies failed: "+reason)
	if out.DecidedBy != nil {
		return out, s.ContinueAfterDependencies(ctx, out.RunID)
	}
	return out, nil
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
func (s *Service) DeliveredDependencies(ctx context.Context, run Run, id uuid.UUID, problem string) (DependencyRequest, error) {
	status := "delivered"
	if problem = strings.TrimSpace(problem); problem != "" {
		status = "failed"
	}
	d, err := s.q.DeliverDependencyRequest(ctx, dbq.DeliverDependencyRequestParams{ID: id, RunID: run.ID, Status: status, Error: tailString(problem, 4000)})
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
		s.Note(ctx, run.ID, "The runner couldn't unpack the dependencies: "+problem)
	} else {
		s.Note(ctx, run.ID, "The dependencies are unpacked in the sandbox.")
	}
	return out, nil
}

// WaitForDependencies waits until the request is done with done, the run ends, or max passed.
// Time the run waits here doesn't count against its time limit, as time waiting for the model
// doesn't (D84).
func (s *Service) WaitForDependencies(ctx context.Context, run Run, id uuid.UUID, done func(DependencyRequest) bool, max time.Duration) (DependencyRequest, error) {
	start := time.Now()
	defer func() { _ = s.ExtendDeadline(context.WithoutCancel(ctx), run.ID, time.Since(start)) }()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		d, err := s.DependencyRequest(ctx, id)
		if err != nil || done(d) || time.Since(start) >= max {
			return d, err
		}
		if r, err := s.Run(ctx, run.ID); err == nil && r.Status != "running" {
			return d, nil
		}
		select {
		case <-ctx.Done():
			return d, ctx.Err()
		case <-tick.C:
		}
	}
}

// DependencyReplay is a request the runner repeats before the agent starts.
type DependencyReplay struct {
	Command string   `json:"command"`
	Paths   []string `json:"paths"`
}

// dependencyReplays are what a run repeats before its agent starts: for a run that continues
// another, every request that run fetched cleanly, in order; else the repository's last one.
// Each goes through only without a person: with the base commit's files, or contents approved.
func (s *Service) dependencyReplays(ctx context.Context, run Run) ([]DependencyReplay, error) {
	var rows []dbq.DependencyRequest
	if run.ContinuesRunID != nil {
		all, err := s.q.DependencyRequestsForRun(ctx, *run.ContinuesRunID)
		if err != nil {
			return nil, err
		}
		for _, d := range all {
			if (d.Status == "ready" || d.Status == "delivered") && d.ExitCode != nil && *d.ExitCode == 0 {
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
	var out []DependencyReplay
	seen := map[string]bool{}
	for _, d := range rows {
		k := d.Command + "\x00" + strings.Join(d.Paths, "\x00")
		if !seen[k] {
			seen[k] = true
			out = append(out, DependencyReplay{Command: d.Command, Paths: d.Paths})
		}
	}
	return out, nil
}

// pausesForDependencies reports whether an Engineer run's change waits for a person's decision
// on its dependencies.
func (s *Service) pausesForDependencies(ctx context.Context, q *dbq.Queries, run Run) (bool, error) {
	n, err := q.PersonDependencyRequestsForRun(ctx, run.ID)
	return n > 0, err
}

// ContinueAfterDependencies starts the run that continues a paused Engineer task, once the run
// that paused it has ended and every decision on its dependencies is in, and their fetches are
// done. It does so once; it's called whenever one of those happens.
func (s *Service) ContinueAfterDependencies(ctx context.Context, runID uuid.UUID) error {
	run, err := s.Run(ctx, runID)
	if err != nil {
		return err
	}
	if run.Status == "queued" || run.Status == "running" || run.Role != "engineer" || run.WorkItemID == nil {
		return nil
	}
	if n, err := s.q.UnsettledDependencyRequestsForRun(ctx, runID); err != nil || n > 0 {
		return err
	}
	var next Run
	err = s.inTx(ctx, func(tx pgx.Tx, q *dbq.Queries) error {
		wi, err := q.GetWorkItem(ctx, *run.WorkItemID)
		if err != nil {
			return err
		}
		others, err := q.RunsForWorkItem(ctx, &wi.ID)
		if err != nil {
			return err
		}
		if len(others) > 0 && (others[0].Status == "queued" || others[0].Status == "running") {
			return nil // someone started it again meanwhile; the change stays paused
		}
		if _, err := q.ContinueChangeSet(ctx, runID); errors.Is(err, pgx.ErrNoRows) {
			return nil // nothing paused, or continued already
		} else if err != nil {
			return err
		}
		if next, err = s.startEngineer(ctx, tx, q, nil, core.SystemActor(), wi); err != nil {
			return err
		}
		return q.SetRunContinues(ctx, dbq.SetRunContinuesParams{ID: next.ID, ContinuesRunID: &runID})
	})
	if err != nil || next.ID == uuid.Nil {
		return err
	}
	s.Note(ctx, runID, "Every decision on the dependencies is in: run "+next.ID.String()[:8]+" continues the task.")
	return nil
}

// continuationText tells a run that continues a paused task where the previous run left off and
// what people decided on its dependencies.
func (s *Service) continuationText(ctx context.Context, prev uuid.UUID) (string, error) {
	cs, err := s.q.ChangeSetForRun(ctx, prev)
	if err != nil {
		return "", err
	}
	decided, err := s.q.DecidedDependencyRequestsForRun(ctx, prev)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("Your previous run on this ticket stopped to wait for an engineer's decision on dependencies.")
	if cs.BundleSize > 0 {
		b.WriteString(" Its commits are on the branch already.")
	} else {
		b.WriteString(" It made no commits.")
	}
	fmt.Fprintf(&b, " Its summary:\n\n%s\n\nWhat the engineers decided:\n", strings.TrimSpace(cs.Summary))
	for _, d := range decided {
		who := cmp.Or(d.DecidedByName, "an engineer")
		files := strings.Join(d.Paths, ", ")
		switch {
		case d.Status == "rejected":
			fmt.Fprintf(&b, "- `%s` with %s: rejected by %s.", d.Command, files, who)
			if r := strings.TrimSpace(d.DecisionReason); r != "" {
				fmt.Fprintf(&b, " Their reason: %s", r)
			}
			b.WriteString(" Do without it.\n")
		case d.Status == "failed":
			fmt.Fprintf(&b, "- `%s` with %s: approved by %s, but it failed: %s\n", d.Command, files, who, strings.TrimSpace(d.Error))
		case d.ExitCode != nil && *d.ExitCode != 0:
			fmt.Fprintf(&b, "- `%s` with %s: approved by %s; the command ended with exit code %d. The end of its output:\n\n```\n%s\n```\n", d.Command, files, who, *d.ExitCode, tailString(d.Output, 3000))
		default:
			fmt.Fprintf(&b, "- `%s` with %s: approved by %s. The command ran, and what it wrote is in your sandbox.\n", d.Command, files, who)
		}
	}
	return b.String(), nil
}

// SweepDependencies cancels requests whose run ended before it sent their files, and fails
// fetches that outlived their time limit (their worker stopped); those a person decided continue
// their task.
func (s *Service) SweepDependencies(ctx context.Context, fetchTimeout time.Duration) error {
	if _, err := s.q.CancelDependencyFilesOfEndedRuns(ctx); err != nil {
		return err
	}
	runIDs, err := s.q.FailStuckDependencyFetches(ctx, (fetchTimeout + 5*time.Minute).Seconds())
	if err != nil {
		return err
	}
	for _, id := range runIDs {
		if err := s.ContinueAfterDependencies(ctx, id); err != nil {
			return err
		}
	}
	return nil
}
