package engineer

import (
	"context"
	"fmt"
	"strings"

	"zunft/internal/db/dbq"
	"zunft/internal/enum"
	"zunft/internal/runs"
)

// CaseBrief is what a run of a case is told about the case it belongs to (D145): where the
// case's other changes stand, and at which head each that is checked — the context a run needs
// without calling get_case. A QA of a case's change sees how the change fits; a dependent
// ticket sees the change it builds on and the state of the rest. Empty: the run belongs to no
// case.
func (s *Service) CaseBrief(ctx context.Context, run runs.Run) (string, error) {
	caseID, err := s.caseIDOfRun(ctx, run)
	if err != nil || caseID == nil {
		return "", err
	}
	c, err := s.q.GetCase(ctx, *caseID)
	if err != nil {
		return "", err
	}
	wiID := run.WorkItemID
	if wiID == nil && run.ChangeSetID != nil {
		cs, err := s.q.GetChangeSet(ctx, *run.ChangeSetID)
		if err != nil {
			return "", err
		}
		wiID = &cs.WorkItemID
	}
	wis, err := s.q.WorkItemsForCase(ctx, *caseID)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "The case: %s", c.Title)
	var others []string
	for _, w := range wis {
		if wiID != nil && w.ID == *wiID {
			continue
		}
		repo, err := s.runs.Repo(ctx, w.RepoID)
		if err != nil {
			return "", err
		}
		state, head := "no change yet", ""
		if latest, err := s.q.LatestChangeSetForWorkItem(ctx, w.ID); err == nil {
			state, head = changeStateWords(latest)
		}
		line := fmt.Sprintf("\n- %s (%s): %s", w.Title, repo.Name, state)
		if head != "" {
			line += " at `" + head + "`"
		}
		others = append(others, line)
	}
	if len(others) > 0 {
		b.WriteString(". The case's other changes:\n")
		for _, o := range others {
			b.WriteString(o)
		}
	} else {
		b.WriteString(".")
	}
	return strings.TrimSpace(b.String()), nil
}

// changeStateWords is a change set's state as a run should read it.
func changeStateWords(cs dbq.ChangeSet) (state, head string) {
	switch cs.Status {
	case enum.ChangeSetReady:
		return "checked, ready to push", short(cs.HeadSha)
	case enum.ChangeSetReviewing:
		return "checked, under review by QA", short(cs.HeadSha)
	case enum.ChangeSetChecking:
		return "its checks run now", ""
	case enum.ChangeSetPending:
		return "being uploaded", ""
	case enum.ChangeSetPaused:
		return "waits on an engineer's decision on dependencies", ""
	case enum.ChangeSetQuestion:
		return "asked an engineer something", ""
	case enum.ChangeSetRevised:
		return "being revised after QA", ""
	case enum.ChangeSetContinued:
		return "goes on in a new run", ""
	case enum.ChangeSetRejected:
		return "a check failed; being fixed", ""
	case enum.ChangeSetEmpty:
		return "no change needed", ""
	case enum.ChangeSetMissing:
		return "the run ended without its change", ""
	}
	return string(cs.Status), ""
}
