package cases

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"zunft/internal/architect"
	"zunft/internal/enum"
	"zunft/internal/outbox"
	"zunft/internal/pipeline"
	"zunft/internal/runs"
)

// CaseEvent is something that happened in a case, for its timeline.
type CaseEvent struct {
	At     time.Time  `json:"at"`
	Role   string     `json:"role" doc:"Whose it is: an agent's role, person, github or zunft"`
	Who    string     `json:"who"`
	Text   string     `json:"text"`
	Detail string     `json:"detail"`
	RunID  *uuid.UUID `json:"runId,omitempty"`
}

// CaseDetail is a case with its timeline, newest first.
type CaseDetail struct {
	Case
	Timeline []CaseEvent `json:"timeline"`
}

var qaVerdicts = map[string]string{
	"approve":         "approved the change for the ack",
	"comment":         "commented on the change",
	"request_changes": "asked the Engineer for changes",
}

// Detail returns a case with what happened in it.
func (s *Service) Detail(ctx context.Context, id uuid.UUID) (CaseDetail, error) {
	c, err := s.Get(ctx, id)
	if err != nil {
		return CaseDetail{}, err
	}
	d := CaseDetail{Case: c, Timeline: []CaseEvent{}}
	add := func(e CaseEvent) { d.Timeline = append(d.Timeline, e) }

	opener, role := c.CreatedBy, "person"
	if opener == "" {
		opener, role = "Zunft", "zunft"
	}
	add(CaseEvent{At: c.CreatedAt, Role: role, Who: opener, Text: "opened the case"})
	if f := c.Finding; f != nil {
		add(CaseEvent{At: f.FirstSeen, Role: runs.RoleAuditor, Who: "Auditor", Text: "found: " + f.Title, Detail: f.Repo + " · " + f.Severity})
	}
	// The runs of the stages that have no task or review to list them under.
	of := map[pipeline.Stage][]StageRun{}
	if f := c.Finding; f != nil && f.RunID != nil {
		// The run may be gone with its repository; the finding is shown without it then.
		if r, err := s.runs.Run(ctx, *f.RunID); err == nil {
			of[pipeline.StageAudit] = []StageRun{{Run: r, What: "audited " + f.Repo}}
		}
	}
	for _, dsg := range c.designs {
		rs, err := s.designEvents(ctx, add, dsg)
		if err != nil {
			return CaseDetail{}, err
		}
		// A case with a follow-up has more than one plan (D112): say whose run it is.
		what := ""
		if len(c.designs) > 1 {
			what = "planned: " + dsg.Title
		}
		for _, r := range rs {
			of[pipeline.StageDesign] = append(of[pipeline.StageDesign], StageRun{Run: r, What: what})
		}
	}
	if c.verifying {
		rs, err := s.checkEvents(ctx, add, c)
		if err != nil {
			return CaseDetail{}, err
		}
		for _, r := range rs {
			of[pipeline.StageVerify] = append(of[pipeline.StageVerify], StageRun{Run: r, What: "checked the finding again"})
		}
	}
	for i, st := range d.Stages {
		rs := of[st.Name]
		slices.SortStableFunc(rs, func(a, b StageRun) int { return b.CreatedAt.Compare(a.CreatedAt) })
		d.Stages[i].Runs = rs
	}
	for i, t := range c.Tickets {
		rs, err := s.engineer.WorkItemRuns(ctx, t.ID)
		if err != nil {
			return d, err
		}
		d.Tickets[i].Runs = rs
		for _, r := range rs {
			runEvents(add, r, t.Repo.Name)
			// QA's verdict on the change before the ack (D102).
			if r.ChangeSetID != nil {
				if rv, err := s.qa.ReviewForRun(ctx, r.ID); err == nil && rv != nil {
					id := r.ID
					add(CaseEvent{At: rv.CreatedAt, Role: runs.RoleQA, Who: "QA", Text: qaVerdicts[rv.Verdict], Detail: clip(rv.Summary, 200), RunID: &id})
				}
			}
		}
		if cs := t.ChangeSet; cs != nil {
			if cs.Question != "" {
				add(CaseEvent{At: cs.CreatedAt, Role: runs.RoleEngineer, Who: "Engineer", Text: "asked: " + clip(cs.Question, 200), Detail: t.Repo.Name, RunID: &cs.RunID})
			}
			if cs.AnsweredAt != nil {
				who := "An engineer"
				if full, err := s.engineer.ChangeSet(ctx, cs.ID); err == nil && full.AnsweredBy != "" {
					who = full.AnsweredBy
				}
				add(CaseEvent{At: *cs.AnsweredAt, Role: "person", Who: who, Text: "answered: " + clip(cs.Answer, 200), Detail: t.Repo.Name})
			}
		}
		// What people asked for after the Engineer started (D136).
		for _, in := range t.Inputs {
			text, runID := "sent the task back to the Engineer", in.RunID
			if in.RejectedPush {
				text = "sent the rejected change back to the Engineer"
			}
			add(CaseEvent{At: in.CreatedAt, Role: "person", Who: cmp.Or(in.By, "Someone"), Text: text, Detail: clip(in.Text, 200), RunID: &runID})
		}
		outboxEvents(add, t.Outbox, "the push to "+t.Repo.Name)
		// A branch pushed without a pull request: when it was seen merged, or said to be (D111).
		if cs := t.ChangeSet; cs != nil && cs.MergedAt != nil {
			add(CaseEvent{At: *cs.MergedAt, Role: "zunft", Who: "Zunft", Text: "saw the change on " + t.Repo.DefaultBranch, Detail: cs.Branch + " is merged"})
		}
		if pr := t.PullRequest; pr != nil {
			switch pr.State {
			case enum.PullMerged:
				add(CaseEvent{At: pr.UpdatedAt, Role: "github", Who: "GitHub", Text: fmt.Sprintf("#%d was merged", pr.Number), Detail: t.Repo.Name})
			case enum.PullClosed:
				add(CaseEvent{At: pr.UpdatedAt, Role: "github", Who: "GitHub", Text: fmt.Sprintf("#%d was closed without merging", pr.Number), Detail: t.Repo.Name})
			}
		}
	}
	for i, v := range c.Reviews {
		rs, err := s.qa.ReviewRequestRuns(ctx, v.ID)
		if err != nil {
			return d, err
		}
		d.Reviews[i].Runs = rs
		for _, r := range rs {
			runEvents(add, r, v.Repo.Name)
		}
		outboxEvents(add, v.Outbox, "QA's review")
	}
	if c.EndedAt != nil {
		switch c.Status {
		case enum.CaseClosed:
			text := "closed the case"
			if c.CloseReason != "" {
				text += ": " + c.CloseReason
			}
			add(CaseEvent{At: *c.EndedAt, Role: "person", Who: cmp.Or(c.ClosedBy, "Someone"), Text: text})
		case enum.CaseDone:
			add(CaseEvent{At: *c.EndedAt, Role: "zunft", Who: "Zunft", Text: "marked the case done: everything in it shipped or was decided"})
		}
	}
	slices.SortStableFunc(d.Timeline, func(a, b CaseEvent) int { return b.At.Compare(a.At) })
	return d, nil
}

func runEvents(add func(CaseEvent), r runs.Run, repo string) {
	who := runs.RoleName(r.Role)
	id := r.ID
	if r.PartID != nil {
		repo += " · a part of the split review"
	}
	if r.StartedAt != nil {
		add(CaseEvent{At: *r.StartedAt, Role: r.Role, Who: who, Text: "started work", Detail: repo, RunID: &id})
	}
	if r.FinishedAt == nil {
		return
	}
	text := map[enum.RunStatus]string{
		enum.RunSucceeded: "finished", enum.RunFailed: "failed", enum.RunCancelled: "was stopped", enum.RunTimedOut: "ran out of time",
	}[r.Status]
	detail := repo
	if r.Status == enum.RunFailed && r.Error != "" {
		detail += " · " + clip(r.Error, 160)
	}
	add(CaseEvent{At: *r.FinishedAt, Role: r.Role, Who: who, Text: cmp.Or(text, string(r.Status)), Detail: detail, RunID: &id})
}

func outboxEvents(add func(CaseEvent), ob *outbox.Item, what string) {
	if ob == nil {
		return
	}
	if ob.DecidedAt != nil {
		switch {
		case ob.WithoutAck:
			// One of the few pushes Zunft makes onto a pull request on its own (D140), or a
			// review of new commits that replaces the one an engineer acked (D146).
			why := "A rebase of the pull request's branch, which only Zunft pushed to."
			switch {
			case ob.Kind == enum.OutboxPostReview:
				why = "A review of new commits: it replaces the review an engineer acked for this pull request."
			case ob.ChecksFix != nil:
				why = "A fix for the pull request's failing checks."
			}
			add(CaseEvent{At: *ob.DecidedAt, Role: "zunft", Who: "Zunft", Text: "let " + what + " go without an ack", Detail: why})
		case ob.Status == enum.OutboxRejected:
			add(CaseEvent{At: *ob.DecidedAt, Role: "person", Who: cmp.Or(ob.DecidedBy, "Someone"), Text: "rejected " + what, Detail: ob.Reason})
		default:
			add(CaseEvent{At: *ob.DecidedAt, Role: "person", Who: cmp.Or(ob.DecidedBy, "Someone"), Text: "acked " + what})
		}
	}
	if ob.FinishedAt != nil && ob.Status == enum.OutboxDone {
		add(CaseEvent{At: *ob.FinishedAt, Role: "zunft", Who: "Zunft", Text: "carried out " + what, Detail: ob.Result})
	}
	if ob.FinishedAt != nil && ob.Status == enum.OutboxFailed {
		// Why, in the push's own words: a branch someone else pushed to, for one (D137).
		add(CaseEvent{At: *ob.FinishedAt, Role: "zunft", Who: "Zunft", Text: "couldn't carry out " + what, Detail: clip(ob.Error, 300)})
	}
	if ob.FinishedAt != nil && ob.Status == enum.OutboxWithdrawn {
		// A review of a pull request that ended (D131), a push whose task went back to the
		// Engineer with a person's input (D136), or one whose branch someone else pushed to
		// while it waited (D139).
		text := "didn't post " + what
		if ob.Kind == enum.OutboxPushChangeSet {
			text = "took back " + what
		}
		add(CaseEvent{At: *ob.FinishedAt, Role: "zunft", Who: "Zunft", Text: text, Detail: ob.Reason})
	}
}

func clip(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// designEvents are what happened to one of the case's designs (D103). It returns the Architect's
// runs on it, newest first.
func (s *Service) designEvents(ctx context.Context, add func(CaseEvent), d architect.Design) ([]runs.Run, error) {
	rs, err := s.architect.DesignRuns(ctx, d.ID)
	if err != nil {
		return nil, err
	}
	for _, r := range rs {
		runEvents(add, r, d.Repo.Name)
	}
	plural := func(n int, one, many string) string {
		if n == 1 {
			return "1 " + one
		}
		return fmt.Sprintf("%d %s", n, many)
	}
	for _, v := range d.Versions {
		id := v.RunID
		add(CaseEvent{At: v.CreatedAt, Role: runs.RoleArchitect, Who: "Architect", Text: fmt.Sprintf("proposed %s and %s",
			plural(len(v.Options), "option", "options"), plural(len(v.Tickets), "task", "tasks")), Detail: clip(v.Summary, 200), RunID: &id})
		if v.FeedbackAt != nil {
			add(CaseEvent{At: *v.FeedbackAt, Role: "person", Who: cmp.Or(v.FeedbackBy, "An engineer"), Text: "asked the Architect to change: " + clip(v.Feedback, 200)})
		}
	}
	if d.DecidedAt != nil && d.Chosen != nil && len(d.Versions) > 0 && *d.Chosen < len(d.Versions[0].Options) {
		v := d.Versions[0]
		started, detail := plural(len(v.Tickets), "task", "tasks"), "Option: "+v.Options[*d.Chosen].Title
		if d.DecidedBy == "" {
			// Nobody had to approve it: every quote it rests on was found (D112).
			add(CaseEvent{At: *d.DecidedAt, Role: "zunft", Who: "Zunft",
				Text: fmt.Sprintf("found every quote of the design in the code; %s started", started), Detail: detail})
		} else {
			add(CaseEvent{At: *d.DecidedAt, Role: "person", Who: d.DecidedBy,
				Text: fmt.Sprintf("approved the design; %s started", started), Detail: detail})
		}
	}
	if d.Status == enum.DesignSkipped && d.LatestRun != nil && d.LatestRun.FinishedAt != nil {
		add(CaseEvent{At: *d.LatestRun.FinishedAt, Role: "zunft", Who: "Zunft",
			Text: "went on without a design: the Architect's runs ended without one, so the Engineer works from the task as written"})
	}
	return rs, nil
}

// checkEvents are the Auditor's checks of the case's finding (D104). It returns their runs.
func (s *Service) checkEvents(ctx context.Context, add func(CaseEvent), c Case) ([]runs.Run, error) {
	checks, err := s.audit.FindingChecks(ctx, c.ID)
	if err != nil {
		return nil, err
	}
	var rs []runs.Run
	for _, chk := range checks {
		if chk.CreatedBy != "" {
			add(CaseEvent{At: chk.CreatedAt, Role: "person", Who: chk.CreatedBy, Text: "asked the Auditor to check the finding again"})
		}
		if chk.Run != nil {
			rs = append(rs, *chk.Run)
			runEvents(add, *chk.Run, c.Finding.Repo)
		}
		if chk.FinishedAt == nil {
			continue
		}
		var runID *uuid.UUID
		if chk.Run != nil {
			id := chk.Run.ID
			runID = &id
		}
		switch chk.Status {
		case enum.FindingCheckResolved:
			add(CaseEvent{At: *chk.FinishedAt, Role: runs.RoleAuditor, Who: "Auditor", Text: "checked the finding again: it's gone", Detail: clip(chk.Reason, 200), RunID: runID})
		case enum.FindingCheckHolds:
			add(CaseEvent{At: *chk.FinishedAt, Role: runs.RoleAuditor, Who: "Auditor", Text: "checked the finding again: it still holds", Detail: clip(chk.Reason, 200), RunID: runID})
		case enum.FindingCheckFailed:
			add(CaseEvent{At: *chk.FinishedAt, Role: runs.RoleAuditor, Who: "Auditor", Text: "couldn't check the finding again", Detail: clip(chk.Reason, 200), RunID: runID})
		}
	}
	return rs, nil
}
