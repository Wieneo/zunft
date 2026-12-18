// Package runner is `zunft run`: what runs inside a run's sandbox. It fetches the briefing,
// clones the repository through Zunft's git proxy, configures the harness to use Zunft's
// model proxy and MCP server, and runs it until the agent has submitted its result.
package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"zunft/internal/gitx"
)

// Env is the runner's configuration, from environment variables the sandbox sets.
type Env struct {
	Token  string // ZUNFT_RUN_TOKEN
	URL    string // ZUNFT_RUN_URL: the server's internal address (model proxy, MCP, runner API)
	GitURL string // ZUNFT_RUN_GIT_URL: the worker's internal address (git proxy)
	Dir    string // ZUNFT_RUN_DIR: where to work; a new temporary directory if empty
	// OpenCode is the harness binary (ZUNFT_RUN_OPENCODE).
	OpenCode string
	// OCR is the open-code-review binary a native OCR pass runs (ZUNFT_RUN_OCR).
	OCR string
	// Probe is a public address (host:port) the sandbox must not reach: the runner checks its
	// isolation before anything else (ZUNFT_RUN_ISOLATION_PROBE). Empty skips the check.
	Probe string
}

func EnvFromOS() Env {
	e := Env{
		Token: os.Getenv("ZUNFT_RUN_TOKEN"), URL: strings.TrimRight(os.Getenv("ZUNFT_RUN_URL"), "/"),
		GitURL: strings.TrimRight(os.Getenv("ZUNFT_RUN_GIT_URL"), "/"), Dir: os.Getenv("ZUNFT_RUN_DIR"),
		OpenCode: os.Getenv("ZUNFT_RUN_OPENCODE"), OCR: os.Getenv("ZUNFT_RUN_OCR"),
		Probe: os.Getenv("ZUNFT_RUN_ISOLATION_PROBE"),
	}
	if e.GitURL == "" {
		e.GitURL = e.URL
	}
	if e.OpenCode == "" {
		e.OpenCode = "opencode"
	}
	if e.OCR == "" {
		e.OCR = "ocr"
	}
	return e
}

// Briefing is what Zunft tells the runner (runs.Briefing on the server's side).
type Briefing struct {
	RunID           string    `json:"runId"`
	Role            string    `json:"role"`
	Reads           []ReadRef `json:"reads,omitempty"`
	Title           string    `json:"title"`
	Description     string    `json:"description,omitempty"`
	Repo            string    `json:"repo"`
	Base            string    `json:"base"`
	Head            string    `json:"head"`
	Prompt          string    `json:"prompt"`
	Harness         string    `json:"harness"`
	Model           string    `json:"model"`
	ContextWindow   int       `json:"contextWindow"`
	ReasoningEffort string    `json:"reasoningEffort"`
	Deadline        time.Time `json:"deadline"`
	ReadOnly        bool      `json:"readOnly"`
	Reminder        string    `json:"reminder"`
	// SubmitTool is the tool the agent hands its result in with (answer.go).
	SubmitTool string `json:"submitTool"`
	// Engineer runs.
	Branch         string `json:"branch"`
	GitAuthorName  string `json:"gitAuthorName"`
	GitAuthorEmail string `json:"gitAuthorEmail"`
	// Dependencies are requests the runner repeats before the agent starts (D99).
	Dependencies []DependencyReplay `json:"dependencies"`
	// Continue: the run continues a paused task, from the paused change's commits.
	Continue bool `json:"continue"`
	// Rebase: the change another branch brings, replayed onto the base when the run starts
	// (D133). A conflict fix sets it: the branch is rebased onto the repository's current
	// default branch, conflicts left unresolved for the agent to work out. With Continue, it is
	// the head of the previous change, whose commits are replayed onto the base: the head of
	// the pushed branch, which someone else pushed to (D137).
	Rebase string `json:"rebase"`
	// RebaseFrom: the commit the change to replay starts from; empty: where Rebase left the
	// base's history.
	RebaseFrom string `json:"rebaseFrom"`
}

// ReadRef is a repository the run may read, and the commit to check it out at. Ref empty: its
// default branch. Ref set: a change of the run's own case (D143), served to the run as a
// bundle, because no remote has it before an ack.
type ReadRef struct {
	Name string `json:"name"`
	Ref  string `json:"ref,omitempty"`
}

// state is what Zunft knows about the run: whether the agent submitted, and whether the
// runner should upload its change.
type state struct {
	Submitted bool `json:"submitted"`
	Upload    bool `json:"upload"`
}

// OpenCode's tools that reach the internet: off in every run (egress, D66). Zunft's checked web
// tools come over MCP instead.
var webToolActions = []string{"webfetch", "websearch"}

// The permission action that changes files: off for read-only roles such as QA. OpenCode's
// "edit" action covers its edit, write and patch tools.
const writeAction = "edit"

// nudges is how often the runner reminds an agent that stopped without submitting.
const nudges = 2

type runner struct {
	env  Env
	http *http.Client
	log  *slog.Logger
}

// Run does one run. It returns an error when the agent didn't submit its result.
func Run(ctx context.Context, env Env, log *slog.Logger) error {
	if env.Token == "" || env.URL == "" {
		return errors.New("ZUNFT_RUN_TOKEN and ZUNFT_RUN_URL are required")
	}
	r := &runner{env: env, http: &http.Client{Timeout: 30 * time.Second}, log: log}
	err := r.run(ctx)
	if err != nil {
		r.note(fmt.Sprintf("Runner failed: %v", err))
	}
	return err
}

func (r *runner) run(ctx context.Context) error {
	if r.env.Probe != "" {
		if err := Isolated(ctx, r.env.Probe, 30*time.Second); err != nil {
			return err
		}
	}
	var b Briefing
	if err := r.get("/run/v1/briefing", &b); err != nil {
		return fmt.Errorf("briefing: %w", err)
	}
	if b.Harness != "opencode" && b.Harness != harnessOCR {
		return fmt.Errorf("harness %q isn't supported yet", b.Harness)
	}
	dir := r.env.Dir
	if dir == "" {
		d, err := os.MkdirTemp("", "zunft-run-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(d)
		dir = d
	}
	repo := filepath.Join(dir, "repo")
	if err := r.clone(ctx, b, repo); err != nil {
		return fmt.Errorf("clone: %w", err)
	}
	r.cloneNeighbours(ctx, dir, b.Reads)
	if b.Branch != "" {
		r.markNeighbours(ctx, dir, b) // a run that changes files: to see what it changed elsewhere
	}
	if err := r.startingTree(ctx, dir, repo, b); err != nil {
		return err
	}
	if b.Branch != "" {
		r.note(fmt.Sprintf("Cloned %s; %s checked out on the branch %s.", b.Repo, b.Base, b.Branch))
	} else {
		r.note(fmt.Sprintf("Cloned %s; base %s, head %s checked out.", b.Repo, b.Base, b.Head))
	}
	// The repository's addresses, which fetch_page may load as they are: reported now, before
	// the agent starts, because later the agent could report its own.
	if urls := repoURLs(ctx, repo); len(urls) > 0 {
		if err := r.post("/run/v1/urls", map[string]any{"urls": urls}); err != nil {
			r.log.Warn("runner: report the repository's addresses", "err", err)
		}
	}
	if b.Harness == harnessOCR {
		// A native OpenCodeReview pass (D134): ocr reviews the change itself, through Zunft's
		// model proxy, and the runner hands its findings to Zunft.
		return r.ocrReview(ctx, dir, repo, b)
	}
	if err := r.writeOpenCodeConfig(dir, b); err != nil {
		return err
	}
	reminder := b.Reminder
	if reminder == "" {
		reminder = "You haven't called your submit tool yet. Call it now, once, with your result."
	}
	// Dependencies (D99): earlier requests first, then whatever the agent asks for while it works.
	r.replayDependencies(ctx, dir, repo, b.Dependencies)
	depCtx, stopDeps := context.WithCancel(ctx)
	go r.serveDependencies(depCtx, dir, repo)
	answer, openCodeErr := r.opencode(ctx, dir, repo, b.Prompt, false)
	defer stopDeps()
	var st state
	for i := 1; ; i++ {
		var err error
		if st, err = r.state(); err != nil {
			return err
		}
		if st.Submitted {
			break // whatever OpenCode did afterwards doesn't matter
		}
		if openCodeErr != nil {
			return openCodeErr
		}
		// The agent may have written its result instead of calling its submit tool (answer.go).
		remind := reminder
		if submitted, problem := r.submitAnswer(ctx, b, answer); submitted {
			if st, err = r.state(); err != nil {
				return err
			}
			break
		} else if problem != "" {
			remind += "\n\nYour last answer was the tool's arguments as text. Zunft tried them, and the tool answered: " + tail(problem, 1000) + "\nCall the tool yourself, with that fixed."
		}
		if i > nudges {
			return fmt.Errorf("the agent didn't submit its result, even after %d reminders", nudges)
		}
		r.note(fmt.Sprintf("The agent stopped without submitting; reminder %d of %d.", i, nudges))
		answer, openCodeErr = r.opencode(ctx, dir, repo, remind, true)
	}
	stopDeps()
	if st.Upload {
		return r.upload(ctx, dir, repo, b)
	}
	return nil
}

// cloneNeighbours checks out the other repositories the run may read (D90, D91) next to its own,
// under neighbours/<name>: shallow, at their default branch's newest commit, through the git
// proxy like its own; at the change head the run's case gives (D143) when ReadRef.Ref is set,
// whose bundle Zunft serves because no remote has it before an ack. One that can't be fetched
// is noted and left out.
func (r *runner) cloneNeighbours(ctx context.Context, dir string, reads []ReadRef) {
	header := "Authorization: Bearer " + r.env.Token
	for _, rr := range reads {
		name := rr.Name
		dest := filepath.Join(dir, "neighbours", name)
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			r.note(fmt.Sprintf("Couldn't fetch %s: %v", name, err))
			continue
		}
		url := fmt.Sprintf("%s/git/%s.git", r.env.GitURL, name)
		if _, err := gitx.Git(ctx, "", header, "clone", "--quiet", "--depth", "1", url, dest); err != nil {
			r.note(fmt.Sprintf("Couldn't fetch %s: %v", name, err))
			continue
		}
		if rr.Ref == "" {
			continue
		}
		if err := r.checkoutSiblingChange(ctx, dest, rr); err != nil {
			r.note(fmt.Sprintf("Couldn't check out %s at its change in this case: %v", name, err))
		} else {
			r.note(fmt.Sprintf("%s is checked out at its change in this case (%s).", name, short(rr.Ref)))
		}
	}
}

// checkoutSiblingChange puts a neighbour at a change of the run's own case (D143): the change's
// bundle is served over the runner API (it isn't pushed before an ack), fetched into the
// checkout, and its head checked out.
func (r *runner) checkoutSiblingChange(ctx context.Context, dest string, rr ReadRef) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		r.env.URL+"/run/v1/change-set-bundle?repo="+url.QueryEscape(rr.Name)+"&head="+url.QueryEscape(rr.Ref), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+r.env.Token)
	// Not r.http: a large bundle needs more than the client's 30 seconds; the run's own
	// context bounds the call.
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(res.Body, 500))
		return fmt.Errorf("%s: %s", res.Status, strings.TrimSpace(string(body)))
	}
	bundle := filepath.Join(dest, "..", rr.Name+".bundle")
	body, err := io.ReadAll(io.LimitReader(res.Body, 64<<20))
	if err != nil {
		return err
	}
	if err := os.WriteFile(bundle, body, 0o600); err != nil {
		return err
	}
	defer os.Remove(bundle)
	// The bundle holds the change's one zunft/ branch. Fetching it brings the head, which no
	// remote has yet, into the checkout; then the head is checked out for reading.
	if _, err := gitx.Git(ctx, dest, "", "fetch", "--quiet", bundle, "refs/heads/zunft/*:refs/remotes/zunft/*"); err != nil {
		return err
	}
	if _, err := gitx.Git(ctx, dest, "", "checkout", "--quiet", "--detach", rr.Ref); err != nil {
		return err
	}
	if _, err := gitx.Git(ctx, dest, "", "branch", "-f", "zunft-base", "HEAD"); err != nil {
		return err
	}
	return nil
}

func short(sha string) string {
	if len(sha) > 8 {
		return sha[:8]
	}
	return sha
}

// clone fetches the repository through the git proxy and checks out the change. The token
// goes in a header for each command and is never stored in the clone.
func (r *runner) clone(ctx context.Context, b Briefing, repo string) error {
	header := "Authorization: Bearer " + r.env.Token
	if err := gitx.Clone(ctx, fmt.Sprintf("%s/git/%s.git", r.env.GitURL, b.Repo), repo, header); err != nil {
		return err
	}
	base, err := gitx.Resolve(ctx, repo, header, b.Base)
	if err != nil {
		return err
	}
	head, err := gitx.Resolve(ctx, repo, header, b.Head)
	if err != nil {
		return err
	}
	if _, err := gitx.Git(ctx, repo, "", "branch", "-f", "zunft-base", base); err != nil {
		return err
	}
	if b.Branch != "" {
		// The Engineer works on its own branch from the base, and commits as the bot.
		if _, err := gitx.Git(ctx, repo, "", "checkout", "--quiet", "-B", b.Branch, base); err != nil {
			return err
		}
		for k, v := range map[string]string{"user.name": b.GitAuthorName, "user.email": b.GitAuthorEmail} {
			if _, err := gitx.Git(ctx, repo, "", "config", k, v); err != nil {
				return err
			}
		}
	} else if _, err := gitx.Git(ctx, repo, "", "checkout", "--quiet", "-B", "zunft-head", head); err != nil {
		return err
	}
	return nil
}

// startingTree makes the clone's working tree what the agent starts on: the commits of the
// change the run continues, and a rebase where the run starts with one.
func (r *runner) startingTree(ctx context.Context, dir, repo string, b Briefing) error {
	if b.Continue {
		if err := r.continueChange(ctx, dir, repo, b); err != nil {
			return fmt.Errorf("the previous run's commits: %w", err)
		}
	}
	if b.Branch != "" && b.Rebase != "" {
		if err := r.rebase(ctx, repo, b); err != nil {
			return fmt.Errorf("clone: %w", err)
		}
	}
	// A repository could configure the harness itself (other providers, MCP servers): only the
	// runner's configuration counts. Last, once the working tree is what the agent starts on:
	// the commits a run continues, or a rebase, could bring such a file back.
	stripHarnessConfig(repo, r.note)
	return nil
}

// rebase replays the change another branch brings onto the base. For a conflict fix (D133) the
// run starts with the branch rebased onto the repository's current default branch. For a change
// that couldn't be pushed because someone else pushed to its branch (D137), the commits of that
// change, which continueChange fetched, are replayed onto the branch's new head. What the
// rebase can't merge cleanly is stopped on, in the working tree, for the Engineer to work out;
// the branch ends where the resolved rebase goes, which `pack` picks up.
func (r *runner) rebase(ctx context.Context, repo string, b Briefing) error {
	base, err := gitx.Git(ctx, repo, "", "rev-parse", "zunft-base")
	if err != nil {
		return err
	}
	// A conflict stops the rebase; `git rebase --continue` would open an editor. The replayed
	// commit's own message is what's wanted, so no editor ever opens.
	if _, err := gitx.Git(ctx, repo, "", "config", "core.editor", "true"); err != nil {
		return err
	}
	if _, err := gitx.Git(ctx, repo, "", "config", "sequence.editor", "true"); err != nil {
		return err
	}
	// What is replayed: the commits after the one the change starts from, where that is known;
	// else what the branch has that the base's history hasn't.
	up := b.RebaseFrom
	if up == "" {
		if up, err = gitx.Git(ctx, repo, "", "merge-base", base, b.Rebase); err != nil {
			return err
		}
	}
	out, err := gitx.Git(ctx, repo, "", "rebase", "--onto", base, up, b.Rebase)
	if err != nil {
		// A stopped rebase is the intended state: the conflicts wait for the Engineer. Anything
		// else ends the run before it starts.
		inProgress := false
		for _, dir := range []string{".git/rebase-merge", ".git/rebase-apply"} {
			if _, e := os.Stat(filepath.Join(repo, dir)); e == nil {
				inProgress = true
				break
			}
		}
		if !inProgress {
			return fmt.Errorf("rebase onto %s: %w: %s", cut8(b.Rebase), err, tail(out, 2000))
		}
		r.note(fmt.Sprintf("Rebased %s onto %s; it stopped on a conflict, for you to resolve.", cut8(b.Rebase), cut8(base)))
		return nil
	}
	r.note(fmt.Sprintf("Rebased %s onto %s cleanly.", cut8(b.Rebase), cut8(base)))
	return nil
}

func cut8(s string) string {
	if len(s) > 8 {
		return s[:8]
	}
	return s
}

// stripHarnessConfig removes a repository's own harness configuration, so a repository can't
// bring its own providers, agents or MCP servers.
func stripHarnessConfig(repo string, note func(string)) {
	for _, f := range []string{"opencode.json", "opencode.jsonc"} {
		if err := os.Remove(filepath.Join(repo, f)); err == nil {
			note("Ignored the repository's " + f + ".")
		}
	}
	// OpenCode reads agents, skills, commands and plugins from a repository's .opencode directory.
	if err := os.RemoveAll(filepath.Join(repo, ".opencode")); err == nil {
		note("Ignored the repository's .opencode/.")
	}
}

// The OpenCode config is milliseconds. The runtime's default gives up after 5 minutes without a
// first token, but a call can wait longer than that at Zunft's model gate on a busy model; the
// run's time limit bounds it.
const headerTimeout = 20 * 60 * 1000

// mcpExecutionTimeout is how long OpenCode waits for Zunft's MCP tools, in milliseconds:
// request_dependencies waits for a fetch that needs no person.
const mcpExecutionTimeout = 45 * 60 * 1000

func (r *runner) writeOpenCodeConfig(dir string, b Briefing) error {
	provider := map[string]any{
		"package": "@opencode/ai/providers/openai-compatible",
		"settings": map[string]any{
			"baseURL":       r.env.URL + "/llm/v1",
			"apiKey":        "{env:ZUNFT_RUN_TOKEN}",
			"headerTimeout": headerTimeout,
		},
		"models": map[string]any{b.Model: map[string]any{
			"name":  b.Model,
			"limit": map[string]any{"context": b.ContextWindow, "output": 8192},
		}},
	}
	if b.ReasoningEffort != "" {
		provider["body"] = map[string]any{"reasoning_effort": b.ReasoningEffort}
	}
	permissions := []map[string]any{}
	for _, a := range webToolActions {
		permissions = append(permissions, map[string]any{"action": a, "resource": "*", "effect": "deny"})
	}
	if b.ReadOnly {
		permissions = append(permissions, map[string]any{"action": writeAction, "resource": "*", "effect": "deny"})
	}
	model := "zunft/" + b.Model
	cfg := map[string]any{
		"$schema":       "https://opencode.ai/config.json",
		"model":         model,
		"small_model":   model,
		"update":        "disable",
		"default_agent": "build",
		"providers":     map[string]any{"zunft": provider},
		// Only Zunft's provider counts: OpenCode's built-in catalog and providers stay off.
		"policies": []map[string]any{
			{"action": "provider.use", "resource": "*", "effect": "deny"},
			{"action": "provider.use", "resource": "zunft", "effect": "allow"},
		},
		"mcp": map[string]any{"servers": map[string]any{"zunft": map[string]any{
			"type": "remote",
			"url":  r.env.URL + "/run/mcp",
			// Header auth: no OAuth (OAuth would need a browser and a token store).
			"oauth": false,
			// Tools come by their MCP names (zunft_submit_result), not through Code Mode.
			"codemode": false,
			"headers":  map[string]string{"Authorization": "Bearer {env:ZUNFT_RUN_TOKEN}"},
			// request_dependencies waits while a request goes through on its own and is fetched.
			"timeout": map[string]any{"startup": 60_000, "catalog": 60_000, "execution": mcpExecutionTimeout},
		}}},
		"permissions": permissions,
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(dir, "config", "opencode", "opencode.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

// opencode runs the harness headless until the agent stops, and returns the agent's last answer.
// With cont, it continues the last session instead of starting a new one.
func (r *runner) opencode(ctx context.Context, dir, repo, prompt string, cont bool) (string, error) {
	args := []string{"run", "--auto"}
	// Not --archived: it keeps sessions out of lists, but --continue then can't find them.
	if cont {
		args = append(args, "--continue")
	}
	cmd := exec.CommandContext(ctx, r.env.OpenCode, append(args, prompt)...)
	cmd.Dir = repo
	cmd.Env = r.toolEnv(dir)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	cmd.WaitDelay = 10 * time.Second
	err := cmd.Run()
	answer := strings.TrimSpace(stdout.String())
	if answer != "" {
		r.note("OpenCode's last answer: " + tail(answer, 4000))
	}
	if err != nil {
		return answer, fmt.Errorf("opencode: %v: %s", err, tail(strings.TrimSpace(stderr.String()), 2000))
	}
	return answer, nil
}

// toolEnv is the environment of OpenCode and of the commands the runner runs for the agent.
func (r *runner) toolEnv(dir string) []string {
	return append(os.Environ(),
		"XDG_CONFIG_HOME="+filepath.Join(dir, "config"),
		"XDG_DATA_HOME="+filepath.Join(dir, "data"),
	)
}

func (r *runner) state() (state, error) {
	var st state
	err := r.get("/run/v1/state", &st)
	return st, err
}

func (r *runner) get(path string, out any) error {
	req, err := http.NewRequest(http.MethodGet, r.env.URL+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+r.env.Token)
	res, err := r.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(res.Body, 500))
		return fmt.Errorf("%s: %s", res.Status, strings.TrimSpace(string(msg)))
	}
	return json.NewDecoder(res.Body).Decode(out)
}

// repoURLs returns the https addresses in the checked-out files, at most 5000.
func repoURLs(ctx context.Context, repo string) []string {
	out, err := gitx.Output(ctx, repo, "", "grep", "-h", "-o", "-I", "-E", `https://[A-Za-z0-9._~:/?#@!$&*+,;=%-]+`, "HEAD")
	if err != nil {
		return nil // also when there are none
	}
	seen := map[string]bool{}
	var urls []string
	for u := range strings.SplitSeq(out, "\n") {
		u = strings.TrimRight(strings.TrimSpace(u), ".,;:!?*")
		if len(u) > len("https://") && !seen[u] && len(urls) < 5000 {
			seen[u] = true
			urls = append(urls, u)
		}
	}
	return urls
}

// post sends JSON to the runner API.
func (r *runner) post(path string, body any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, r.env.URL+path, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+r.env.Token)
	req.Header.Set("Content-Type", "application/json")
	res, err := r.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(res.Body, 500))
		return fmt.Errorf("%s: %s", res.Status, strings.TrimSpace(string(msg)))
	}
	return nil
}

// note adds a line to the run's transcript; failures only go to the log.
func (r *runner) note(text string) {
	body, _ := json.Marshal(map[string]string{"text": text})
	req, err := http.NewRequest(http.MethodPost, r.env.URL+"/run/v1/notes", bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Authorization", "Bearer "+r.env.Token)
	req.Header.Set("Content-Type", "application/json")
	res, err := r.http.Do(req)
	if err != nil {
		r.log.Warn("runner: note", "err", err)
		return
	}
	res.Body.Close()
}

func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return "…" + s[len(s)-n:]
}

// Isolated checks that the sandbox can't reach the internet: a connection to probe, a public
// address, must fail. Some network policy engines let a new pod's first connections through until
// they know the pod, so it waits until the connection fails, up to wait; a sandbox that still
// reaches the internet then isn't one, and the run doesn't start. Nothing is sent to the probe.
func Isolated(ctx context.Context, probe string, wait time.Duration) error {
	deadline := time.Now().Add(wait)
	for {
		d := net.Dialer{Timeout: 2 * time.Second}
		c, err := d.DialContext(ctx, "tcp", probe)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return nil
		}
		_ = c.Close()
		if time.Now().After(deadline) {
			return fmt.Errorf("the sandbox reaches the internet (%s): the runs' network isn't isolated, so the run doesn't start; check that the cluster enforces the runs' NetworkPolicy", probe)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}
