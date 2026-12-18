// Package githubtest is a fake GitHub for tests and development: the parts of the REST API Zunft
// uses, with the App's tokens checked the way GitHub checks them; git over https (git
// http-backend) for fetching and pushing; webhooks signed like GitHub's; and a small page to
// open pull requests, approve them and fail their checks by hand.
package githubtest

import (
	"bytes"
	"context"
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/cgi"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/go-github/v93/github"

	"zunft/internal/githubapp"
)

// Server is the fake. Its repositories are bare git repositories under Dir/<owner>/<name>.git.
type Server struct {
	// BaseURL is where the fake is reachable, e.g. http://localhost:8071/fake-github; links and
	// clone URLs start with it.
	BaseURL string
	// AppID is the App the fake knows; Key signs its JWTs.
	AppID int64
	Key   *rsa.PrivateKey
	// Webhook receives the fake's events, signed with Secret; "" sends none.
	Webhook string
	Secret  string
	Dir     string

	mu     sync.Mutex
	repos  map[string]*Repo
	tokens map[string]*Token
	nextID int64
	// Sent holds the events sent, for tests.
	Sent []Event
	mux  *http.ServeMux
}

// Repo is a repository of the fake.
type Repo struct {
	ID            int64
	Owner, Name   string
	DefaultBranch string
	// Installed: the App is installed on it. Private: reading needs a token.
	Installed, Private bool
	Pulls              []*Pull
	Checks             []*CheckRun
	Statuses           []*Status
}

// Pull is a pull request of the fake.
type Pull struct {
	Number                  int
	Title, Body, Head, Base string
	HeadSHA, User           string
	Draft                   bool
	State                   string // open, closed
	Merged                  bool
	Reviews                 []*Review
	Comments                []Comment
	CreatedAt               time.Time
	// Fork: its head branch is in a fork of the repository, not in the repository itself.
	Fork bool
}

type Review struct {
	ID       int64
	User     string
	State    string // COMMENTED, APPROVED, CHANGES_REQUESTED, DISMISSED
	Body     string
	CommitID string
	Comments []ReviewComment
}

type ReviewComment struct {
	Path string
	Line int
	Body string
}

type Comment struct {
	ID   int64
	User string
	Body string
}

// CheckRun is a check on a commit; ID is also its Actions job, whose log is Log.
type CheckRun struct {
	ID         int64
	Name       string
	HeadSHA    string
	Status     string // queued, in_progress, completed
	Conclusion string // success, failure, …
	Summary    string
	Log        string
}

// Status is a commit status, as a CI system outside GitHub reports it: the latest of a context
// on a commit counts.
type Status struct {
	ID          int64
	Context     string
	HeadSHA     string
	State       string // pending, success, failure, error
	Description string
}

// Token is an installation token the fake gave out.
type Token struct {
	Value   string
	Repos   []string
	Write   bool
	Expires time.Time
}

// Event is a webhook the fake sent.
type Event struct {
	Name     string
	Delivery string
	Payload  []byte
	Status   int
}

// Bot is the App's user on the fake.
const Bot = "zunft[bot]"

// New makes a fake with repositories under dir and a fresh App key.
func New(dir string) (*Server, error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, err
	}
	s := &Server{AppID: 1, Key: key, Dir: dir, repos: map[string]*Repo{}, tokens: map[string]*Token{}, nextID: 100}
	s.routes()
	return s, nil
}

// KeyPEM is the App's private key, PEM, as Zunft's configuration takes it.
func (s *Server) KeyPEM() []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(s.Key)})
}

func (s *Server) id() int64 {
	s.nextID++
	return s.nextID
}

func key(owner, name string) string { return strings.ToLower(owner + "/" + name) }

// Repo returns a repository, nil if there's none.
func (s *Server) Repo(owner, name string) *Repo {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.repos[key(owner, name)]
}

// GitDir is a repository's bare git directory.
func (s *Server) GitDir(owner, name string) string {
	return filepath.Join(s.Dir, owner, name+".git")
}

// CloneURL is a repository's https address on the fake.
func (s *Server) CloneURL(owner, name string) string {
	return fmt.Sprintf("%s/%s/%s.git", s.BaseURL, owner, name)
}

// AddRepo adds a repository with the App installed, from files committed on its default branch
// (main). An existing directory is kept as it is.
func (s *Server) AddRepo(owner, name string, files map[string]string) (*Repo, error) {
	dir := s.GitDir(owner, name)
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
			return nil, err
		}
		if _, err := git(dir, "", "init", "--quiet", "--bare", "--initial-branch=main", dir); err != nil {
			return nil, err
		}
		if _, err := commitFiles(dir, "main", "", files, "Initial commit"); err != nil {
			return nil, err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	r := &Repo{ID: s.id(), Owner: owner, Name: name, DefaultBranch: "main", Installed: true}
	s.repos[key(owner, name)] = r
	return r, nil
}

// Uninstall removes the App from a repository, for tests: its account is then one the App isn't
// installed on, and discovery says so.
func (s *Server) Uninstall(owner, name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r := s.repos[key(owner, name)]; r != nil {
		r.Installed = false
	}
}

// Commit commits files on a branch as a person would push them, from the branch's head or, for
// a new branch, from from. It returns the new commit.
func (s *Server) Commit(owner, name, branch, from string, files map[string]string, message string) (string, error) {
	sha, err := commitFiles(s.GitDir(owner, name), branch, from, files, message)
	if err != nil {
		return "", err
	}
	s.pushed(owner, name, "someone")
	return sha, nil
}

// SetPullTemplate commits pull request template files on a repository's default branch, where
// App.PullTemplate reads them: the keys are candidate paths such as
// ".github/pull_request_template.md" or "docs/PULL_REQUEST_TEMPLATE.md". An empty file at a
// path such as ".github/PULL_REQUEST_TEMPLATE/.gitkeep" makes the folder exist without a
// template in it, as git knows no empty folders.
func (s *Server) SetPullTemplate(owner, name string, files map[string]string) error {
	repo := s.Repo(owner, name)
	if repo == nil {
		return errors.New("no such repository")
	}
	_, err := commitFiles(s.GitDir(owner, name), repo.DefaultBranch, "", files, "Pull request template")
	if err != nil {
		return err
	}
	s.pushed(owner, name, "someone")
	return nil
}

// commitFiles writes files into a commit on branch of a bare repository, with plumbing only.
func commitFiles(dir, branch, from string, files map[string]string, message string) (string, error) {
	parent, _ := git(dir, "", "rev-parse", "--verify", "--quiet", "refs/heads/"+branch)
	if parent == "" && from != "" {
		p, err := git(dir, "", "rev-parse", "--verify", from)
		if err != nil {
			return "", err
		}
		parent = p
	}
	index := filepath.Join(os.TempDir(), fmt.Sprintf("githubtest-index-%d", time.Now().UnixNano()))
	defer os.Remove(index)
	env := []string{"GIT_INDEX_FILE=" + index}
	if parent != "" {
		if _, err := gitEnv(dir, env, "", "read-tree", parent); err != nil {
			return "", err
		}
	}
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	slices.Sort(paths)
	for _, p := range paths {
		blob, err := gitEnv(dir, env, files[p], "hash-object", "-w", "--stdin")
		if err != nil {
			return "", err
		}
		if _, err := gitEnv(dir, env, "", "update-index", "--add", "--cacheinfo", "100644,"+blob+","+p); err != nil {
			return "", err
		}
	}
	tree, err := gitEnv(dir, env, "", "write-tree")
	if err != nil {
		return "", err
	}
	args := []string{"commit-tree", tree, "-m", message}
	if parent != "" {
		args = append(args, "-p", parent)
	}
	sha, err := gitEnv(dir, []string{
		"GIT_AUTHOR_NAME=Someone", "GIT_AUTHOR_EMAIL=someone@example.com",
		"GIT_COMMITTER_NAME=Someone", "GIT_COMMITTER_EMAIL=someone@example.com",
	}, "", args...)
	if err != nil {
		return "", err
	}
	if _, err := git(dir, "", "update-ref", "refs/heads/"+branch, sha); err != nil {
		return "", err
	}
	return sha, nil
}

func git(dir, stdin string, args ...string) (string, error) { return gitEnv(dir, nil, stdin, args...) }

// gitRaw runs a git command that prints bytes (e.g. a blob's content) and gives them back
// untrimmed: the file is exactly what git stores, newline and all.
func gitRaw(dir string, args ...string) ([]byte, error) {
	if dir != "" {
		args = append([]string{"--git-dir", dir}, args...)
	}
	cmd := exec.Command("git", args...)
	cmd.Env = append(append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "HOME="+os.TempDir()), "GIT_PAGER=cat")
	var errb bytes.Buffer
	cmd.Stderr = &errb
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %v: %s", args[0], err, strings.TrimSpace(errb.String()))
	}
	return out, nil
}

func gitEnv(dir string, env []string, stdin string, args ...string) (string, error) {
	if dir != "" && !slices.Contains(args, "init") {
		args = append([]string{"--git-dir", dir}, args...)
	}
	cmd := exec.Command("git", args...)
	cmd.Env = append(append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "HOME="+os.TempDir()), env...)
	cmd.Stdin = strings.NewReader(stdin)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %v: %s", args[0], err, strings.TrimSpace(errb.String()))
	}
	return strings.TrimSpace(out.String()), nil
}

// head is a branch's commit, "" if there's no such branch.
func (s *Server) head(owner, name, branch string) string {
	sha, _ := git(s.GitDir(owner, name), "", "rev-parse", "--verify", "--quiet", "refs/heads/"+branch)
	return sha
}

// OpenPull opens a pull request from head into base as user, like a person on GitHub.
func (s *Server) OpenPull(owner, name, head, base, title, body, user string, draft bool) (*Pull, error) {
	return s.openPull(owner, name, head, base, title, body, user, draft, false)
}

// OpenForkPull opens a pull request as user from a branch of their fork: GitHub names the fork as
// its head's repository. The fake has no forks, so the branch is one of the repository.
func (s *Server) OpenForkPull(owner, name, head, base, title, body, user string) (*Pull, error) {
	return s.openPull(owner, name, head, base, title, body, user, false, true)
}

func (s *Server) openPull(owner, name, head, base, title, body, user string, draft, fork bool) (*Pull, error) {
	sha := s.head(owner, name, head)
	if sha == "" {
		return nil, fmt.Errorf("no branch %s", head)
	}
	s.mu.Lock()
	r := s.repos[key(owner, name)]
	if r == nil {
		s.mu.Unlock()
		return nil, errors.New("no such repository")
	}
	p := &Pull{
		Number: len(r.Pulls) + 1, Title: title, Body: body, Head: head, Base: base, HeadSHA: sha, User: user,
		Draft: draft, State: "open", CreatedAt: time.Now(), Fork: fork,
	}
	r.Pulls = append(r.Pulls, p)
	ev := s.pullEvent(r, p, "opened", user)
	s.mu.Unlock()
	s.pullRef(owner, name, p.Number, sha)
	s.send("pull_request", ev)
	return p, nil
}

// Pull returns a pull request, nil if there's none.
func (s *Server) Pull(owner, name string, number int) *Pull {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.repos[key(owner, name)]
	if r == nil || number < 1 || number > len(r.Pulls) {
		return nil
	}
	return r.Pulls[number-1]
}

// Pulls returns a repository's pull requests.
func (s *Server) Pulls(owner, name string) []*Pull {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r := s.repos[key(owner, name)]; r != nil {
		return slices.Clone(r.Pulls)
	}
	return nil
}

// SetPull changes a pull request (ready for review, closed, merged) and sends the event.
func (s *Server) SetPull(owner, name string, number int, action string) error {
	s.mu.Lock()
	r := s.repos[key(owner, name)]
	if r == nil || number < 1 || number > len(r.Pulls) {
		s.mu.Unlock()
		return errors.New("no such pull request")
	}
	p := r.Pulls[number-1]
	switch action {
	case "ready_for_review":
		p.Draft = false
	case "closed":
		p.State = "closed"
	case "merged":
		p.State, p.Merged, action = "closed", true, "closed"
	case "reopened":
		p.State = "open"
	default:
		s.mu.Unlock()
		return fmt.Errorf("unknown action %q", action)
	}
	ev := s.pullEvent(r, p, action, "someone")
	s.mu.Unlock()
	s.send("pull_request", ev)
	return nil
}

// Review submits a review by a person: APPROVED, CHANGES_REQUESTED or COMMENTED.
func (s *Server) Review(owner, name string, number int, user, state, body string) error {
	s.mu.Lock()
	r := s.repos[key(owner, name)]
	if r == nil || number < 1 || number > len(r.Pulls) {
		s.mu.Unlock()
		return errors.New("no such pull request")
	}
	p := r.Pulls[number-1]
	rv := &Review{ID: s.id(), User: user, State: state, Body: body, CommitID: p.HeadSHA}
	p.Reviews = append(p.Reviews, rv)
	ev := &github.PullRequestReviewEvent{
		Action: new("submitted"), Review: reviewJSON(rv), PullRequest: s.pullJSON(r, p),
		Repo: s.repoJSON(r), Sender: user2(user), Installation: s.installJSON(),
	}
	s.mu.Unlock()
	s.send("pull_request_review", ev)
	return nil
}

// Dismiss dismisses a person's approvals of a pull request, as branch protection does after a push.
func (s *Server) Dismiss(owner, name string, number int) error {
	s.mu.Lock()
	r := s.repos[key(owner, name)]
	if r == nil || number < 1 || number > len(r.Pulls) {
		s.mu.Unlock()
		return errors.New("no such pull request")
	}
	p := r.Pulls[number-1]
	var evs []*github.PullRequestReviewEvent
	for _, rv := range p.Reviews {
		if rv.State == "APPROVED" {
			rv.State = "DISMISSED"
			evs = append(evs, &github.PullRequestReviewEvent{
				Action: new("dismissed"), Review: reviewJSON(rv), PullRequest: s.pullJSON(r, p),
				Repo: s.repoJSON(r), Sender: user2("someone"), Installation: s.installJSON(),
			})
		}
	}
	s.mu.Unlock()
	for _, ev := range evs {
		s.send("pull_request_review", ev)
	}
	return nil
}

// FinishChecks completes check runs on a commit: name → log; a non-empty log fails the check,
// an empty one passes it.
func (s *Server) FinishChecks(owner, name, sha string, checks map[string]string) error {
	s.mu.Lock()
	r := s.repos[key(owner, name)]
	if r == nil {
		s.mu.Unlock()
		return errors.New("no such repository")
	}
	names := make([]string, 0, len(checks))
	for n := range checks {
		names = append(names, n)
	}
	slices.Sort(names)
	var evs []*github.CheckRunEvent
	for _, n := range names {
		c := &CheckRun{ID: s.id(), Name: n, HeadSHA: sha, Status: "completed", Conclusion: "success", Log: checks[n]}
		if checks[n] != "" {
			c.Conclusion, c.Summary = "failure", "The job failed."
		}
		r.Checks = append(r.Checks, c)
		evs = append(evs, &github.CheckRunEvent{
			Action: new("completed"), CheckRun: s.checkJSON(r, c), Repo: s.repoJSON(r),
			Sender: user2("github-actions[bot]"), Installation: s.installJSON(),
		})
	}
	s.mu.Unlock()
	for _, ev := range evs {
		s.send("check_run", ev)
	}
	return nil
}

// SetStatus reports a commit status on a commit, as a CI system outside GitHub does: state is
// pending, success, failure or error.
func (s *Server) SetStatus(owner, name, sha, context, state, description string) error {
	if !slices.Contains([]string{"pending", "success", "failure", "error"}, state) {
		return fmt.Errorf("no such state: %s", state)
	}
	s.mu.Lock()
	r := s.repos[key(owner, name)]
	if r == nil {
		s.mu.Unlock()
		return errors.New("no such repository")
	}
	st := &Status{ID: s.id(), Context: context, HeadSHA: sha, State: state, Description: description}
	r.Statuses = append(r.Statuses, st)
	j := s.statusJSON(r, st)
	ev := &github.StatusEvent{
		ID: j.ID, SHA: new(sha), State: j.State, Context: j.Context, Description: j.Description, TargetURL: j.TargetURL,
		Repo: s.repoJSON(r), Sender: user2("ci-bot"), Installation: s.installJSON(),
	}
	s.mu.Unlock()
	s.send("status", ev)
	return nil
}

// StartCheck adds a check run that's still running on a commit.
func (s *Server) StartCheck(owner, name, sha, check string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r := s.repos[key(owner, name)]; r != nil {
		r.Checks = append(r.Checks, &CheckRun{ID: s.id(), Name: check, HeadSHA: sha, Status: "in_progress"})
	}
}

// Tokens returns the tokens the fake gave out.
func (s *Server) Tokens() []Token {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Token, 0, len(s.tokens))
	for _, t := range s.tokens {
		out = append(out, *t)
	}
	return out
}

// pushed is called after a push: pull requests whose head branch moved get their new commit and
// a synchronize event.
func (s *Server) pushed(owner, name, by string) {
	s.mu.Lock()
	r := s.repos[key(owner, name)]
	if r == nil {
		s.mu.Unlock()
		return
	}
	pulls := slices.Clone(r.Pulls)
	s.mu.Unlock()
	for _, p := range pulls {
		sha := s.head(owner, name, p.Head)
		s.mu.Lock()
		moved := p.State == "open" && sha != "" && sha != p.HeadSHA
		var ev *github.PullRequestEvent
		if moved {
			p.HeadSHA = sha
			ev = s.pullEvent(r, p, "synchronize", by)
		}
		s.mu.Unlock()
		if ev != nil {
			s.pullRef(owner, name, p.Number, sha)
			s.send("pull_request", ev)
		}
	}
}

// pullRef keeps refs/pull/<n>/head at a pull request's head, as GitHub does.
func (s *Server) pullRef(owner, name string, number int, sha string) {
	_, _ = git(s.GitDir(owner, name), "", "update-ref", fmt.Sprintf("refs/pull/%d/head", number), sha)
}

// send signs and posts an event to the webhook, if there is one.
func (s *Server) send(name string, payload any) {
	body, err := json.Marshal(payload)
	if err != nil {
		panic(err)
	}
	ev := Event{Name: name, Delivery: fmt.Sprintf("fake-%d", time.Now().UnixNano()), Payload: body}
	if s.Webhook != "" {
		mac := hmac.New(sha256.New, []byte(s.Secret))
		mac.Write(body)
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, s.Webhook, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-GitHub-Event", name)
		req.Header.Set("X-GitHub-Delivery", ev.Delivery)
		req.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
		if res, err := http.DefaultClient.Do(req); err == nil {
			ev.Status = res.StatusCode
			res.Body.Close()
		}
	}
	s.mu.Lock()
	s.Sent = append(s.Sent, ev)
	s.mu.Unlock()
}

// Events returns the events sent with a name, "" for all.
func (s *Server) Events(name string) []Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Event
	for _, e := range s.Sent {
		if name == "" || e.Name == name {
			out = append(out, e)
		}
	}
	return out
}

// JSON as GitHub sends it, with go-github's types.

func user2(login string) *github.User {
	typ := "User"
	if strings.HasSuffix(login, "[bot]") {
		typ = "Bot"
	}
	return &github.User{Login: new(login), Type: new(typ)}
}

func (s *Server) installJSON() *github.Installation { return &github.Installation{ID: new(int64(1))} }

func (s *Server) repoJSON(r *Repo) *github.Repository {
	return &github.Repository{
		ID: new(r.ID), Name: new(r.Name), FullName: new(r.Owner + "/" + r.Name),
		Owner: user2(r.Owner), DefaultBranch: new(r.DefaultBranch), Private: new(r.Private),
		CloneURL: new(s.CloneURL(r.Owner, r.Name)), HTMLURL: new(fmt.Sprintf("%s/%s/%s", s.BaseURL, r.Owner, r.Name)),
	}
}

func (s *Server) pullJSON(r *Repo, p *Pull) *github.PullRequest {
	head := s.repoJSON(r)
	if p.Fork {
		head.ID, head.FullName, head.Owner = new(r.ID+1_000_000), new(p.User+"/"+r.Name), user2(p.User)
	}
	return &github.PullRequest{
		Number: new(p.Number), Title: new(p.Title), Body: new(p.Body), State: new(p.State),
		Draft: new(p.Draft), Merged: new(p.Merged), User: user2(p.User),
		HTMLURL:   new(fmt.Sprintf("%s/%s/%s/pull/%d", s.BaseURL, r.Owner, r.Name, p.Number)),
		Head:      &github.PullRequestBranch{Ref: new(p.Head), SHA: new(p.HeadSHA), Repo: head},
		Base:      &github.PullRequestBranch{Ref: new(p.Base), Repo: s.repoJSON(r)},
		CreatedAt: &github.Timestamp{Time: p.CreatedAt},
	}
}

func (s *Server) pullEvent(r *Repo, p *Pull, action, by string) *github.PullRequestEvent {
	return &github.PullRequestEvent{
		Action: new(action), Number: new(p.Number), PullRequest: s.pullJSON(r, p),
		Repo: s.repoJSON(r), Sender: user2(by), Installation: s.installJSON(),
	}
}

func reviewJSON(rv *Review) *github.PullRequestReview {
	return &github.PullRequestReview{
		ID: new(rv.ID), User: user2(rv.User), State: new(rv.State), Body: new(rv.Body),
		CommitID: new(rv.CommitID),
	}
}

func (s *Server) checkJSON(r *Repo, c *CheckRun) *github.CheckRun {
	out := &github.CheckRun{
		ID: new(c.ID), Name: new(c.Name), HeadSHA: new(c.HeadSHA), Status: new(c.Status),
		DetailsURL: new(fmt.Sprintf("%s/%s/%s/actions/runs/1/job/%d", s.BaseURL, r.Owner, r.Name, c.ID)),
		App:        &github.App{Slug: new("github-actions")},
		Output:     &github.CheckRunOutput{Summary: new(c.Summary)},
	}
	if c.Conclusion != "" && c.Status == "completed" {
		out.Conclusion = new(c.Conclusion)
	}
	return out
}

func (s *Server) statusJSON(r *Repo, st *Status) *github.RepoStatus {
	return &github.RepoStatus{
		ID: new(st.ID), State: new(st.State), Context: new(st.Context), Description: new(st.Description),
		TargetURL: new(fmt.Sprintf("%s/_fake/ci/%s/%s/%d", s.BaseURL, r.Owner, r.Name, st.ID)),
	}
}

// The API.

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.mux.ServeHTTP(w, r) }

func (s *Server) routes() {
	m := http.NewServeMux()
	m.HandleFunc("GET /api/v3/orgs/{owner}/repos", s.listRepos)
	m.HandleFunc("GET /api/v3/users/{owner}/repos", s.listRepos)
	m.HandleFunc("GET /api/v3/repos/{owner}/{repo}/installation", s.installation)
	m.HandleFunc("POST /api/v3/app/installations/{id}/access_tokens", s.accessToken)
	m.HandleFunc("GET /api/v3/app/installations", s.appInstallations)
	m.HandleFunc("GET /api/v3/installation/repositories", s.installationRepos)
	m.HandleFunc("GET /api/v3/repos/{owner}/{repo}/pulls", s.listPulls)
	m.HandleFunc("POST /api/v3/repos/{owner}/{repo}/pulls", s.createPull)
	m.HandleFunc("GET /api/v3/repos/{owner}/{repo}/pulls/{number}", s.getPull)
	m.HandleFunc("GET /api/v3/repos/{owner}/{repo}/pulls/{number}/files", s.pullFiles)
	m.HandleFunc("GET /api/v3/repos/{owner}/{repo}/pulls/{number}/reviews", s.listReviews)
	m.HandleFunc("POST /api/v3/repos/{owner}/{repo}/pulls/{number}/reviews", s.createReview)
	m.HandleFunc("PUT /api/v3/repos/{owner}/{repo}/pulls/{number}/reviews/{id}", s.updateReview)
	m.HandleFunc("POST /api/v3/repos/{owner}/{repo}/issues/{number}/comments", s.createComment)
	m.HandleFunc("PATCH /api/v3/repos/{owner}/{repo}/issues/comments/{id}", s.editComment)
	m.HandleFunc("DELETE /api/v3/repos/{owner}/{repo}/issues/comments/{id}", s.deleteComment)
	m.HandleFunc("GET /api/v3/repos/{owner}/{repo}/commits/{ref}/check-runs", s.checkRuns)
	m.HandleFunc("GET /api/v3/repos/{owner}/{repo}/commits/{ref}/status", s.combinedStatus)
	m.HandleFunc("GET /api/v3/repos/{owner}/{repo}/contents/{path...}", s.contents)
	m.HandleFunc("GET /api/v3/repos/{owner}/{repo}/actions/jobs/{id}/logs", s.jobLogs)
	m.HandleFunc("GET /_fake/logs/{id}", s.rawLog)
	m.HandleFunc("GET /{$}", s.page)
	m.HandleFunc("GET /{owner}/{repo}/compare/{branches...}", s.compare)
	m.HandleFunc("POST /_fake/{action}", s.act)
	m.HandleFunc("/{owner}/{repo}/{rest...}", s.gitHTTP)
	s.mux = m
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"message": msg})
}

// checkJWT verifies the App's JWT on a request.
func (s *Server) checkJWT(r *http.Request) bool {
	tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	parts := strings.Split(tok, ".")
	if !ok || len(parts) != 3 {
		return false
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return false
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if rsa.VerifyPKCS1v15(&s.Key.PublicKey, crypto.SHA256, sum[:], sig) != nil {
		return false
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return false
	}
	var claims struct {
		Iss string `json:"iss"`
		Exp int64  `json:"exp"`
		Iat int64  `json:"iat"`
	}
	if json.Unmarshal(raw, &claims) != nil || claims.Iss != strconv.FormatInt(s.AppID, 10) {
		return false
	}
	now := time.Now().Unix()
	return claims.Exp > now && claims.Exp-claims.Iat <= 600
}

// token returns the installation token a request carries, nil for none or an unknown one.
func (s *Server) token(r *http.Request) *Token {
	h := r.Header.Get("Authorization")
	var v string
	switch {
	case strings.HasPrefix(h, "Bearer "):
		v = strings.TrimPrefix(h, "Bearer ")
	case strings.HasPrefix(h, "token "):
		v = strings.TrimPrefix(h, "token ")
	case strings.HasPrefix(h, "Basic "):
		raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(h, "Basic "))
		if err != nil {
			return nil
		}
		_, v, _ = strings.Cut(string(raw), ":")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.tokens[v]
	if t == nil || time.Now().After(t.Expires) {
		return nil
	}
	return t
}

// allowed says whether a request may read (or write) a repository.
func (s *Server) allowed(r *http.Request, repo *Repo, write bool) bool {
	t := s.token(r)
	if t == nil {
		return !write && !repo.Private
	}
	if !slices.Contains(t.Repos, strings.ToLower(repo.Name)) {
		return false
	}
	return t.Write || !write
}

func (s *Server) repoFor(w http.ResponseWriter, r *http.Request, write bool) *Repo {
	s.mu.Lock()
	repo := s.repos[key(r.PathValue("owner"), r.PathValue("repo"))]
	s.mu.Unlock()
	if repo == nil || !s.allowed(r, repo, false) {
		fail(w, http.StatusNotFound, "Not Found")
		return nil
	}
	if write && !s.allowed(r, repo, true) {
		fail(w, http.StatusForbidden, "Resource not accessible by integration")
		return nil
	}
	return repo
}

// repoAndPull is the repository and pull request a request names, without checks.
func (s *Server) repoAndPull(r *http.Request) (*Repo, *Pull) {
	s.mu.Lock()
	defer s.mu.Unlock()
	repo := s.repos[key(r.PathValue("owner"), r.PathValue("repo"))]
	n, _ := strconv.Atoi(r.PathValue("number"))
	if repo == nil || n < 1 || n > len(repo.Pulls) {
		return repo, nil
	}
	return repo, repo.Pulls[n-1]
}

func (s *Server) pullFor(w http.ResponseWriter, r *http.Request, write bool) (*Repo, *Pull) {
	repo := s.repoFor(w, r, write)
	if repo == nil {
		return nil, nil
	}
	n, _ := strconv.Atoi(r.PathValue("number"))
	s.mu.Lock()
	defer s.mu.Unlock()
	if n < 1 || n > len(repo.Pulls) {
		fail(w, http.StatusNotFound, "Not Found")
		return nil, nil
	}
	return repo, repo.Pulls[n-1]
}

func (s *Server) listRepos(w http.ResponseWriter, r *http.Request) {
	owner := strings.ToLower(r.PathValue("owner"))
	authed := s.token(r) != nil
	s.mu.Lock()
	var out []*github.Repository
	for _, repo := range s.repos {
		if strings.ToLower(repo.Owner) == owner && (!repo.Private || authed) {
			out = append(out, s.repoJSON(repo))
		}
	}
	s.mu.Unlock()
	if out == nil {
		fail(w, http.StatusNotFound, "Not Found")
		return
	}
	slices.SortFunc(out, func(a, b *github.Repository) int { return strings.Compare(a.GetFullName(), b.GetFullName()) })
	if r.URL.Query().Get("page") != "" && r.URL.Query().Get("page") != "1" {
		out = []*github.Repository{}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) installation(w http.ResponseWriter, r *http.Request) {
	if !s.checkJWT(r) {
		fail(w, http.StatusUnauthorized, "A JSON web token could not be decoded")
		return
	}
	s.mu.Lock()
	repo := s.repos[key(r.PathValue("owner"), r.PathValue("repo"))]
	s.mu.Unlock()
	if repo == nil || !repo.Installed {
		fail(w, http.StatusNotFound, "Not Found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": 1, "app_id": s.AppID})
}

// appInstallations lists where the App is installed (D128): every account that has a repository
// the App is installed on, as one installation.
func (s *Server) appInstallations(w http.ResponseWriter, r *http.Request) {
	if !s.checkJWT(r) {
		fail(w, http.StatusUnauthorized, "A JSON web token could not be decoded")
		return
	}
	s.mu.Lock()
	owners := map[string]bool{}
	for _, repo := range s.repos {
		if repo.Installed {
			owners[repo.Owner] = true
		}
	}
	s.mu.Unlock()
	var out []*github.Installation
	for owner := range owners {
		out = append(out, &github.Installation{
			ID: new(int64(1)), Account: &github.User{Login: new(owner), Type: new("Organization")},
			RepositorySelection: new("all"), HTMLURL: new(fmt.Sprintf("%s/%s", s.BaseURL, owner)),
		})
	}
	slices.SortFunc(out, func(a, b *github.Installation) int {
		return strings.Compare(a.GetAccount().GetLogin(), b.GetAccount().GetLogin())
	})
	if r.URL.Query().Get("page") != "" && r.URL.Query().Get("page") != "1" {
		out = nil
	}
	writeJSON(w, http.StatusOK, out)
}

// installationRepos lists the repositories the App's installation can see: those it is installed
// on (D128).
func (s *Server) installationRepos(w http.ResponseWriter, r *http.Request) {
	if s.token(r) == nil {
		fail(w, http.StatusUnauthorized, "an installation token is required")
		return
	}
	s.mu.Lock()
	out := []*github.Repository{}
	for _, repo := range s.repos {
		if repo.Installed {
			out = append(out, s.repoJSON(repo))
		}
	}
	s.mu.Unlock()
	slices.SortFunc(out, func(a, b *github.Repository) int { return strings.Compare(a.GetFullName(), b.GetFullName()) })
	if r.URL.Query().Get("page") != "" && r.URL.Query().Get("page") != "1" {
		out = []*github.Repository{}
	}
	writeJSON(w, http.StatusOK, &github.ListRepositories{TotalCount: new(len(out)), Repositories: out})
}

func (s *Server) accessToken(w http.ResponseWriter, r *http.Request) {
	if !s.checkJWT(r) {
		fail(w, http.StatusUnauthorized, "A JSON web token could not be decoded")
		return
	}
	var in struct {
		Repositories []string          `json:"repositories"`
		Permissions  map[string]string `json:"permissions"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		fail(w, http.StatusUnprocessableEntity, "a body is required")
		return
	}
	buf := make([]byte, 16)
	_, _ = rand.Read(buf)
	t := &Token{Value: "ghs_" + hex.EncodeToString(buf), Expires: time.Now().Add(time.Hour)}
	// GitHub lets an installation token cover named repositories or the whole installation; an
	// empty list names all of them (D128's listing asks for that).
	for _, n := range in.Repositories {
		t.Repos = append(t.Repos, strings.ToLower(n))
	}
	for _, v := range in.Permissions {
		if v == "write" {
			t.Write = true
		}
	}
	s.mu.Lock()
	s.tokens[t.Value] = t
	s.mu.Unlock()
	writeJSON(w, http.StatusCreated, map[string]any{"token": t.Value, "expires_at": t.Expires.UTC().Format(time.RFC3339), "permissions": in.Permissions})
}

func (s *Server) listPulls(w http.ResponseWriter, r *http.Request) {
	repo := s.repoFor(w, r, false)
	if repo == nil {
		return
	}
	state, head := r.URL.Query().Get("state"), r.URL.Query().Get("head")
	if state == "" {
		state = "open"
	}
	s.mu.Lock()
	out := []*github.PullRequest{}
	for _, p := range repo.Pulls {
		if (state == "all" || p.State == state) && (head == "" || !p.Fork && strings.EqualFold(head, repo.Owner+":"+p.Head)) {
			out = append(out, s.pullJSON(repo, p))
		}
	}
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) createPull(w http.ResponseWriter, r *http.Request) {
	repo := s.repoFor(w, r, true)
	if repo == nil {
		return
	}
	var in github.CreatePullRequest
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	sha := s.head(repo.Owner, repo.Name, in.Head)
	if sha == "" || s.head(repo.Owner, repo.Name, in.Base) == "" {
		fail(w, http.StatusUnprocessableEntity, "Validation Failed")
		return
	}
	s.mu.Lock()
	for _, p := range repo.Pulls {
		if p.State == "open" && p.Head == in.Head {
			s.mu.Unlock()
			fail(w, http.StatusUnprocessableEntity, "A pull request already exists for "+repo.Owner+":"+p.Head+".")
			return
		}
	}
	p := &Pull{
		Number: len(repo.Pulls) + 1, Title: in.GetTitle(), Body: in.GetBody(), Head: in.Head, Base: in.Base,
		HeadSHA: sha, User: Bot, Draft: in.GetDraft(), State: "open", CreatedAt: time.Now(),
	}
	repo.Pulls = append(repo.Pulls, p)
	out := s.pullJSON(repo, p)
	ev := s.pullEvent(repo, p, "opened", Bot)
	s.mu.Unlock()
	s.pullRef(repo.Owner, repo.Name, p.Number, sha)
	s.send("pull_request", ev)
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) getPull(w http.ResponseWriter, r *http.Request) {
	repo, p := s.pullFor(w, r, false)
	if p == nil {
		return
	}
	s.mu.Lock()
	out := s.pullJSON(repo, p)
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, out)
}

// pullFiles lists a pull request's changed files with their patches, from git.
func (s *Server) pullFiles(w http.ResponseWriter, r *http.Request) {
	repo, p := s.pullFor(w, r, false)
	if p == nil {
		return
	}
	dir := s.GitDir(repo.Owner, repo.Name)
	names, err := git(dir, "", "diff", "--name-only", "refs/heads/"+p.Base+"..."+p.HeadSHA)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := []*github.CommitFile{}
	for _, n := range strings.Fields(names) {
		patch, _ := git(dir, "", "diff", "--no-color", "refs/heads/"+p.Base+"..."+p.HeadSHA, "--", n)
		if i := strings.Index(patch, "\n@@"); i >= 0 {
			patch = patch[i+1:]
		}
		out = append(out, &github.CommitFile{Filename: new(n), Status: new("modified"), Patch: new(patch)})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) listReviews(w http.ResponseWriter, r *http.Request) {
	_, p := s.pullFor(w, r, false)
	if p == nil {
		return
	}
	s.mu.Lock()
	out := []*github.PullRequestReview{}
	for _, rv := range p.Reviews {
		out = append(out, reviewJSON(rv))
	}
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) createReview(w http.ResponseWriter, r *http.Request) {
	_, p := s.pullFor(w, r, true)
	if p == nil {
		return
	}
	var in github.PullRequestReviewRequest
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	states := map[string]string{"COMMENT": "COMMENTED", "APPROVE": "APPROVED", "REQUEST_CHANGES": "CHANGES_REQUESTED"}
	state, ok := states[in.GetEvent()]
	if !ok {
		fail(w, http.StatusUnprocessableEntity, "event must be COMMENT, APPROVE or REQUEST_CHANGES")
		return
	}
	rv := &Review{User: Bot, State: state, Body: in.GetBody(), CommitID: in.GetCommitID()}
	repo, _ := s.repoAndPull(r)
	for _, c := range in.Comments {
		// Like GitHub: a comment must be on a line of the diff's new side.
		patch, _ := git(s.GitDir(repo.Owner, repo.Name), "", "diff", "--no-color", "refs/heads/"+p.Base+"..."+p.HeadSHA, "--", c.GetPath())
		if c.GetSide() != "RIGHT" || !githubapp.PatchLines(patch)[c.GetLine()] {
			fail(w, http.StatusUnprocessableEntity, "Pull request review thread line must be part of the diff")
			return
		}
		rv.Comments = append(rv.Comments, ReviewComment{Path: c.GetPath(), Line: c.GetLine(), Body: c.GetBody()})
	}
	s.mu.Lock()
	rv.ID = s.id()
	if rv.CommitID == "" {
		rv.CommitID = p.HeadSHA
	}
	p.Reviews = append(p.Reviews, rv)
	out := reviewJSON(rv)
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, out)
}

// updateReview rewrites a review's text, like GitHub: its comments on lines stay.
func (s *Server) updateReview(w http.ResponseWriter, r *http.Request) {
	_, p := s.pullFor(w, r, true)
	if p == nil {
		return
	}
	var in struct {
		Body string `json:"body"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, rv := range p.Reviews {
		if rv.ID == id {
			rv.Body = in.Body
			writeJSON(w, http.StatusOK, reviewJSON(rv))
			return
		}
	}
	fail(w, http.StatusNotFound, "Not Found")
}

func (s *Server) createComment(w http.ResponseWriter, r *http.Request) {
	_, p := s.pullFor(w, r, true)
	if p == nil {
		return
	}
	var in github.IssueCommentRequest
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	s.mu.Lock()
	id := s.id()
	p.Comments = append(p.Comments, Comment{ID: id, User: Bot, Body: in.Body})
	s.mu.Unlock()
	writeJSON(w, http.StatusCreated, &github.IssueComment{ID: new(id), Body: new(in.Body)})
}

func (s *Server) deleteComment(w http.ResponseWriter, r *http.Request) {
	repo := s.repoFor(w, r, true)
	if repo == nil {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range repo.Pulls {
		for i := range p.Comments {
			if p.Comments[i].ID == id {
				p.Comments = append(p.Comments[:i], p.Comments[i+1:]...)
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
	}
	fail(w, http.StatusNotFound, "Not Found")
}

func (s *Server) editComment(w http.ResponseWriter, r *http.Request) {
	repo := s.repoFor(w, r, true)
	if repo == nil {
		return
	}
	var in github.IssueComment
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range repo.Pulls {
		for i := range p.Comments {
			if p.Comments[i].ID == id {
				p.Comments[i].Body = in.GetBody()
				writeJSON(w, http.StatusOK, &github.IssueComment{ID: &id, Body: new(in.GetBody())})
				return
			}
		}
	}
	http.Error(w, "no such comment", http.StatusNotFound)
}

func (s *Server) checkRuns(w http.ResponseWriter, r *http.Request) {
	repo := s.repoFor(w, r, false)
	if repo == nil {
		return
	}
	ref := r.PathValue("ref")
	if sha := s.head(repo.Owner, repo.Name, ref); sha != "" {
		ref = sha
	}
	s.mu.Lock()
	// The latest run of each check, as with filter=latest, GitHub's default.
	latest := map[string]*CheckRun{}
	var names []string
	for _, c := range repo.Checks {
		if c.HeadSHA == ref {
			if latest[c.Name] == nil {
				names = append(names, c.Name)
			}
			latest[c.Name] = c
		}
	}
	runs := []*github.CheckRun{}
	for _, n := range names {
		runs = append(runs, s.checkJSON(repo, latest[n]))
	}
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, &github.ListCheckRunsResults{Total: new(len(runs)), CheckRuns: runs})
}

// combinedStatus is a commit's statuses as GitHub combines them: the latest of each context, and
// one state for all (failure if one failed or errored, pending if one is pending or there are
// none, else success).
func (s *Server) combinedStatus(w http.ResponseWriter, r *http.Request) {
	repo := s.repoFor(w, r, false)
	if repo == nil {
		return
	}
	ref := r.PathValue("ref")
	if sha := s.head(repo.Owner, repo.Name, ref); sha != "" {
		ref = sha
	}
	s.mu.Lock()
	latest := map[string]*Status{}
	var contexts []string
	for _, st := range repo.Statuses {
		if st.HeadSHA == ref {
			if latest[st.Context] == nil {
				contexts = append(contexts, st.Context)
			}
			latest[st.Context] = st
		}
	}
	state := "success"
	if len(contexts) == 0 {
		state = "pending"
	}
	statuses := []*github.RepoStatus{}
	for _, c := range contexts {
		st := latest[c]
		switch {
		case st.State == "failure" || st.State == "error":
			state = "failure"
		case st.State == "pending" && state != "failure":
			state = "pending"
		}
		statuses = append(statuses, s.statusJSON(repo, st))
	}
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, &github.CombinedStatus{State: new(state), SHA: new(ref), TotalCount: new(len(statuses)), Statuses: statuses})
}

// contents serves a file or a directory listing from a repository's default branch, as GitHub's
// contents API does: a file is its base64-encoded content, a directory the entries in it, in
// order; a path that isn't there is a 404. App.PullTemplate reads pull request templates here.
func (s *Server) contents(w http.ResponseWriter, r *http.Request) {
	repo := s.repoFor(w, r, false)
	if repo == nil {
		return
	}
	path := r.PathValue("path")
	entry := repo.DefaultBranch + ":" + path
	typ, err := git(s.GitDir(repo.Owner, repo.Name), "", "cat-file", "-t", entry)
	if err != nil {
		fail(w, http.StatusNotFound, "Not Found")
		return
	}
	switch typ {
	case "blob":
		raw, err := gitRaw(s.GitDir(repo.Owner, repo.Name), "cat-file", "-p", entry)
		if err != nil {
			fail(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"type": "file", "encoding": "base64", "size": len(raw), "name": filepath.Base(path), "path": path,
			"content": base64.StdEncoding.EncodeToString(raw),
		})
	case "tree":
		// listing of a folder, entries sorted by name as GitHub sorts them, with each file's size
		list, err := git(s.GitDir(repo.Owner, repo.Name), "", "ls-tree", "-l", entry)
		if err != nil {
			fail(w, http.StatusInternalServerError, err.Error())
			return
		}
		var out []map[string]any
		for _, line := range strings.Split(list, "\n") {
			// <mode> <type> <sha> <size>	<name>
			fields := strings.Fields(line)
			if len(fields) < 5 {
				continue
			}
			name := strings.Join(fields[4:], " ")
			size, _ := strconv.Atoi(fields[3])
			out = append(out, map[string]any{
				"type": fields[1], "size": size, "name": name,
				"path": strings.TrimSuffix(path, "/") + "/" + name,
			})
		}
		if out == nil {
			out = []map[string]any{}
		}
		writeJSON(w, http.StatusOK, out)
	default:
		fail(w, http.StatusUnprocessableEntity, "a symlink or submodule is not served")
	}
}

// jobLogs sends a job's log the way GitHub does: a redirect to where it's stored.
func (s *Server) jobLogs(w http.ResponseWriter, r *http.Request) {
	repo := s.repoFor(w, r, false)
	if repo == nil {
		return
	}
	id := r.PathValue("id")
	s.mu.Lock()
	found := false
	for _, c := range repo.Checks {
		if strconv.FormatInt(c.ID, 10) == id {
			found = true
		}
	}
	s.mu.Unlock()
	if !found {
		fail(w, http.StatusNotFound, "Not Found")
		return
	}
	http.Redirect(w, r, s.BaseURL+"/_fake/logs/"+id, http.StatusFound)
}

func (s *Server) rawLog(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, repo := range s.repos {
		for _, c := range repo.Checks {
			if strconv.FormatInt(c.ID, 10) == id {
				w.Header().Set("Content-Type", "text/plain")
				_, _ = w.Write([]byte(c.Log))
				return
			}
		}
	}
	http.NotFound(w, r)
}

// gitHTTP serves git over https with git http-backend: fetching as GitHub allows it, pushing
// only with a token that can write.
func (s *Server) gitHTTP(w http.ResponseWriter, r *http.Request) {
	owner, name := r.PathValue("owner"), strings.TrimSuffix(r.PathValue("repo"), ".git")
	s.mu.Lock()
	repo := s.repos[key(owner, name)]
	s.mu.Unlock()
	if repo == nil {
		http.NotFound(w, r)
		return
	}
	push := r.URL.Query().Get("service") == "git-receive-pack" || strings.HasSuffix(r.URL.Path, "/git-receive-pack")
	if !s.allowed(r, repo, push) {
		w.Header().Set("WWW-Authenticate", `Basic realm="GitHub"`)
		http.Error(w, "authentication required", http.StatusUnauthorized)
		return
	}
	h := &cgi.Handler{
		Path: gitPath(), Args: []string{"http-backend"}, Root: "/",
		Env: []string{"GIT_PROJECT_ROOT=" + s.Dir, "GIT_HTTP_EXPORT_ALL=1", "REMOTE_USER=x-access-token"},
	}
	// The path as git http-backend wants it: /<owner>/<repo>.git/…
	r2 := r.Clone(r.Context())
	r2.URL.Path = fmt.Sprintf("/%s/%s.git/%s", repo.Owner, repo.Name, r.PathValue("rest"))
	h.ServeHTTP(w, r2)
	if push && r.Method == http.MethodPost {
		s.pushed(repo.Owner, repo.Name, Bot)
	}
}

func gitPath() string {
	if p, err := exec.LookPath("git"); err == nil {
		return p
	}
	return "git"
}
