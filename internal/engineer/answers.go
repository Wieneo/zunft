package engineer

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zunft/internal/core"
	"zunft/internal/db/dbq"
	"zunft/internal/dependencies"
	"zunft/internal/enum"
	"zunft/internal/runs"
)

// The Engineer's questions (D100). An Engineer run that can't go on without a decision ends with a
// question, and its commits are kept with it. An engineer answers in the task or the Inbox, and a
// new run continues the task from those commits, told the question and the answer.

// EngineerQuestion is a question nobody answered yet.
type EngineerQuestion struct {
	ChangeSetID uuid.UUID `json:"changeSetId"`
	RunID       uuid.UUID `json:"runId"`
	WorkItemID  uuid.UUID `json:"workItemId"`
	Title       string    `json:"title" doc:"The task's title"`
	Repo        string    `json:"repo"`
	Question    string    `json:"question"`
	Summary     string    `json:"summary" doc:"Where the run got to"`
	// Commits: the run committed something before it asked; the next run goes on from there.
	Commits   bool      `json:"commits"`
	CreatedAt time.Time `json:"createdAt"`
}

// OpenQuestions lists the questions nobody answered, oldest first: each the latest result of its
// ticket, with no run on the ticket since.
func (s *Service) OpenQuestions(ctx context.Context) ([]EngineerQuestion, error) {
	rows, err := s.q.OpenQuestions(ctx)
	out := make([]EngineerQuestion, len(rows))
	for i, r := range rows {
		out[i] = EngineerQuestion{
			ChangeSetID: r.ID, RunID: r.RunID, WorkItemID: r.WorkItemID, Title: r.WorkItemTitle, Repo: r.RepoName,
			Question: r.Question, Summary: r.Summary, Commits: r.BundleSize > 0, CreatedAt: r.CreatedAt,
		}
	}
	return out, err
}

// CountOpenQuestions is how many questions wait for an answer.
func (s *Service) CountOpenQuestions(ctx context.Context) (int, error) {
	n, err := s.q.CountOpenQuestions(ctx)
	return int(n), err
}

const maxAnswer = 4000

// AnswerQuestion records an engineer's answer to the question a change set asks, and starts the
// run that continues the ticket with it.
func (s *Service) AnswerQuestion(ctx context.Context, by core.User, changeSet uuid.UUID, answer string) (runs.Run, error) {
	answer = strings.TrimSpace(answer)
	if answer == "" || len(answer) > maxAnswer {
		return runs.Run{}, core.Invalid(fmt.Sprintf("The answer must be 1 to %d characters.", maxAnswer))
	}
	var next runs.Run
	var asked uuid.UUID
	err := dbq.InTx(ctx, s.pool, func(tx pgx.Tx, q *dbq.Queries) error {
		cs, err := q.GetChangeSet(ctx, changeSet)
		if err != nil {
			return core.NotFound(err)
		}
		if cs.Status != enum.ChangeSetQuestion {
			return core.Invalid("This result doesn't ask a question, or it was answered already.")
		}
		latest, err := q.LatestChangeSetForWorkItem(ctx, cs.WorkItemID)
		if err != nil {
			return err
		}
		prior, err := q.RunsForWorkItem(ctx, &cs.WorkItemID)
		if err != nil {
			return err
		}
		if latest.ID != cs.ID || (len(prior) > 0 && prior[0].ID != cs.RunID) {
			return core.Invalid("A later run took the task on since; answer its question, if it asks one.")
		}
		wi, err := q.GetWorkItem(ctx, cs.WorkItemID)
		if err != nil {
			return err
		}
		if _, err := moveChangeSet(ctx, q, cs.ID, enum.ChangeSetQuestion, enum.ChangeSetContinued); err != nil {
			return err
		}
		if err := q.AnswerChangeSet(ctx, dbq.AnswerChangeSetParams{ID: cs.ID, Answer: answer, AnsweredBy: &by.ID}); err != nil {
			return err
		}
		if err := core.WriteAudit(ctx, q, core.UserActor(by), "change_set.answer", cs.ID.String(), map[string]any{
			"question": cs.Question, "answer": answer,
		}); err != nil {
			return err
		}
		asked = cs.RunID
		next, err = s.queueEngineer(ctx, tx, q, &by.ID, core.UserActor(by), wi, enum.RunAnswer, &cs.RunID)
		return err
	})
	if err != nil {
		return runs.Run{}, err
	}
	s.runs.Note(ctx, asked, fmt.Sprintf("%s answered the question: run %s continues the task.", by.DisplayName, next.ID.String()[:8]))
	return next, nil
}

// continuationText tells a run that continues another where that run left off: the question it
// asked and the answer (D100), what people decided on the dependencies it waited for (D99), or
// what QA asked to change (D102).
func (s *Service) continuationText(ctx context.Context, run runs.Run) (string, error) {
	if run.ContinuesRunID == nil {
		return "", nil
	}
	prev := *run.ContinuesRunID
	cs, err := s.q.ChangeSetForRun(ctx, prev)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	// QA sent the change back: the run revises it (D102).
	if run.Reason == enum.RunRevision {
		return s.revisionText(ctx, cs)
	}
	decided, err := s.q.DecidedDependencyRequestsForRun(ctx, prev)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	if run.Reason == enum.RunAnswer {
		who := "An engineer"
		if cs.AnsweredBy != nil {
			if name, err := s.q.UserDisplayName(ctx, *cs.AnsweredBy); err == nil && name != "" {
				who = name
			}
		}
		fmt.Fprintf(&b, "Your previous run on this ticket stopped to ask an engineer:\n\n%s\n\n%s answered:\n\n%s\n\nGo on with the ticket as the answer says.",
			strings.TrimSpace(cs.Question), who, cs.Answer)
	} else {
		b.WriteString("Your previous run on this ticket stopped to wait for an engineer's decision on dependencies.")
	}
	if cs.BundleSize > 0 {
		b.WriteString(" Its commits are on the branch already.")
	} else {
		b.WriteString(" It made no commits.")
	}
	fmt.Fprintf(&b, " Its summary:\n\n%s\n", strings.TrimSpace(cs.Summary))
	// What the earlier run was doing when it stopped — the handover Zunft wrote at its end
	// (D142): a run that couldn't go on said so in its question or its dependency wait, but
	// what it did and got stuck on before it stopped is worth reading, not only its one line.
	if h, err := s.runs.Handover(ctx, prev); err == nil && h != "" {
		b.WriteString("\nWhere it got stuck:\n\n" + h + "\n")
	}
	if len(decided) == 0 {
		return b.String(), nil
	}
	b.WriteString("\nWhat the engineers decided on the dependencies it asked for:\n")
	for _, d := range decided {
		who := cmp.Or(d.DecidedByName, "an engineer")
		files := strings.Join(d.Paths, ", ")
		switch {
		case d.Status == enum.DependencyReplaced:
			// Another command was approved for the same files; its fetch decides what's there.
			with := fmt.Sprintf("`%s` with %s", d.ReplacedByCommand, strings.Join(d.ReplacedByPaths, ", "))
			fmt.Fprintf(&b, "- `%s` with %s: not run. %s approved %s for this repository instead, which covers the same files.", d.Command, files, who, with)
			switch {
			case d.ReplacedByStatus == "failed":
				b.WriteString(" It failed, though. Ask with that command, exactly as written, to try it again.\n")
			case d.ReplacedByExitCode != nil && *d.ReplacedByExitCode != 0:
				fmt.Fprintf(&b, " It ended with exit code %d, though. Ask with that command, exactly as written, to see its output.\n", *d.ReplacedByExitCode)
			default:
				b.WriteString(" It ran, and Zunft repeats it before you start. Ask with that command, exactly as written, when you need it again: it goes through at once.\n")
			}
		case d.Status == enum.DependencyRejected:
			fmt.Fprintf(&b, "- `%s` with %s: rejected by %s.", d.Command, files, who)
			if r := strings.TrimSpace(d.DecisionReason); r != "" {
				fmt.Fprintf(&b, " Their reason: %s", r)
			}
			b.WriteString(" Do without it.\n")
		case d.Status == enum.DependencyFailed:
			fmt.Fprintf(&b, "- `%s` with %s: approved by %s, but it failed: %s\n", d.Command, files, who, strings.TrimSpace(d.Error))
		case d.ExitCode != nil && *d.ExitCode != 0:
			fmt.Fprintf(&b, "- `%s` with %s: approved by %s; the command ended with exit code %d. The end of its output:\n\n```\n%s\n```\n", d.Command, files, who, *d.ExitCode, dependencies.TailString(d.Output, 3000))
		default:
			fmt.Fprintf(&b, "- `%s` with %s: approved by %s. The command ran, and what it wrote is in your sandbox.\n", d.Command, files, who)
		}
	}
	return b.String(), nil
}
