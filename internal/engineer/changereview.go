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
	"zunft/internal/qa"
	"zunft/internal/runs"
)

// QA before the ack (D102): a change of Zunft's own that passed its checks is reviewed by QA
// before an engineer sees it. When QA asks for changes, a new Engineer run revises the change with
// QA's review in its briefing, at most maxQARounds times; then the change waits for the ack, with
// QA's last review next to it.

// maxQARounds is how often QA's request for changes sends a change back to the Engineer.
const maxQARounds = 2

// qaTries is how often QA starts on one change set; when none of them submits a review, the change
// waits for the ack without one.
const qaTries = 2

// ChangeSetQA is QA's review of a change set before the ack: its latest run and the review.
type ChangeSetQA struct {
	RunID     uuid.UUID      `json:"runId"`
	RunStatus enum.RunStatus `json:"runStatus"`
	Review    *qa.Review     `json:"review"`
}

// QABeforeAck says whether QA reviews checked change sets before the ack.
func (s *Service) QABeforeAck() bool { return s.cfg.QABeforeAck && s.runs.RoleOn(runs.RoleQA) }

// insertChangeSetQA queues QA on a checked change set.
func (s *Service) insertChangeSetQA(ctx context.Context, tx pgx.Tx, q *dbq.Queries, cs dbq.ChangeSet) (runs.Run, error) {
	wi, err := q.GetWorkItem(ctx, cs.WorkItemID)
	if err != nil {
		return runs.Run{}, err
	}
	r, err := s.runs.Queue(ctx, tx, q, runs.NewRun{Kind: runs.KindChangeReview, Repo: wi.RepoID, ChangeSet: &cs.ID})
	if err != nil {
		return runs.Run{}, err
	}
	return r, core.WriteAudit(ctx, q, core.SystemActor(), "run.start", r.ID.String(), map[string]any{
		"role": runs.RoleQA, "changeSet": cs.ID.String(), "workItem": wi.ID.String(),
	})
}

// MoveReviewedChangeSet moves a change set on once QA's runs on it ended: to the ack when QA
// approves, comments, still asks for changes after maxQARounds, or couldn't review it; back to the
// Engineer when QA asks for changes. It returns the change set when it now waits for the ack, for
// the worker to propose its push; nil when QA works on it still, or the Engineer revises it.
func (s *Service) MoveReviewedChangeSet(ctx context.Context, id uuid.UUID) (*ChangeSet, error) {
	var out *ChangeSet
	var note string
	var noteRun uuid.UUID
	err := dbq.InTx(ctx, s.pool, func(tx pgx.Tx, q *dbq.Queries) error {
		cs, err := q.GetChangeSet(ctx, id)
		if err != nil {
			return core.NotFound(err)
		}
		if cs.Status != enum.ChangeSetReviewing {
			return nil
		}
		qaRuns, err := q.RunsForChangeSet(ctx, &id)
		if err != nil {
			return err
		}
		for _, r := range qaRuns {
			if r.Status == enum.RunQueued || r.Status == enum.RunRunning {
				return nil
			}
		}
		if len(qaRuns) == 0 && s.QABeforeAck() {
			return nil // QA hasn't started: it waits for the case's other tasks (D113)
		}
		ready := func(reason string, data map[string]any) error {
			c, err := moveChangeSet(ctx, q, id, enum.ChangeSetReviewing, enum.ChangeSetReady)
			if err != nil {
				return err
			}
			ch := changeSetFrom(c)
			out, note, noteRun = &ch, reason, c.RunID
			return core.WriteAudit(ctx, q, core.SystemActor(), "change_set.qa", id.String(), data)
		}
		rv, err := q.ReviewForChangeSet(ctx, &id)
		if errors.Is(err, pgx.ErrNoRows) {
			if len(qaRuns) < qaTries && s.QABeforeAck() {
				r, err := s.insertChangeSetQA(ctx, tx, q, cs)
				note, noteRun = fmt.Sprintf("QA's review ended without a result; run %s tries again.", r.ID.String()[:8]), cs.RunID
				return err
			}
			return ready("QA couldn't review the change; it waits for the ack without a review.", map[string]any{"verdict": ""})
		}
		if err != nil {
			return err
		}
		data := map[string]any{"verdict": rv.Verdict, "round": cs.QaRounds + 1}
		if rv.Verdict != "request_changes" {
			return ready("QA reviewed the change ("+verdictWords[rv.Verdict]+"); it waits for the ack.", data)
		}
		if cs.QaRounds >= maxQARounds {
			return ready(fmt.Sprintf("QA still asks for changes after %d rounds; the change waits for the ack with QA's review.", maxQARounds), data)
		}
		// The Engineer revises the change, unless something newer happened on the ticket meanwhile.
		latest, err := q.LatestChangeSetForWorkItem(ctx, cs.WorkItemID)
		if err != nil {
			return err
		}
		wiRuns, err := q.RunsForWorkItem(ctx, &cs.WorkItemID)
		if err != nil {
			return err
		}
		if latest.ID != cs.ID || (len(wiRuns) > 0 && wiRuns[0].ID != cs.RunID) || !s.runs.RoleOn(runs.RoleEngineer) {
			return ready("QA asks for changes; the change waits for the ack with QA's review.", data)
		}
		if _, err := moveChangeSet(ctx, q, id, enum.ChangeSetReviewing, enum.ChangeSetRevised); err != nil {
			return err
		}
		wi, err := q.GetWorkItem(ctx, cs.WorkItemID)
		if err != nil {
			return err
		}
		next, err := s.queueEngineer(ctx, tx, q, nil, core.SystemActor(), wi, enum.RunRevision, &cs.RunID)
		if err != nil {
			return err
		}
		data["revisedBy"] = next.ID.String()
		if err := core.WriteAudit(ctx, q, core.SystemActor(), "change_set.qa", id.String(), data); err != nil {
			return err
		}
		note, noteRun = fmt.Sprintf("QA asks for changes (round %d of %d); run %s revises the change.", cs.QaRounds+1, maxQARounds, next.ID.String()[:8]), cs.RunID
		return nil
	})
	if err == nil && note != "" {
		s.runs.Note(ctx, noteRun, note)
	}
	return out, err
}

// ReviewedChangeSets lists the change sets in review whose QA runs all ended, for the worker to
// move on when a run ended without the worker seeing it, e.g. because it expired.
func (s *Service) ReviewedChangeSets(ctx context.Context) ([]uuid.UUID, error) {
	return s.q.ChangeSetsReviewed(ctx)
}

var verdictWords = map[string]string{"approve": "approved", "comment": "comments only", "request_changes": "asks for changes"}

// changeSetQA adds QA's review before the ack to a change set.
func (s *Service) changeSetQA(ctx context.Context, c *ChangeSet) error {
	rs, err := s.q.RunsForChangeSet(ctx, &c.ID)
	if err != nil || len(rs) == 0 {
		return err
	}
	c.QA = &ChangeSetQA{RunID: rs[0].ID, RunStatus: rs[0].Status}
	rv, err := s.q.ReviewForChangeSet(ctx, &c.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	r := qa.ReviewFrom(rv)
	c.QA.Review = &r
	return nil
}

// qaRoundsFor is how often QA asked for changes before the change a run submits: the count of the
// change it continues, one more when QA sent that one back; none after a person's input (D136).
func qaRoundsFor(ctx context.Context, q *dbq.Queries, run runs.Run) (int32, error) {
	// A person's input starts the count again: QA reviews what they asked for like a new change.
	if run.ContinuesRunID == nil || run.Reason == enum.RunInput {
		return 0, nil
	}
	prev, err := q.ChangeSetForRun(ctx, *run.ContinuesRunID)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if prev.Status == enum.ChangeSetRevised {
		return prev.QaRounds + 1, nil
	}
	return prev.QaRounds, nil
}

// changeReviewChange is the commit QA starts from when it reviews a change set of Zunft's own. The
// change's commits aren't on any server: the runner puts them on top of this base.
func (s *Service) changeReviewChange(ctx context.Context, run runs.Run, _ runs.Repo) (string, string, error) {
	cs, err := s.q.GetChangeSet(ctx, *run.ChangeSetID)
	if err != nil || cs.BundleSize > 0 {
		return cs.BaseSha, cs.BaseSha, err
	}
	// No commits of its own: the ticket's repository is at its base.
	wi, err := s.q.GetWorkItem(ctx, cs.WorkItemID)
	return wi.Base, wi.Base, err
}

// briefChangeReview fills a QA run's briefing for a change set of Zunft's own: the ticket, the
// Engineer's summary, Zunft's checks and, from the second round, QA's review of the last version.
func (s *Service) briefChangeReview(ctx context.Context, run runs.Run, _ runs.Repo, b *runs.Draft) error {
	cs, err := s.q.GetChangeSet(ctx, *run.ChangeSetID)
	if err != nil {
		return err
	}
	wi, err := s.q.GetWorkItem(ctx, cs.WorkItemID)
	if err != nil {
		return err
	}
	c := changeSetFrom(cs)
	b.Continue, b.Title = cs.BundleSize > 0, wi.Title
	b.Vars["Title"], b.Vars["Description"], b.Vars["Base"], b.Vars["Head"] = wi.Title, wi.Description, b.Base, cs.HeadSha
	if cs.BundleSize == 0 {
		b.Vars["Head"] = b.Base
	}
	b.Vars["Change"] = strings.TrimSpace(cs.Summary)
	b.Vars["Round"], b.Vars["Rounds"] = fmt.Sprint(cs.QaRounds+1), fmt.Sprint(maxQARounds+1)
	var checks []string
	for _, ch := range c.Checks {
		mark := "passed"
		if !ch.OK {
			mark = "failed"
		}
		checks = append(checks, fmt.Sprintf("- %s: %s. %s", ch.Name, mark, strings.TrimSpace(ch.Detail)))
	}
	b.Vars["Checks"] = strings.Join(checks, "\n")
	if cs.QaRounds > 0 {
		if b.Vars["Earlier"], err = s.earlierQAReview(ctx, cs); err != nil {
			return err
		}
	}
	b.Vars["Neighbours"], err = s.runs.ReadsText(ctx, run.ID)
	if err != nil {
		return err
	}
	// The case the change belongs to, so QA sees how it fits the case's other changes (D145).
	b.Vars["Case"], err = s.CaseBrief(ctx, run)
	return err
}

// earlierQAReview is QA's review of the version of the change the Engineer revised.
func (s *Service) earlierQAReview(ctx context.Context, cs dbq.ChangeSet) (string, error) {
	r, err := s.q.GetRun(ctx, cs.RunID)
	if err != nil || r.ContinuesRunID == nil {
		return "", err
	}
	prev, err := s.q.ChangeSetForRun(ctx, *r.ContinuesRunID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	rv, err := s.q.ReviewForChangeSet(ctx, &prev.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return reviewText(qa.ReviewFrom(rv)), nil
}

// revisionText tells an Engineer run that revises a change what QA asked for.
func (s *Service) revisionText(ctx context.Context, cs dbq.ChangeSet) (string, error) {
	rv, err := s.q.ReviewForChangeSet(ctx, &cs.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "QA reviewed your change on this ticket before an engineer sees it, and asks for changes (round %d of %d). ", cs.QaRounds+1, maxQARounds)
	b.WriteString("Your commits are on the branch already. Your summary was:\n\n")
	b.WriteString(strings.TrimSpace(cs.Summary))
	b.WriteString("\n\nQA's review:\n\n")
	b.WriteString(reviewText(qa.ReviewFrom(rv)))
	b.WriteString("\n\nRevise the change: fix what QA marks as blocker or major, the minor points where it's quick, and add the missing tests. " +
		"Where you're sure a comment is wrong, leave the code as it is and say why in your summary. Commit on the branch as before, run the tests, " +
		"and submit a summary of the whole change, not only of this revision.")
	return b.String(), nil
}

// reviewText is a review as a briefing shows it.
func reviewText(r qa.Review) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Verdict: %s.\n\n%s\n", strings.ReplaceAll(r.Verdict, "_", " "), strings.TrimSpace(r.Summary))
	if len(r.Comments) > 0 {
		b.WriteString("\nComments:\n")
		for _, c := range r.Comments {
			at := c.Path
			if c.Line > 0 {
				at = fmt.Sprintf("%s:%d", c.Path, c.Line)
			}
			fmt.Fprintf(&b, "- `%s` (%s): %s\n", at, c.Severity, strings.TrimSpace(c.Body))
		}
	}
	if len(r.MissingTests) > 0 {
		b.WriteString("\nMissing tests:\n")
		for _, t := range r.MissingTests {
			fmt.Fprintf(&b, "- %s\n", strings.TrimSpace(t))
		}
	}
	return strings.TrimRight(b.String(), "\n")
}
