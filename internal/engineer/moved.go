package engineer

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zunft/internal/core"
	"zunft/internal/db/dbq"
	"zunft/internal/enum"
	"zunft/internal/runs"
)

// A change that goes on top of a pushed branch is pushed only onto the commit it starts from.
// When someone else pushed to the branch since, the push is refused and says where the branch is
// now (D137). The change isn't lost there: the Engineer puts it on top of what is on the branch.
// The runner replays the commits that couldn't be pushed onto the branch's new head, the
// Engineer resolves what doesn't apply, and the result goes through Zunft's checks, QA and the
// ack like any change, onto that head only.
//
// Zunft doesn't wait for the ack to find the branch moved: it looks at the branches of the pushes
// that wait, and takes back the push of one that moved (D139). What follows is the same.
//
// Zunft starts that run itself for a change a person's input asked for (D136). A fix for failed
// checks is left as it is: once someone else pushed, the failure is theirs (D127). So is a
// rebase of the branch (D133): its commits don't start where the branch was, so they can't be
// replayed onto other commits. Nor can the task done again from its base, which replaces the
// branch and is refused once someone else pushed to it (D138). A person's input on such a task
// starts from the branch's new head too, with the commits replayed where they can be.

// MovedActor is the one who starts the run that puts a change on top of a branch that moved.
var MovedActor = core.Actor{Kind: "system", ID: "branch-moved", Name: "Branch moved"}

// CarryOver starts the Engineer on the task of a change whose push was refused, or taken back
// before its ack, because someone else pushed to its branch, which is at head now: to put the
// change's commits on top of head. Once per such push, and none while another Engineer run of
// the task is queued or running. why says why none started.
func (s *Service) CarryOver(ctx context.Context, changeSetID uuid.UUID, head string) (*runs.Run, string, error) {
	if !s.runs.RoleOn(runs.RoleEngineer) {
		return nil, "The Engineer is switched off.", nil
	}
	var out *runs.Run
	why := ""
	err := dbq.InTx(ctx, s.pool, func(tx pgx.Tx, q *dbq.Queries) error {
		cs, err := q.GetChangeSet(ctx, changeSetID)
		if err != nil {
			return core.NotFound(err)
		}
		wi, err := q.GetWorkItem(ctx, cs.WorkItemID)
		if err != nil {
			return err
		}
		if _, err := q.LockCase(ctx, wi.CaseID); err != nil {
			return err
		}
		if c, err := q.GetCase(ctx, wi.CaseID); err != nil {
			return err
		} else if c.Status == enum.CaseClosed {
			why = "The task's case is closed."
			return nil
		}
		// Someone took the task on meanwhile: a person sent it back, or started it again.
		if cs, err = q.GetChangeSet(ctx, changeSetID); err != nil {
			return err
		}
		if cs.Status != enum.ChangeSetReady {
			why = "The change was taken on by another run meanwhile."
			return nil
		}
		if latest, err := q.RunsForWorkItem(ctx, &wi.ID); err != nil {
			return err
		} else if len(latest) > 0 && (latest[0].Status == enum.RunQueued || latest[0].Status == enum.RunRunning) {
			why = "The Engineer was already working on the task."
			return nil
		}
		from, origin, err := s.pushedFrom(ctx, cs.RunID)
		if err != nil {
			return err
		}
		switch {
		case from != cs.BaseSha:
			// The task done again from its base (D138), or a rebase of the branch (D133).
			why = "The change doesn't start on the branch, so it can't be replayed onto what someone else pushed."
			return nil
		case origin != enum.RunInput && origin != enum.RunMoved:
			why = "Only a change a person's input asked for is put on top of what someone else pushed."
			return nil
		}
		if _, err := moveChangeSet(ctx, q, cs.ID, enum.ChangeSetReady, enum.ChangeSetContinued); err != nil {
			return err
		}
		r, err := s.queueEngineer(ctx, tx, q, nil, MovedActor, wi, enum.RunMoved, &cs.RunID)
		if err != nil {
			return err
		}
		out = &r
		return core.WriteAudit(ctx, q, MovedActor, "work_item.carried_over", wi.ID.String(), map[string]any{
			"run": r.ID.String(), "changeSet": cs.ID.String(), "from": from, "onto": head,
		})
	})
	return out, why, err
}

// refusedAt is where the branch was found when the push of a change set was refused, or taken
// back before its ack, because someone else pushed to it; empty when that didn't happen to its
// push, or it has none.
func (s *Service) refusedAt(ctx context.Context, q *dbq.Queries, changeSetID uuid.UUID) (string, error) {
	ob, err := q.OutboxItemForChangeSet(ctx, &changeSetID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil || ob.Status == enum.OutboxDone {
		return "", err
	}
	return ob.MovedTo, nil
}

// movedTo is the head of the pushed branch that a run started for enum.RunMoved puts the change
// it continues on top of: where the branch was found when that change's push was refused.
func (s *Service) movedTo(ctx context.Context, runID uuid.UUID, continues *uuid.UUID) (string, error) {
	if continues == nil {
		return "", fmt.Errorf("run %s continues no run", runID)
	}
	cs, err := s.q.ChangeSetForRun(ctx, *continues)
	if err != nil {
		return "", err
	}
	head, err := s.refusedAt(ctx, s.q, cs.ID)
	if err == nil && head == "" {
		err = fmt.Errorf("run %s: the push of the change it continues wasn't refused for a branch that moved", runID)
	}
	return head, err
}

// repeatMoved starts the Engineer again on a change that couldn't be pushed onto a branch
// someone else pushed to, when the run that was to put it there ended and handed nothing in:
// for the same reason, from the same commits. false: the run wasn't one of those, or it handed
// in a change.
func (s *Service) repeatMoved(ctx context.Context, tx pgx.Tx, q *dbq.Queries, by *uuid.UUID, actor core.Actor, wi dbq.WorkItem, last dbq.Run) (runs.Run, bool, error) {
	if last.Reason != enum.RunMoved || last.ContinuesRunID == nil {
		return runs.Run{}, false, nil
	}
	if _, err := q.ChangeSetForRun(ctx, last.ID); err == nil {
		return runs.Run{}, false, nil
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return runs.Run{}, false, err
	}
	next, err := s.queueEngineer(ctx, tx, q, by, actor, wi, enum.RunMoved, last.ContinuesRunID)
	return next, err == nil, err
}

// replay sets up a run that goes on from an earlier change's commits: they are put on its
// branch (D99). Where the run starts on another commit than they do, the head of the pushed
// branch that someone else pushed to, the runner replays them onto it (D137). It reports
// whether they are replayed.
func (s *Service) replay(ctx context.Context, run runs.Run, b *runs.Draft) (bool, error) {
	if run.ContinuesRunID == nil {
		return false, nil
	}
	cs, err := s.q.ChangeSetForRun(ctx, *run.ContinuesRunID)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && cs.BundleSize == 0) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	b.Continue = true
	if b.Base == cs.BaseSha {
		return false, nil
	}
	b.Rebase, b.RebaseFrom = cs.HeadSha, cs.BaseSha
	return true, nil
}

// movedText tells a run that puts a change on top of a moved branch what happened and what to do.
func (s *Service) movedText(ctx context.Context, run runs.Run, wi dbq.WorkItem, head string) (string, error) {
	var b strings.Builder
	b.WriteString(s.replayedText(ctx, wi, head))
	if cs, err := s.q.ChangeSetForRun(ctx, *run.ContinuesRunID); err == nil {
		if sum := strings.TrimSpace(cs.Summary); sum != "" {
			fmt.Fprintf(&b, "\n\nYour summary of the change was:\n\n%s", sum)
		}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}
	b.WriteString("\n\nChange nothing else: the change should do on the branch as it is now what it did before. Where what was pushed since already does part of it, leave that part out. " +
		"Run the tests, and submit a summary of what your commits on top of the branch's head change. If nothing is left to change, change nothing and say so. " +
		"If a conflict needs a decision you can't make, resolve what you can and submit a `question` with it; Zunft keeps your commits. Don't push; you can't.")
	return b.String(), nil
}

// replayedText says that the run's earlier commits couldn't be pushed and were replayed onto the
// branch's new head, and how to finish a replay that stopped.
func (s *Service) replayedText(ctx context.Context, wi dbq.WorkItem, head string) string {
	where := "the branch of this ticket"
	if pr, err := s.q.PullRequestForWorkItem(ctx, &wi.ID); err == nil && pr.State == enum.PullOpen {
		where = fmt.Sprintf("the branch of this ticket's pull request #%d", pr.Number)
	}
	return fmt.Sprintf("Your latest commits for this ticket couldn't be pushed: someone else pushed to %s after the commit yours start from. "+
		"Their commits stay. The runner has replayed your commits onto the branch's new head, %s. "+
		"Where one of them didn't apply, the replay stopped: the files stand marked in your working tree, with both sides to see. "+
		"Resolve them so that your change and what was pushed since both hold, then `git add -A` and `git rebase --continue`; when it stops again, do the same. "+
		"`git status` says whether a replay is still in progress, and `git log %s..HEAD` shows your commits on top of the head.", where, short(head), short(head))
}
