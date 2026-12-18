package engineer

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zunft/internal/core"
	"zunft/internal/db/dbq"
	"zunft/internal/enum"
	"zunft/internal/qa"
	"zunft/internal/runs"
)

// A person's input on a task (D136). Their words send the task back to the Engineer, wherever it
// stands: a run that is working on it is stopped, and a new run goes on from the task's commits
// with the text. The change it hands in takes the same way as any other: Zunft's checks, QA, the
// ack. A reason for rejecting a push that is sent back with it is the same thing.

// Input is one input a person gave on a task.
type Input struct {
	ID uuid.UUID `json:"id"`
	// RunID is the run that works on it: the one it started, or the one that tried again after
	// that failed.
	RunID uuid.UUID `json:"runId" doc:"The run that works on it, or did"`
	Text  string    `json:"text"`
	By    string    `json:"by" doc:"Who gave it; empty when that person is gone"`
	// RejectedPush: it is the reason a person rejected a push of the task's change with, and
	// sent the change back.
	RejectedPush bool      `json:"rejectedPush" doc:"It is the reason a push was rejected with, sent back to the Engineer"`
	CreatedAt    time.Time `json:"createdAt"`
}

func inputFrom(i dbq.WorkItemInput, by string) Input {
	return Input{ID: i.ID, RunID: i.RunID, Text: i.Text, By: by, RejectedPush: i.OutboxItemID != nil, CreatedAt: i.CreatedAt}
}

// Inputs are the inputs people gave on a task, oldest first.
func (s *Service) Inputs(ctx context.Context, workItemID uuid.UUID) ([]Input, error) {
	rows, err := s.q.InputsForWorkItem(ctx, workItemID)
	out := make([]Input, len(rows))
	for i, r := range rows {
		out[i] = inputFrom(r.WorkItemInput, r.ByName)
	}
	return out, err
}

// MaxInput is the longest input a person gives on a task, in characters.
const MaxInput = 4000

// SendBack is what sends a task back to the Engineer.
type SendBack struct {
	WorkItem uuid.UUID
	// Text is what the person asks for.
	Text string
	// Rejected is the push the text rejects, when it is the reason for rejecting one.
	Rejected *uuid.UUID
	// Pushed is the task's change set that is on its branch on the server: the one pushed last,
	// nil when none is. The outbox knows.
	Pushed *uuid.UUID
}

// SendBack starts the Engineer on a task again with a person's input, in the caller's
// transaction, which holds the case's lock. It stops the runs that are at work on the task (the
// Engineer's, and QA's on its changes), cancels what the task's runs asked to fetch that nobody
// decided yet, and the new run goes on from the task's commits:
//
//   - where the change is pushed, from the head of its branch: the pull request's while one is
//     open, else the commit Zunft pushed. Its change goes on top of that commit only.
//   - else from the commits of the task's latest change, which are with Zunft. Where their push
//     was refused because someone else pushed to the branch, they are replayed onto the
//     branch's new head (D137).
//   - else, when no run committed anything yet, from the task's base.
//
// It refuses a task the Engineer never started on, one whose change is merged or whose pull
// request is closed, and one whose latest change Zunft is still checking. What the outbox holds
// for the task is the caller's to take back first.
func (s *Service) SendBack(ctx context.Context, tx pgx.Tx, q *dbq.Queries, by core.User, in SendBack) (runs.Run, error) {
	text := strings.TrimSpace(in.Text)
	if text == "" || utf8.RuneCountInString(text) > MaxInput {
		return runs.Run{}, core.Invalid(fmt.Sprintf("The input must be 1 to %d characters.", MaxInput))
	}
	wi, err := q.GetWorkItem(ctx, in.WorkItem)
	if err != nil {
		return runs.Run{}, core.NotFound(err)
	}
	prior, err := q.RunsForWorkItem(ctx, &wi.ID)
	if err != nil {
		return runs.Run{}, err
	}
	if len(prior) == 0 {
		return runs.Run{}, core.Invalid("The Engineer hasn't started on this task: there is nothing to give input on yet.")
	}
	var latest *dbq.ChangeSet
	if cs, err := q.LatestChangeSetForWorkItem(ctx, wi.ID); err == nil {
		latest = &cs
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return runs.Run{}, err
	}
	if latest != nil && (latest.Status == enum.ChangeSetPending || latest.Status == enum.ChangeSetChecking) {
		return runs.Run{}, core.Invalid("Zunft is checking the change the Engineer just handed in. Give your input in a moment.")
	}
	// A change that is merged, or whose pull request is closed, is over: more is a new task.
	prs, err := q.PullRequestsForWorkItem(ctx, &wi.ID)
	if err != nil {
		return runs.Run{}, err
	}
	var open *dbq.PullRequest
	elsewhere := false
	for i := range prs {
		switch {
		case prs[i].State != enum.PullOpen:
		case prs[i].RepoID == wi.RepoID:
			open = &prs[i]
		default:
			elsewhere = true
		}
	}
	switch {
	case open != nil || len(prs) == 0:
	case elsewhere:
		// From before a task changed one repository only (D112).
		return runs.Run{}, core.Invalid("This task's pull request is in another repository than the task's; the Engineer works only in the task's own.")
	default:
		return runs.Run{}, core.Invalid(fmt.Sprintf("Pull request #%d of this task is %s: what should change now is a new case.", prs[0].Number, prs[0].State))
	}
	var pushed *dbq.ChangeSet
	if in.Pushed != nil {
		cs, err := q.GetChangeSet(ctx, *in.Pushed)
		if err != nil {
			return runs.Run{}, err
		}
		pushed = &cs
	}
	if pushed != nil && pushed.MergedAt != nil {
		return runs.Run{}, core.Invalid("This task's change is merged: what should change now is a new case.")
	}

	// The runs at work on the task end here: the input replaces what they were doing.
	active, err := q.ActiveRunsOnWorkItem(ctx, wi.ID)
	if err != nil {
		return runs.Run{}, err
	}
	why := fmt.Sprintf("Stopped: %s gave input on the task.", by.DisplayName)
	for _, r := range active {
		if _, err := s.runs.Stop(ctx, tx, core.UserActor(by), r.ID, why); err != nil {
			return runs.Run{}, err
		}
	}
	// What those runs, or earlier ones, asked to fetch and nobody decided yet ends with them: the
	// task doesn't wait for a decision on dependencies of work it no longer does. The run that
	// goes on asks for what it needs.
	dropped, err := q.CancelDependencyRequestsOfWorkItem(ctx, wi.ID)
	if err != nil {
		return runs.Run{}, err
	}
	// The change it replaces goes no further: a later run takes the task on. One that is pushed
	// stays what it is, the change on the branch.
	if latest != nil && (pushed == nil || pushed.ID != latest.ID) {
		switch latest.Status {
		case enum.ChangeSetReviewing, enum.ChangeSetReady, enum.ChangeSetPaused, enum.ChangeSetQuestion:
			if _, err := moveChangeSet(ctx, q, latest.ID, latest.Status, enum.ChangeSetContinued); err != nil {
				return runs.Run{}, err
			}
		}
	}

	// Where the new run starts.
	var commits *dbq.ChangeSet
	if cs, err := q.LatestChangeSetWithCommits(ctx, wi.ID); err == nil {
		commits = &cs
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return runs.Run{}, err
	}
	onBranch := commits == nil || (pushed != nil && pushed.ID == commits.ID) // nothing newer than what is pushed
	var continues *uuid.UUID
	head := ""
	switch {
	case open != nil && onBranch:
		head = open.HeadSha
	case pushed != nil && onBranch:
		head = pushed.HeadSha
	case commits != nil:
		continues = &commits.RunID
		// Their push was refused because someone else pushed to the branch since (D137): the run
		// starts on what is on the branch now, with these commits replayed onto it. A rebase
		// of the branch can't be replayed, so the run starts on the branch's head without it.
		moved, err := s.refusedAt(ctx, q, commits.ID)
		if err != nil {
			return runs.Run{}, err
		}
		if moved != "" {
			head = moved
			if from, _, err := s.pushedFrom(ctx, commits.RunID); err != nil {
				return runs.Run{}, err
			} else if from != commits.BaseSha {
				continues = nil
			}
		}
	}
	next, err := s.queueEngineer(ctx, tx, q, &by.ID, core.UserActor(by), wi, enum.RunInput, continues)
	if err != nil {
		return runs.Run{}, err
	}
	if _, err := q.InsertWorkItemInput(ctx, dbq.InsertWorkItemInputParams{
		WorkItemID: wi.ID, RunID: next.ID, Text: text, CreatedBy: &by.ID, OutboxItemID: in.Rejected, HeadSha: head,
	}); err != nil {
		return runs.Run{}, err
	}
	if _, err := q.ReopenCase(ctx, wi.CaseID); err != nil {
		return runs.Run{}, err
	}
	data := map[string]any{"text": text, "run": next.ID.String(), "stopped": len(active), "dependencyRequestsCancelled": len(dropped)}
	if in.Rejected != nil {
		data["rejectedPush"] = in.Rejected.String()
	}
	return next, core.WriteAudit(ctx, q, core.UserActor(by), "work_item.input", wi.ID.String(), data)
}

// OpenQuestion is the change set that asks a question on a task nobody answered yet, nil when it
// asks none: an input on such a task is the answer.
func (s *Service) OpenQuestion(ctx context.Context, workItemID uuid.UUID) (*uuid.UUID, error) {
	cs, err := s.q.LatestChangeSetForWorkItem(ctx, workItemID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil || cs.Status != enum.ChangeSetQuestion {
		return nil, err
	}
	latest, err := s.q.LatestRunForWorkItem(ctx, &workItemID)
	if err != nil || latest.ID != cs.RunID {
		return nil, err
	}
	return &cs.ID, nil
}

// repeat starts the Engineer again on what the task's last run was started for, when that run
// ended and handed nothing in and it was on a person's input (D136) or was to put a change on
// top of what someone else pushed (D137). false: it was neither, or it handed in a change.
func (s *Service) repeat(ctx context.Context, tx pgx.Tx, q *dbq.Queries, by *uuid.UUID, actor core.Actor, wi dbq.WorkItem, last dbq.Run) (runs.Run, bool, error) {
	if next, ok, err := s.repeatInput(ctx, tx, q, by, actor, wi, last); err != nil || ok {
		return next, ok, err
	}
	return s.repeatMoved(ctx, tx, q, by, actor, wi, last)
}

// repeatInput starts the Engineer again on the input a run worked on, when that run ended and
// handed nothing in: for the same reason, from the same commits, and the input is the new
// run's. false: the run wasn't on an input, or it handed in a change.
func (s *Service) repeatInput(ctx context.Context, tx pgx.Tx, q *dbq.Queries, by *uuid.UUID, actor core.Actor, wi dbq.WorkItem, last dbq.Run) (runs.Run, bool, error) {
	if last.Reason != enum.RunInput {
		return runs.Run{}, false, nil
	}
	if _, err := q.ChangeSetForRun(ctx, last.ID); err == nil {
		return runs.Run{}, false, nil
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return runs.Run{}, false, err
	}
	if _, err := q.InputForRun(ctx, last.ID); errors.Is(err, pgx.ErrNoRows) {
		return runs.Run{}, false, nil
	} else if err != nil {
		return runs.Run{}, false, err
	}
	next, err := s.queueEngineer(ctx, tx, q, by, actor, wi, enum.RunInput, last.ContinuesRunID)
	if err != nil {
		return runs.Run{}, false, err
	}
	_, err = q.MoveInputToRun(ctx, dbq.MoveInputToRunParams{FromRun: last.ID, ToRun: next.ID})
	return next, true, err
}

// PushedFrom is the commit on a task's pushed branch that the change of a run goes on top of,
// and the only one it may be pushed onto; empty for a change that is the branch's first. It is
// what started the run, or the run it continues: failed checks at a commit (D97), a branch at
// the head that conflicted (D133), a person's input on a pushed change (D136), or the head of a
// branch that someone else pushed to, which the change was put on top of (D137).
func (s *Service) PushedFrom(ctx context.Context, runID uuid.UUID) (string, error) {
	sha, _, err := s.pushedFrom(ctx, runID)
	return sha, err
}

// pushedFrom is PushedFrom with what set the commit: the reason of the run that started on it.
func (s *Service) pushedFrom(ctx context.Context, runID uuid.UUID) (string, enum.RunReason, error) {
	o, err := s.origin(ctx, runID)
	return o.head, o.reason, err
}

// origin is what a run's change goes on top of on a pushed branch, and what set that: the run
// that started on it, which the run may continue (after QA asked for changes, or an answer).
type origin struct {
	head   string
	reason enum.RunReason
	// The record the run was started for: failed checks (D97), or a branch that can't merge (D133).
	check    *dbq.PullRequestCheck
	conflict *dbq.PullRequestConflict
}

func (s *Service) origin(ctx context.Context, runID uuid.UUID) (origin, error) {
	for seen := 0; seen < 50; seen++ {
		if c, err := s.q.CheckForRun(ctx, &runID); err == nil {
			return origin{head: c.HeadSha, reason: enum.RunChecks, check: &c}, nil
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return origin{}, err
		}
		if c, err := s.q.ConflictForRun(ctx, &runID); err == nil {
			return origin{head: c.HeadSha, reason: enum.RunConflict, conflict: &c}, nil
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return origin{}, err
		}
		if in, err := s.q.InputForRun(ctx, runID); err == nil && in.HeadSha != "" {
			return origin{head: in.HeadSha, reason: enum.RunInput}, nil
		} else if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return origin{}, err
		}
		r, err := s.q.GetRun(ctx, runID)
		if err != nil {
			return origin{}, err
		}
		if r.Reason == enum.RunMoved {
			head, err := s.movedTo(ctx, r.ID, r.ContinuesRunID)
			return origin{head: head, reason: enum.RunMoved}, err
		}
		if r.ContinuesRunID == nil {
			return origin{}, nil
		}
		runID = *r.ContinuesRunID
	}
	return origin{}, fmt.Errorf("run %s: its chain of continued runs doesn't end", runID)
}

// ChecksFixed is the record of a pull request's failed checks that the change of a run fixes:
// of the run the failure started, or one that continues it. nil for any other change.
func (s *Service) ChecksFixed(ctx context.Context, runID uuid.UUID) (*dbq.PullRequestCheck, error) {
	o, err := s.origin(ctx, runID)
	return o.check, err
}

// Rebased is the record of a pull request that couldn't merge and whose branch the change of a
// run rebases: of the run the conflict started, or one that continues it. nil for any other.
func (s *Service) Rebased(ctx context.Context, runID uuid.UUID) (*dbq.PullRequestConflict, error) {
	o, err := s.origin(ctx, runID)
	return o.conflict, err
}

// OnlyZunftPushed says whether every commit on a task's pushed branch, which is at head, is
// Zunft's: head is a change Zunft pushed, and so is each commit a change of it went on top of,
// back to the change that made the branch from the task's base. A change put on top of someone
// else's commit (D136, D137) breaks that, and so does a head nobody at Zunft pushed.
func (s *Service) OnlyZunftPushed(ctx context.Context, workItemID uuid.UUID, head string) (bool, error) {
	for seen := 0; seen < 50; seen++ {
		cs, err := s.q.PushedChangeAt(ctx, dbq.PushedChangeAtParams{WorkItemID: workItemID, HeadSha: head})
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		from, _, err := s.pushedFrom(ctx, cs.RunID)
		if err != nil {
			return false, err
		}
		if from == "" {
			return true, nil // the task done from its base: the branch is this change
		}
		head = from
	}
	return false, nil
}

// inputText tells a run what the person asks for, and where the task's commits stand. replayed:
// the commits it goes on from couldn't be pushed, and the runner replays them onto the head of
// the branch, which someone else pushed to (D137).
func (s *Service) inputText(ctx context.Context, run runs.Run, wi dbq.WorkItem, replayed bool) (string, error) {
	inputs, err := s.q.OpenInputsForRun(ctx, run.ID)
	if err != nil {
		return "", err
	}
	if len(inputs) == 0 {
		return "", nil
	}
	mine, mineBy := inputs[len(inputs)-1].WorkItemInput, inputs[len(inputs)-1].ByName
	name := func(by string) string {
		if by == "" {
			return "An engineer"
		}
		return by
	}
	var b strings.Builder
	// Where the branch stands.
	switch {
	case replayed:
		b.WriteString(s.replayedText(ctx, wi, mine.HeadSha))
		b.WriteString(" Finish the replay first, then do what is asked for here.")
		if cs, err := s.q.ChangeSetForRun(ctx, *run.ContinuesRunID); err == nil {
			if sum := strings.TrimSpace(cs.Summary); sum != "" {
				fmt.Fprintf(&b, " Your summary of those commits was:\n\n%s", sum)
			}
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return "", err
		}
	case mine.HeadSha != "":
		where := "is pushed"
		if pr, err := s.q.PullRequestForWorkItem(ctx, &wi.ID); err == nil && pr.State == enum.PullOpen {
			where = fmt.Sprintf("is pushed as pull request #%d", pr.Number)
		} else if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return "", err
		}
		fmt.Fprintf(&b, "Your earlier change for this ticket %s. The branch is checked out at its head, %s: commit on top of it, and change only what is asked for here.", where, short(mine.HeadSha))
	case run.ContinuesRunID != nil:
		cs, err := s.q.ChangeSetForRun(ctx, *run.ContinuesRunID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return "", err
		}
		b.WriteString("Your earlier commits for this ticket are on the branch already; nothing of them is pushed.")
		if err == nil {
			if sum := strings.TrimSpace(cs.Summary); sum != "" {
				fmt.Fprintf(&b, " Your summary of them was:\n\n%s", sum)
			}
			if cs.Question != "" && cs.Answer != "" {
				fmt.Fprintf(&b, "\n\nYou had asked an engineer:\n\n%s\n\nThe answer was:\n\n%s", strings.TrimSpace(cs.Question), strings.TrimSpace(cs.Answer))
			}
			// QA's request for changes that no run answered yet still stands.
			if cs.Status == enum.ChangeSetRevised {
				if rv, err := s.q.ReviewForChangeSet(ctx, &cs.ID); err == nil {
					fmt.Fprintf(&b, "\n\nQA had reviewed that change and asked for changes, which are still to make:\n\n%s", reviewText(qa.ReviewFrom(rv)))
				} else if !errors.Is(err, pgx.ErrNoRows) {
					return "", err
				}
			}
		}
	default:
		b.WriteString("Nothing is committed for this ticket yet: the branch is at the ticket's base.")
	}
	// What is asked for: the inputs no run has answered with a change, oldest first.
	if len(inputs) > 1 {
		b.WriteString("\n\nEarlier input that no change has answered yet (the run on it was stopped or failed):\n")
		for _, i := range inputs[:len(inputs)-1] {
			fmt.Fprintf(&b, "\n%s:\n\n%s\n", name(i.ByName), strings.TrimSpace(i.WorkItemInput.Text))
		}
	}
	if mine.OutboxItemID != nil {
		fmt.Fprintf(&b, "\n\n%s rejected the push of your change and sends it back to you with this reason:\n\n%s", name(mineBy), strings.TrimSpace(mine.Text))
	} else {
		fmt.Fprintf(&b, "\n\n%s sends the ticket back to you with this input:\n\n%s", name(mineBy), strings.TrimSpace(mine.Text))
	}
	b.WriteString("\n\nDo what it asks, on the branch as before. It comes from a person on the team and takes precedence over what you decided earlier; " +
		"where it leaves something open, keep what the ticket asks for. Run the tests, and submit a summary of ")
	switch {
	case replayed:
		b.WriteString("what your commits on top of the branch's head change.")
	case mine.HeadSha != "":
		b.WriteString("what you changed in this run.")
	default:
		b.WriteString("the whole change as it now is, not only of what you did in this run.")
	}
	b.WriteString(" If you can't do what it asks, submit a `question` saying why.")
	return b.String(), nil
}
