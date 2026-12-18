package engineer

import (
	"context"
	"fmt"
	"slices"

	"github.com/google/uuid"

	"zunft/internal/db/dbq"
	"zunft/internal/enum"
)

// changeSetMoves is a change set's life: from each status, where it may go. The run that made it
// submits a result (pending), a question, or a change whose dependencies wait for a person
// (paused); from there:
//
//	pending   → checking  the runner uploaded its commits
//	          → empty     it uploaded none: the run changed nothing
//	          → missing   the run ended without uploading
//	checking  → rejected  it failed Zunft's checks
//	          → reviewing it passed, and QA reviews it before the ack (D102)
//	          → ready     it passed, and QA doesn't run
//	reviewing → ready     QA is done with it
//	          → revised   QA asked for changes, and a new run makes them
//	          → continued a person sent the task back with their input (D136)
//	ready     → continued the same, before it was pushed
//	question  → continued someone answered, and a new run goes on with the answer (D100)
//	paused    → continued the dependencies are decided, and a new run goes on (D99)
//
// A person's input takes a question and a paused change on too. The other statuses end a change
// set. What follows is the task's next change set, made by a new run, or for a ready one the
// outbox.
var changeSetMoves = map[enum.ChangeSetStatus][]enum.ChangeSetStatus{
	enum.ChangeSetPending:   {enum.ChangeSetChecking, enum.ChangeSetEmpty, enum.ChangeSetMissing},
	enum.ChangeSetChecking:  {enum.ChangeSetRejected, enum.ChangeSetReviewing, enum.ChangeSetReady},
	enum.ChangeSetReviewing: {enum.ChangeSetReady, enum.ChangeSetRevised, enum.ChangeSetContinued},
	enum.ChangeSetReady:     {enum.ChangeSetContinued},
	enum.ChangeSetQuestion:  {enum.ChangeSetContinued},
	enum.ChangeSetPaused:    {enum.ChangeSetContinued},
}

// moveChangeSet takes a change set from one status to the next. Nothing else changes a change
// set's status, and a move changeSetMoves doesn't hold is refused: that is a mistake in the
// code, not something a run or a person did. pgx.ErrNoRows: the change set wasn't in from, e.g.
// because something else moved it first.
func moveChangeSet(ctx context.Context, q *dbq.Queries, id uuid.UUID, from, to enum.ChangeSetStatus) (dbq.ChangeSet, error) {
	if !slices.Contains(changeSetMoves[from], to) {
		return dbq.ChangeSet{}, fmt.Errorf("a change set doesn't go from %s to %s", from, to)
	}
	return q.MoveChangeSet(ctx, dbq.MoveChangeSetParams{ID: id, Was: from, Status: to})
}
