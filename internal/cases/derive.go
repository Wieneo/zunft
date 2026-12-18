package cases

import (
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	"zunft/internal/architect"
	"zunft/internal/engineer"
	"zunft/internal/enum"
	"zunft/internal/outbox"
	"zunft/internal/pipeline"
	"zunft/internal/qa"
	"zunft/internal/runs"
)

// What a case's tickets, reviews and design tell about where it stands. Plain rules over what
// Zunft records: no model guesses here. Where a task stands is the pipeline package's to say,
// for the board here and for the code that starts reviews and pushes alike.

// Short names for the states and the stage that the rules below name most.
const (
	done    = pipeline.StateDone
	active  = pipeline.StateActive
	you     = pipeline.StateYou
	failed  = pipeline.StateFailed
	waiting = pipeline.StatePending
	through = pipeline.StageDone
)

// ticketGates are the decisions a ticket waits for. t is what is recorded of it, with the push
// of its latest change (ob) where that still counts.
func ticketGates(wi engineer.WorkItem, t pipeline.Task, ob *outbox.Item, p pending) []CaseGate {
	var out []CaseGate
	id := wi.ID
	// The change is pushed and a person opens its pull request, so that they are its author
	// (D124). Zunft hears of it from GitHub and the task has its pull request then; a branch
	// someone merged without one is done too.
	if t.AwaitsPull() {
		at := ob.CreatedAt
		if ob.FinishedAt != nil {
			at = *ob.FinishedAt
		}
		out = append(out, CaseGate{Kind: "pull", ID: ob.ID, TicketID: &id, Title: "Open the pull request in " + wi.Repo.Name, Role: runs.RoleEngineer, Stage: pipeline.StageShip, Repo: wi.Repo.Name, CreatedAt: at})
	}
	for _, it := range p.pushes[wi.ID] {
		g := CaseGate{Kind: "ack", ID: it.ID, TicketID: &id, Title: "Ack the push to " + wi.Repo.Name, Role: runs.RoleEngineer, Stage: pipeline.StageShip, Repo: wi.Repo.Name, CreatedAt: it.CreatedAt}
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
		out = append(out, CaseGate{Kind: "question", ID: q.ChangeSetID, TicketID: &id, Title: "Answer the Engineer's question", Role: runs.RoleEngineer, Stage: pipeline.StageImplement, Repo: wi.Repo.Name, CreatedAt: q.CreatedAt})
	}
	for _, d := range p.deps[wi.ID] {
		out = append(out, CaseGate{Kind: "dependencies", ID: d.ID, TicketID: &id, Title: "Approve dependencies: " + d.Command, Role: d.Role, Stage: stageOf(d.Role), Repo: wi.Repo.Name, CreatedAt: d.CreatedAt})
	}
	return out
}

// stageOf is the stage of a task at which an agent's run on it works: QA's in Review, the
// Engineer's in Implement.
func stageOf(role string) pipeline.Stage {
	if role == runs.RoleQA {
		return pipeline.StageReview
	}
	return pipeline.StageImplement
}

// reviewGates are the decisions a review of a person's pull request waits for.
func reviewGates(rr qa.ReviewRequest, p pending) []CaseGate {
	var out []CaseGate
	id := rr.ID
	for _, it := range p.posts[rr.ID] {
		out = append(out, CaseGate{Kind: "post", ID: it.ID, ReviewID: &id, Title: "Post QA's review", Role: runs.RoleQA, Stage: pipeline.StagePost, Repo: rr.Repo.Name, CreatedAt: it.CreatedAt})
	}
	for _, d := range p.depsByRev[rr.ID] {
		out = append(out, CaseGate{Kind: "dependencies", ID: d.ID, ReviewID: &id, Title: "Approve dependencies: " + d.Command, Role: d.Role, Stage: pipeline.StageReview, Repo: rr.Repo.Name, CreatedAt: d.CreatedAt})
	}
	return out
}

// caseGates are the decisions on what the Architect and the Auditor asked for while they worked
// on the case itself: dependencies for a design, or for checking the case's finding again. Their
// runs went on without them, so where the case's work stands doesn't change: approved, the case's
// later runs in the repository get them.
func caseGates(id uuid.UUID, p pending) []CaseGate {
	var out []CaseGate
	for _, d := range p.depsOfCase[id] {
		stage := pipeline.StageVerify
		if d.DesignID != nil {
			stage = pipeline.StageDesign
		}
		out = append(out, CaseGate{Kind: "dependencies", ID: d.ID, Title: "Approve dependencies: " + d.Command, Role: d.Role, Stage: stage, Repo: d.Repo, CreatedAt: d.CreatedAt})
	}
	return out
}

func hasKind(gates []CaseGate, kinds ...string) bool {
	for _, g := range gates {
		if slices.Contains(kinds, g.Kind) {
			return true
		}
	}
	return false
}

// deriveReview says where a review of a person's pull request stands.
func deriveReview(rr qa.ReviewRequest, ob *outbox.Item, gates []CaseGate) pipeline.Standing {
	const review, post = pipeline.StageReview, pipeline.StagePost
	run := rr.LatestRun
	splitRunning := rr.Split != nil && rr.Split.Status == enum.SplitRunning
	switch {
	case hasKind(gates, "post"):
		return pipeline.Standing{Stage: post, State: you, Status: "QA's review waits to be posted"}
	case hasKind(gates, "dependencies"):
		return pipeline.Standing{Stage: review, State: you, Status: "Dependencies wait for approval"}
	case splitRunning:
		return pipeline.Standing{Stage: review, State: active, Status: "QA reviews it in parts"}
	case run != nil && run.Status == enum.RunRunning:
		return pipeline.Standing{Stage: review, State: active, Status: "QA is at work"}
	case run != nil && run.Status == enum.RunQueued:
		return pipeline.Standing{Stage: review, State: waiting, Status: "Waits for a model slot"}
	case rr.Review == nil && run == nil:
		return pipeline.Standing{Stage: review, State: waiting, Status: "Being planned"}
	case rr.Review == nil:
		return pipeline.Standing{Stage: review, State: failed, Status: "The review failed"}
	}
	if ob == nil {
		return pipeline.Standing{Stage: through, State: done, Status: "Reviewed"}
	}
	switch ob.Status {
	case enum.OutboxDone:
		return pipeline.Standing{Stage: through, State: done, Status: "Posted"}
	case enum.OutboxRejected, enum.OutboxWithdrawn:
		return pipeline.Standing{Stage: through, State: done, Status: "Not posted"}
	case enum.OutboxFailed:
		return pipeline.Standing{Stage: post, State: failed, Status: "Posting failed"}
	case enum.OutboxAcked, enum.OutboxRunning:
		return pipeline.Standing{Stage: post, State: active, Status: "Posting"}
	}
	return pipeline.Standing{Stage: post, State: you, Status: "QA's review waits to be posted"}
}

// stageDef is a stage a case of its kind has.
type stageDef struct {
	name  pipeline.Stage
	label string
	role  string
}

var (
	designStage  = stageDef{pipeline.StageDesign, "Design", runs.RoleArchitect}
	verifyStage  = stageDef{pipeline.StageVerify, "Verify", runs.RoleAuditor}
	ticketStages = []stageDef{{pipeline.StageImplement, "Implement", runs.RoleEngineer}, {pipeline.StageReview, "Review", runs.RoleQA}, {pipeline.StageShip, "Ship", "github"}}
	reviewStages = []stageDef{{pipeline.StageReview, "Review", runs.RoleQA}, {pipeline.StagePost, "Post", "github"}}
)

// piece is one piece of a case's work with where it stands: a task, a review, the design, or
// the check of the case's finding. It goes through some of the case's stages.
type piece struct {
	pipeline.Standing
	goes []pipeline.Stage
}

func names(defs []stageDef) []pipeline.Stage {
	out := make([]pipeline.Stage, len(defs))
	for i, d := range defs {
		out[i] = d.name
	}
	return out
}

// lane is the lane of the pipeline a stage is shown in: a review that waits to be posted stays in
// Review, since Ship is for what goes to a repository.
func lane(s pipeline.Stage) pipeline.Stage {
	if s == pipeline.StagePost {
		return pipeline.StageReview
	}
	return s
}

// deriveCase works out the case's stages, column, state and summary from its tickets and reviews.
func (c *Case) deriveCase() {
	var pieces []piece
	if d := c.Design; d != nil && (d.Stage != through || len(c.Tickets) == 0) {
		pieces = append(pieces, piece{pipeline.Standing{Stage: d.Stage, State: d.State, Status: d.Note}, []pipeline.Stage{pipeline.StageDesign}})
	}
	for _, t := range c.Tickets {
		pieces = append(pieces, piece{pipeline.Standing{Stage: t.Stage, State: t.State, Status: t.Status}, names(ticketStages)})
	}
	for _, r := range c.Reviews {
		pieces = append(pieces, piece{pipeline.Standing{Stage: r.Stage, State: r.State, Status: r.Status}, names(reviewStages)})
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
		allDone := len(pieces) > 0 && !slices.ContainsFunc(pieces, func(p piece) bool { return p.Stage != through })
		switch open := c.Finding.Status == enum.FindingNew || c.Finding.Status == enum.FindingAcknowledged; {
		case !open && len(pieces) > 0:
			pieces = append(pieces, piece{pipeline.Standing{Stage: through, State: done, Status: "The finding is " + string(c.Finding.Status)}, []pipeline.Stage{pipeline.StageVerify}})
		case open && allDone:
			pieces = append(pieces, piece{c.verify(), []pipeline.Stage{pipeline.StageVerify}})
		}
	}
	if c.Kind == enum.CaseKindFinding && c.Finding != nil {
		c.Stages = append(c.Stages, CaseStage{Name: pipeline.StageAudit, Label: "Audit", Role: runs.RoleAuditor, State: done, Note: c.Finding.Severity + " finding"})
	}
	for _, d := range defs {
		st := CaseStage{Name: d.name, Label: d.label, Role: d.role, State: waiting}
		at := map[pipeline.State]int{}
		// past: the pieces beyond this stage, of all of them; own and ownPast: of those that go
		// through it, which the note counts. The design and the check of the finding are no task.
		past, own, ownPast := 0, 0, 0
		for _, p := range pieces {
			beyond := p.Stage == through || d.name.Before(p.Stage)
			if slices.Contains(p.goes, d.name) {
				own++
				if beyond {
					ownPast++
				}
			}
			switch {
			case beyond:
				past++
			case p.Stage == d.name:
				at[p.State]++
			}
		}
		for _, s := range pipeline.Urgency {
			if at[s] > 0 {
				st.State = s
				break
			}
		}
		if len(pieces) > 0 && past == len(pieces) {
			st.State = done
		}
		if own > 1 {
			st.Note = fmt.Sprintf("%d of %d done", ownPast, own)
		}
		c.Stages = append(c.Stages, st)
	}

	// The column is the case's earliest stage with work left. A case whose work is done and that
	// still waits for a decision stands where the oldest decision is.
	c.Column = through
	for _, p := range pieces {
		if col := lane(p.Stage); col != through && (c.Column == through || col.Before(c.Column)) {
			c.Column = col
		}
	}
	if c.Column == through && len(c.Gates) > 0 {
		c.Column = lane(c.Gates[0].Stage)
	}
	c.State = done
	for _, s := range pipeline.Urgency {
		if slices.ContainsFunc(pieces, func(p piece) bool { return p.State == s && p.Stage != through }) {
			c.State = s
			break
		}
	}
	if len(pieces) == 0 {
		c.State, c.Column = waiting, pipeline.StageImplement
	}
	// A decision that waits is the case waiting for a person, whatever its work does meanwhile.
	if len(c.Gates) > 0 {
		c.State = you
	}
	if c.Status == enum.CaseClosed {
		c.State = pipeline.StateClosed
	}
	switch {
	case len(c.Gates) > 0:
		c.Summary = c.Gates[0].Title
		if len(c.Gates) > 1 {
			c.Summary += fmt.Sprintf(", and %d more", len(c.Gates)-1)
		}
	default:
		for _, s := range []pipeline.State{failed, active, pipeline.StateCI, waiting, done} {
			if i := slices.IndexFunc(pieces, func(p piece) bool { return p.State == s }); i >= 0 {
				c.Summary = pieces[i].Status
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
func deriveDesign(d architect.Design) pipeline.Standing {
	const design = pipeline.StageDesign
	run := d.LatestRun
	switch d.Status {
	case enum.DesignApproved:
		return pipeline.Standing{Stage: through, State: done, Status: "Design approved"}
	case enum.DesignSkipped:
		return pipeline.Standing{Stage: through, State: done, Status: "No design: the Architect's runs ended without one"}
	case enum.DesignProposed:
		return pipeline.Standing{Stage: design, State: you, Status: "The design has a quote Zunft didn't find; it waits for your approval"}
	case enum.DesignFailed:
		return pipeline.Standing{Stage: design, State: failed, Status: "The Architect's run ended without a design"}
	}
	switch {
	case run != nil && run.Status == enum.RunQueued:
		return pipeline.Standing{Stage: design, State: waiting, Status: "The Architect waits for a model slot"}
	case run != nil && run.Status == enum.RunRunning:
		return pipeline.Standing{Stage: design, State: active, Status: "The Architect is at work"}
	}
	return pipeline.Standing{Stage: design, State: active, Status: "Zunft checks the design's evidence"}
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
func (c *Case) verify() pipeline.Standing {
	const verify = pipeline.StageVerify
	chk := c.Check
	if chk == nil || chk.CreatedAt.Before(c.lastWork) {
		c.needsCheck = c.Status == enum.CaseOpen
		return pipeline.Standing{Stage: verify, State: waiting, Status: "The Auditor checks the finding again"}
	}
	switch chk.Status {
	case enum.FindingCheckChecking:
		if chk.Run != nil && chk.Run.Status == enum.RunQueued {
			return pipeline.Standing{Stage: verify, State: waiting, Status: "The Auditor waits for a model slot"}
		}
		return pipeline.Standing{Stage: verify, State: active, Status: "The Auditor checks the finding again"}
	case enum.FindingCheckHolds:
		at := chk.CreatedAt
		if chk.FinishedAt != nil {
			at = *chk.FinishedAt
		}
		c.Gates = append(c.Gates, CaseGate{Kind: "holds", ID: chk.ID, Title: "The finding still holds", Role: runs.RoleAuditor, Stage: verify, Repo: c.Finding.Repo, CreatedAt: at})
		return pipeline.Standing{Stage: verify, State: you, Status: "The finding still holds"}
	case enum.FindingCheckFailed:
		return pipeline.Standing{Stage: verify, State: failed, Status: "Checking the finding failed"}
	}
	return pipeline.Standing{Stage: through, State: done, Status: "The finding is gone"}
}
