package cases

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"zunft/internal/architect"
	"zunft/internal/engineer"
	"zunft/internal/enum"
	"zunft/internal/outbox"
	"zunft/internal/qa"
	"zunft/internal/runs"
)

// What a case's tickets and reviews tell about where it stands. Plain rules over what Zunft
// records: no model guesses here.

const (
	done    = "done"
	active  = "active"
	you     = "you"
	ci      = "ci"
	failed  = "failed"
	waiting = "pending"
)

// ticketGates are the decisions a ticket waits for. ob is the outbox item of its latest change,
// and awaitsMerge as for deriveTicket.
func ticketGates(wi engineer.WorkItem, ob *outbox.Item, p pending, awaitsMerge bool) []CaseGate {
	var out []CaseGate
	id := wi.ID
	// The change is pushed and a person opens its pull request, so that they are its author
	// (D124). Zunft hears of it from GitHub and the task has its pull request then; a branch
	// someone merged without one is done too.
	if awaitsPull(wi, ob) && awaitsMerge {
		out = append(out, CaseGate{Kind: "pull", ID: ob.ID, TicketID: &id, Title: "Open the pull request in " + wi.Repo.Name, Role: runs.RoleEngineer, Stage: "ship", Repo: wi.Repo.Name, CreatedAt: *ob.FinishedAt})
	}
	for _, it := range p.pushes[wi.ID] {
		g := CaseGate{Kind: "ack", ID: it.ID, TicketID: &id, Title: "Ack the push to " + wi.Repo.Name, Role: runs.RoleEngineer, Stage: "ship", Repo: wi.Repo.Name, CreatedAt: it.CreatedAt}
		if it.ChecksFix != nil {
			g.Kind, g.Title = "fix", fmt.Sprintf("Ack a fix for failing checks on #%d", it.ChecksFix.Number)
		}
		// QA's review before the ack (D102), when it didn't approve.
		if cs := wi.ChangeSet; cs != nil && cs.QA != nil && cs.QA.Review != nil && cs.ID == derefID(it.ChangeSetID) {
			switch cs.QA.Review.Verdict {
			case "request_changes":
				g.Title += ": QA still asks for changes"
			case "comment":
				g.Title += ": QA has comments"
			}
		}
		out = append(out, g)
	}
	if q, ok := p.questions[wi.ID]; ok {
		out = append(out, CaseGate{Kind: "question", ID: q.ChangeSetID, TicketID: &id, Title: "Answer the Engineer's question", Role: runs.RoleEngineer, Stage: "implement", Repo: wi.Repo.Name, CreatedAt: q.CreatedAt})
	}
	for _, d := range p.deps[wi.ID] {
		out = append(out, CaseGate{Kind: "dependencies", ID: d.ID, TicketID: &id, Title: "Approve dependencies: " + d.Command, Role: d.Role, Stage: "implement", Repo: wi.Repo.Name, CreatedAt: d.CreatedAt})
	}
	return out
}

// reviewGates are the decisions a review of a person's pull request waits for.
func reviewGates(rr qa.ReviewRequest, p pending) []CaseGate {
	var out []CaseGate
	id := rr.ID
	for _, it := range p.posts[rr.ID] {
		out = append(out, CaseGate{Kind: "post", ID: it.ID, ReviewID: &id, Title: "Post QA's review", Role: runs.RoleQA, Stage: "post", Repo: rr.Repo.Name, CreatedAt: it.CreatedAt})
	}
	for _, d := range p.depsByRev[rr.ID] {
		out = append(out, CaseGate{Kind: "dependencies", ID: d.ID, ReviewID: &id, Title: "Approve dependencies: " + d.Command, Role: d.Role, Stage: "review", Repo: rr.Repo.Name, CreatedAt: d.CreatedAt})
	}
	return out
}

// caseGates are the decisions on what the Architect and the Auditor asked for while they worked
// on the case itself: dependencies for a design, or for checking the case's finding again. Their
// runs went on without them, so where the case stands doesn't change: approved, the case's later
// runs in the repository get them.
func caseGates(id uuid.UUID, p pending) []CaseGate {
	var out []CaseGate
	for _, d := range p.depsOfCase[id] {
		stage := "verify"
		if d.DesignID != nil {
			stage = "design"
		}
		out = append(out, CaseGate{Kind: "dependencies", ID: d.ID, Title: "Approve dependencies: " + d.Command, Role: d.Role, Stage: stage, Repo: d.Repo, CreatedAt: d.CreatedAt})
	}
	return out
}

func hasKind(gates []CaseGate, kinds ...string) bool {
	for _, g := range gates {
		for _, k := range kinds {
			if g.Kind == k {
				return true
			}
		}
	}
	return false
}

// awaitsPull says whether a ticket's pushed change still waits for a person to open its pull
// request: the push left that to them, neither a pull request nor a merge came since, and the
// Engineer didn't start on the ticket again.
func awaitsPull(wi engineer.WorkItem, ob *outbox.Item) bool {
	cs, run := wi.ChangeSet, wi.LatestRun
	return ob != nil && ob.Status == enum.OutboxDone && ob.OpenPullURL != "" && ob.FinishedAt != nil &&
		cs != nil && cs.ID == derefID(ob.ChangeSetID) && cs.MergedAt == nil && run != nil && cs.RunID == run.ID &&
		wi.PullRequest == nil && len(wi.PullRequests) == 0
}

// deriveTicket says at which stage a ticket is, its state there, and its status in a few words.
// A change pushed as a branch, without a pull request, waits for its merge into the default
// branch (D111) while awaitsMerge: in a case that is open and whose finding, if it has one, is.
// In a case that ended, and once the finding is gone or dismissed, the push is its end, as it
// was before Zunft looked for merges.
func deriveTicket(wi engineer.WorkItem, ob *outbox.Item, gates []CaseGate, awaitsMerge bool) (stage, state, status string) {
	run, cs, pr := wi.LatestRun, wi.ChangeSet, wi.PullRequest
	prOpen := pr != nil && pr.State == enum.PullOpen
	switch {
	case hasKind(gates, "question"):
		return "implement", you, "The Engineer asks you something"
	case hasKind(gates, "dependencies"):
		return "implement", you, "Dependencies wait for approval"
	case hasKind(gates, "fix"):
		return "ship", you, "A fix for failing checks waits for your ack"
	case hasKind(gates, "ack"):
		return "ship", you, "The change waits for your ack"
	case hasKind(gates, "pull"):
		return "ship", you, "Pushed: open the pull request"
	case run == nil:
		return "implement", waiting, "Not started"
	case run.Status == enum.RunQueued:
		return "implement", waiting, "Waits for a model slot"
	case run.Status == enum.RunRunning && prOpen:
		return "ship", active, "The Engineer fixes failing checks"
	case run.Status == enum.RunRunning:
		return "implement", active, "The Engineer is at work"
	}
	if cs == nil || cs.RunID != run.ID {
		// A run on top of a pushed change that was stopped, by a person or by Zunft because the
		// checks it was to fix don't fail any more (D127), leaves the change as it is on GitHub:
		// its pull request says where the task stands.
		if prOpen && run.Status == enum.RunCancelled {
			return shipState(pr)
		}
		switch run.Status {
		case enum.RunCancelled:
			return "implement", failed, "Stopped"
		case enum.RunTimedOut:
			return "implement", failed, "The run took too long"
		}
		if prOpen {
			return shipState(pr)
		}
		return "implement", failed, "The run ended without a result"
	}
	switch cs.Status {
	case enum.ChangeSetPending, enum.ChangeSetChecking:
		return "implement", active, "Zunft checks the change"
	case enum.ChangeSetReviewing:
		if cs.QA == nil {
			// QA starts on a case's changes together, once all of them are there (D113).
			return "review", waiting, "QA waits for the case's other tasks"
		}
		if cs.QA.RunStatus == enum.RunQueued {
			return "review", waiting, "QA waits for a model slot"
		}
		return "review", active, "QA reviews the change"
	case enum.ChangeSetRevised:
		return "implement", active, "The Engineer revises it after QA's review"
	case enum.ChangeSetQuestion:
		return "implement", you, "The Engineer asks you something"
	case enum.ChangeSetPaused:
		return "implement", you, "Dependencies wait for a decision"
	case enum.ChangeSetContinued:
		return "implement", active, "Goes on in a new run"
	case enum.ChangeSetEmpty:
		return done, done, "No change needed"
	case enum.ChangeSetRejected:
		return "implement", failed, "The change failed Zunft's checks"
	case enum.ChangeSetMissing:
		return "implement", failed, "The change wasn't uploaded"
	}
	// ready: the change is checked; the outbox and GitHub take it from here.
	if ob == nil {
		return "ship", active, "Proposing the push"
	}
	switch ob.Status {
	case enum.OutboxAcked, enum.OutboxRunning:
		return "ship", active, "Pushing"
	case enum.OutboxFailed:
		return "ship", failed, "The push failed"
	case enum.OutboxRejected:
		return done, done, "The push was rejected"
	case enum.OutboxSuperseded:
		return "implement", active, "A newer change replaces it"
	}
	if pr == nil && len(wi.PullRequests) == 0 {
		switch {
		case cs.MergedAt != nil:
			return done, done, "Merged into " + wi.Repo.DefaultBranch
		case awaitsMerge:
			return "ship", ci, "Pushed, waits for a merge into " + wi.Repo.DefaultBranch
		}
		return done, done, "Pushed"
	}
	return shipTicket(wi)
}

// shipTicket is where a ticket's pushed change stands on GitHub. A ticket from before a task
// changed one repository only (D112) can have pull requests in several: it stands where the
// first one that isn't done stands.
func shipTicket(wi engineer.WorkItem) (string, string, string) {
	if len(wi.PullRequests) <= 1 {
		if wi.PullRequest != nil {
			return shipState(wi.PullRequest)
		}
		if len(wi.PullRequests) == 1 {
			return shipState(&wi.PullRequests[0])
		}
		return done, done, "Pushed"
	}
	merged := 0
	for i := range wi.PullRequests {
		p := &wi.PullRequests[i]
		stage, state, status := shipState(p)
		if state != done {
			return stage, state, fmt.Sprintf("%s in %s", status, repoOf(p))
		}
		if p.State == enum.PullMerged {
			merged++
		}
	}
	if merged == len(wi.PullRequests) {
		return done, done, fmt.Sprintf("All %d pull requests merged", merged)
	}
	return done, done, fmt.Sprintf("%d of %d pull requests merged, the others closed", merged, len(wi.PullRequests))
}

// shipState is where a pushed change stands on GitHub.
func shipState(pr *runs.PullRequest) (string, string, string) {
	switch pr.State {
	case enum.PullMerged:
		return done, done, fmt.Sprintf("#%d merged", pr.Number)
	case enum.PullClosed:
		return done, done, fmt.Sprintf("#%d closed without merging", pr.Number)
	}
	switch {
	// What CI said about an earlier commit says nothing about the head, whose own checks Zunft
	// hasn't seen done yet (D126).
	case pr.Checks == nil || pr.Checks.HeadSHA != pr.HeadSHA:
		return "ship", ci, fmt.Sprintf("#%d waits for CI", pr.Number)
	case pr.Checks.Status == enum.CheckFailed:
		return "ship", failed, fmt.Sprintf("Checks failed on #%d", pr.Number)
	// Nothing failed, and commit statuses haven't reported: the task says which, since one may
	// wait for a review and not for CI (D127).
	case pr.Checks.Status == enum.CheckPending:
		return "ship", ci, fmt.Sprintf("#%d waits for %s", pr.Number, named(pr.Checks.Pending))
	}
	return "ship", ci, fmt.Sprintf("#%d waits for a merge", pr.Number)
}

// named lists up to two checks by name, and counts the rest.
func named(checks []string) string {
	switch n := len(checks); {
	case n == 0:
		return "CI"
	case n <= 2:
		return strings.Join(checks, " and ")
	default:
		return fmt.Sprintf("%s, %s and %d more checks", checks[0], checks[1], n-2)
	}
}

// deriveReview says where a review of a person's pull request stands.
func deriveReview(rr qa.ReviewRequest, ob *outbox.Item, gates []CaseGate) (stage, state, status string) {
	run := rr.LatestRun
	splitRunning := rr.Split != nil && rr.Split.Status == enum.SplitRunning
	switch {
	case hasKind(gates, "post"):
		return "post", you, "QA's review waits to be posted"
	case hasKind(gates, "dependencies"):
		return "review", you, "Dependencies wait for approval"
	case splitRunning:
		return "review", active, "QA reviews it in parts"
	case run != nil && run.Status == enum.RunRunning:
		return "review", active, "QA is at work"
	case run != nil && run.Status == enum.RunQueued:
		return "review", waiting, "Waits for a model slot"
	case rr.Review == nil && run == nil:
		return "review", waiting, "Being planned"
	case rr.Review == nil:
		return "review", failed, "The review failed"
	}
	if ob == nil {
		return done, done, "Reviewed"
	}
	switch ob.Status {
	case enum.OutboxDone:
		return done, done, "Posted"
	case enum.OutboxRejected:
		return done, done, "Not posted"
	case enum.OutboxWithdrawn:
		return done, done, "Not posted"
	case enum.OutboxFailed:
		return "post", failed, "Posting failed"
	case enum.OutboxAcked, enum.OutboxRunning:
		return "post", active, "Posting"
	}
	return "post", you, "QA's review waits to be posted"
}

// stageDef is a stage a case of its kind has.
type stageDef struct{ name, label, role string }

var (
	designStage  = stageDef{"design", "Design", runs.RoleArchitect}
	verifyStage  = stageDef{"verify", "Verify", runs.RoleAuditor}
	ticketStages = []stageDef{{"implement", "Implement", runs.RoleEngineer}, {"review", "Review", runs.RoleQA}, {"ship", "Ship", "github"}}
	reviewStages = []stageDef{{"review", "Review", runs.RoleQA}, {"post", "Post", "github"}}
	order        = map[string]int{"audit": 0, "design": 1, "implement": 2, "review": 3, "ship": 4, "post": 4, "verify": 5, done: 9}
)

// deriveCase works out the case's stages, column, state and summary from its tickets and reviews.
func (c *Case) deriveCase() {
	type item struct{ stage, state, status string }
	var items []item
	for _, t := range c.Tickets {
		items = append(items, item{t.Stage, t.State, t.Status})
	}
	for _, r := range c.Reviews {
		items = append(items, item{r.Stage, r.State, r.Status})
	}
	if d := c.Design; d != nil && (d.Stage != done || len(c.Tickets) == 0) {
		items = append([]item{{d.Stage, d.State, d.Note}}, items...)
	}
	defs := ticketStages
	if c.Kind == enum.CaseKindReview {
		defs = reviewStages
	}
	if c.Design != nil {
		defs = append([]stageDef{designStage}, defs...)
	}
	// A finding's case ends once the Auditor no longer sees the finding (D104): checked when
	// everything else in it is done.
	if c.verifying {
		defs = append(append([]stageDef{}, defs...), verifyStage)
		allDone := len(items) > 0 && !slices.ContainsFunc(items, func(it item) bool { return it.stage != done })
		switch open := c.Finding.Status == enum.FindingNew || c.Finding.Status == enum.FindingAcknowledged; {
		case !open && len(items) > 0:
			items = append(items, item{done, done, "The finding is " + string(c.Finding.Status)})
		case open && allDone:
			stage, state, status := c.verify()
			items = append(items, item{stage, state, status})
		}
	}
	if c.Kind == enum.CaseKindFinding && c.Finding != nil {
		c.Stages = append(c.Stages, CaseStage{Name: "audit", Label: "Audit", Role: runs.RoleAuditor, State: done, Note: c.Finding.Severity + " finding"})
	}
	for _, d := range defs {
		st := CaseStage{Name: d.name, Label: d.label, Role: d.role, State: waiting}
		counts := map[string]int{}
		past := 0
		for _, it := range items {
			switch {
			case it.stage == done || order[it.stage] > order[d.name]:
				past++
			case it.stage == d.name:
				counts[it.state]++
			}
		}
		for _, s := range []string{you, failed, active, ci, waiting} {
			if counts[s] > 0 {
				st.State = s
				break
			}
		}
		if len(items) > 0 && past == len(items) {
			st.State = done
		}
		if len(items) > 1 {
			st.Note = fmt.Sprintf("%d of %d done", past, len(items))
		}
		c.Stages = append(c.Stages, st)
	}

	c.Column = done
	for _, it := range items {
		col := it.stage
		if col == "post" {
			col = "review"
		}
		if col != done && (c.Column == done || order[col] < order[c.Column]) {
			c.Column = col
		}
	}
	c.State = done
	for _, s := range []string{you, failed, active, ci, waiting} {
		if slices.ContainsFunc(items, func(it item) bool { return it.state == s && it.stage != done }) {
			c.State = s
			break
		}
	}
	if len(items) == 0 {
		c.State, c.Column = waiting, "implement"
	}
	if c.Status == enum.CaseClosed {
		c.State = "closed"
	}
	switch {
	case len(c.Gates) > 0:
		c.Summary = c.Gates[0].Title
		if len(c.Gates) > 1 {
			c.Summary += fmt.Sprintf(", and %d more", len(c.Gates)-1)
		}
	default:
		for _, s := range []string{failed, active, ci, waiting, done} {
			for _, it := range items {
				if it.state == s {
					c.Summary = it.status
					break
				}
			}
			if c.Summary != "" {
				break
			}
		}
	}
	if c.Status == enum.CaseClosed {
		c.Summary = "Closed"
		if c.ClosedBy != "" {
			c.Summary += " by " + c.ClosedBy
		}
	}
}

func derefID(id *uuid.UUID) uuid.UUID {
	if id == nil {
		return uuid.Nil
	}
	return *id
}

// repoOf is a pull request's repository, from its address: …/<owner>/<repo>/pull/<number>.
func repoOf(p *runs.PullRequest) string {
	parts := strings.Split(strings.TrimRight(p.URL, "/"), "/")
	if len(parts) >= 4 && parts[len(parts)-2] == "pull" {
		return parts[len(parts)-3]
	}
	return "another repository"
}

// current picks the design of a case to show: the newest one that isn't through (it waits for an
// engineer, is being drafted, or failed), else the newest.
func current(designs []architect.Design) *architect.Design {
	for i, d := range designs {
		if d.Status != enum.DesignApproved && d.Status != enum.DesignSkipped {
			return &designs[i]
		}
	}
	if len(designs) > 0 {
		return &designs[0]
	}
	return nil
}

// deriveDesign says where the Architect's design stands (D103).
func deriveDesign(d architect.Design) (stage, state, status string) {
	run := d.LatestRun
	switch d.Status {
	case enum.DesignApproved:
		return done, done, "Design approved"
	case enum.DesignSkipped:
		return done, done, "No design: the Architect's runs ended without one"
	case enum.DesignProposed:
		return "design", you, "The design has a quote Zunft didn't find; it waits for your approval"
	case enum.DesignFailed:
		return "design", failed, "The Architect's run ended without a design"
	}
	switch {
	case run != nil && run.Status == enum.RunQueued:
		return "design", waiting, "The Architect waits for a model slot"
	case run != nil && run.Status == enum.RunRunning:
		return "design", active, "The Architect is at work"
	}
	return "design", active, "Zunft checks the design's evidence"
}

// designAt is when the design began to wait: its newest version.
func designAt(d architect.Design) time.Time {
	if len(d.Versions) > 0 {
		return d.Versions[0].CreatedAt
	}
	return d.CreatedAt
}

// verify says where checking the finding again stands, once everything else in its case is
// done (D104). A check from before the case's latest work doesn't count: Settle starts a new one.
func (c *Case) verify() (stage, state, status string) {
	chk := c.Check
	if chk == nil || chk.CreatedAt.Before(c.lastWork) {
		c.needsCheck = c.Status == enum.CaseOpen
		return "verify", waiting, "The Auditor checks the finding again"
	}
	switch chk.Status {
	case enum.FindingCheckChecking:
		if chk.Run != nil && chk.Run.Status == enum.RunQueued {
			return "verify", waiting, "The Auditor waits for a model slot"
		}
		return "verify", active, "The Auditor checks the finding again"
	case enum.FindingCheckHolds:
		at := chk.CreatedAt
		if chk.FinishedAt != nil {
			at = *chk.FinishedAt
		}
		c.Gates = append(c.Gates, CaseGate{Kind: "holds", ID: chk.ID, Title: "The finding still holds", Role: runs.RoleAuditor, Stage: "verify", Repo: c.Finding.Repo, CreatedAt: at})
		return "verify", you, "The finding still holds"
	case enum.FindingCheckFailed:
		return "verify", failed, "Checking the finding failed"
	}
	return done, done, "The finding is gone"
}
