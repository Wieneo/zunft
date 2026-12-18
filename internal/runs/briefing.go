package runs

import (
	"bytes"
	"context"
	"embed"
	"fmt"
	"strings"
	"text/template"
	"time"

	"github.com/google/uuid"
)

//go:embed roles/*.md
var roleFiles embed.FS

var roleTemplates = template.Must(template.ParseFS(roleFiles, "roles/*.md"))

type Briefing struct {
	RunID uuid.UUID `json:"runId"`
	Role  string    `json:"role"`
	// Reads names the other repositories the run may read (D90, D91): the runner checks them out
	// next to the run's own, under neighbours/<name>, before the agent starts. Ref, when set, is
	// the commit to check out — a change of the run's own case (D143): the run sees its sibling
	// change as it is, not the repository's default branch.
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
	// ReadOnly roles (QA) get no file-editing tools.
	ReadOnly bool `json:"readOnly"`
	// Engineer runs: the branch to commit on, and who the commits are by.
	Branch         string `json:"branch,omitempty"`
	GitAuthorName  string `json:"gitAuthorName,omitempty"`
	GitAuthorEmail string `json:"gitAuthorEmail,omitempty"`
	// Reminder is what the runner tells an agent that stopped without submitting.
	Reminder string `json:"reminder"`
	// SubmitTool is the tool the agent hands its result in with. When its answer is that tool's
	// arguments instead of a call, the runner makes the call with them (D115).
	SubmitTool string `json:"submitTool"`
	// Dependencies are the requests the runner repeats before the agent starts (D99).
	Dependencies []DependencyReplay `json:"dependencies,omitempty"`
	// Continue: the run continues a paused task; the runner puts the paused change's commits on
	// the branch first (GET /run/v1/previous-change).
	Continue bool `json:"continue,omitempty"`
	// Rebase: the change another branch brings, replayed onto Base when the run starts (D133).
	// Set on a conflict fix: the branch is rebased onto the repository's current default branch,
	// conflicts unresolved, so the Engineer works them out in the working tree. With Continue,
	// it is the head of the previous change, whose commits couldn't be pushed because someone
	// else pushed to the branch: they are replayed onto the branch's new head, Base (D137).
	Rebase string `json:"rebase,omitempty"`
	// RebaseFrom: the commit the change to replay starts from; what comes after it is replayed.
	// Empty: where Rebase left Base's history.
	RebaseFrom string `json:"rebaseFrom,omitempty"`
}

// DependencyReplay is a request the runner repeats before the agent starts.
type DependencyReplay struct {
	Command string   `json:"command"`
	Paths   []string `json:"paths"`
}

// ReadRef is a repository a run may read and the commit to check it out at. Ref empty: the
// repository's default branch, as always. Ref set: a change of the run's own case (D143) —
// its head is served to the run as a bundle, because it isn't pushed to the remote yet.
type ReadRef struct {
	Name string `json:"name"`
	Ref  string `json:"ref,omitempty"`
}

// DependencyBrief is what a briefing says about dependencies: the requests the runner repeats
// before the agent starts, and what the prompt tells the agent about the commands approved for
// its repository, so it asks in the words that need no one (D120); "" when there are none.
type DependencyBrief struct {
	Replays []DependencyReplay
	Prompt  string
}

// toolPrefix is how the harness names an MCP server's tools: OpenCode calls them <server>_<tool>,
// so the runner registering Zunft's MCP as "zunft" makes search_memory zunft_search_memory in a
// run. Prompts and reminders use these names, so the agent doesn't have to guess them.
const toolPrefix = "zunft_"

// Briefing is what a run's runner needs to start the harness. What every run gets is put
// together here; what its kind of work adds (the title, the prompt's variables, the branch to
// commit on) comes from the package that handles the kind (Work).
func (s *Service) Briefing(ctx context.Context, run Run) (Briefing, error) {
	w, err := s.workOf(run)
	if err != nil {
		return Briefing{}, err
	}
	k := kinds[run.Kind()]
	repo, err := s.Repo(ctx, run.RepoID)
	if err != nil {
		return Briefing{}, err
	}
	b := Briefing{
		RunID: run.ID, Role: run.Role, Repo: repo.Name, Harness: run.Harness, Model: s.cfg.Model,
		ContextWindow: s.cfg.ContextWindow, ReasoningEffort: s.cfg.ReasoningEffort, Deadline: run.Deadline,
		ReadOnly: !k.writes, Reminder: fmt.Sprintf(k.reminder, toolPrefix), SubmitTool: k.submit,
	}
	if b.Base, b.Head, err = s.change(ctx, w, run, repo); err != nil {
		return b, err
	}
	d := &Draft{Briefing: &b, Prompt: k.prompt, Vars: map[string]string{"Repo": repo.Name, "Tools": toolPrefix}}
	if s.summaries != nil {
		d.Vars["Summary"] = s.summaries.BriefingText(ctx, repo.ID)
	}
	if err := w.Brief(ctx, run, repo, d); err != nil {
		return b, err
	}
	if s.jira != nil && k.issues {
		if err := s.briefIssues(ctx, d.Vars); err != nil {
			return b, err
		}
	}
	// Addresses in the ticket or the change's description may be fetched as they are.
	if err := s.AddWebURLs(ctx, run.ID, "briefing", URLsIn(d.Vars["Title"]+"\n"+d.Vars["Description"])); err != nil {
		return b, err
	}
	reads, err := s.RunReads(ctx, run.ID)
	if err != nil {
		return b, err
	}
	refs := map[uuid.UUID]string{}
	if s.caseChangeRefs != nil {
		if m, err := s.caseChangeRefs(ctx, run); err != nil {
			return b, err
		} else {
			refs = m
		}
	}
	for _, r := range reads {
		rr := ReadRef{Name: r.Name}
		if h, ok := refs[r.ID]; ok && h != "" {
			rr.Ref = h
		}
		b.Reads = append(b.Reads, rr)
	}
	if s.dependencies != nil {
		deps, err := s.dependencies(ctx, run)
		if err != nil {
			return b, err
		}
		b.Dependencies, d.Vars["Dependencies"] = deps.Replays, deps.Prompt
	}
	var prompt bytes.Buffer
	err = roleTemplates.ExecuteTemplate(&prompt, d.Prompt, d.Vars)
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
		parts = append(parts, "Also mentioned: "+strings.Join(more, ", ")+". Read them with "+toolPrefix+"get_jira_issue.")
	}
	vars["Issues"] = strings.Join(parts, "\n\n")
	return nil
}
