// Package fixer starts automatic fixes (D95): when the model has room, the Engineer works on an
// open finding nobody took on yet. What it changes waits on the finding in the Inbox until an
// engineer acks it; nothing is pushed without a person.
package fixer

import (
	"context"
	"log/slog"
	"slices"

	"zunft/internal/architect"
	"zunft/internal/compactor"
	"zunft/internal/engineer"
	"zunft/internal/relations"
)

type Service struct {
	// Architect plans each fix first (D112); nil, or where its runs are off: the Engineer starts
	// on the finding directly.
	Architect *architect.Service
	Engineer  *engineer.Service
	Relations *relations.Service
	// Idle reports whether the model has room right now: nothing waits, and a slot is free.
	Idle func(ctx context.Context) (bool, error)
	// Parallel is how many automatic fixes may run at once; 0: none.
	Parallel int
	// CompactorOn says whether Compactor runs may start; while they may, the Compactor checks a
	// finding first where a related repository could handle it.
	CompactorOn bool
	Log         *slog.Logger
}

// Sweep starts an automatic fix when the model has room, on the most severe and oldest finding
// that may have one. It reports whether it started one.
func (s *Service) Sweep(ctx context.Context) (bool, error) {
	if s.Parallel <= 0 {
		return false, nil
	}
	if idle, err := s.Idle(ctx); err != nil || !idle {
		return false, err
	}
	candidates, err := s.Engineer.FixCandidates(ctx, 50)
	if err != nil || len(candidates) == 0 {
		return false, err
	}
	hoods, err := s.Relations.Neighbours(ctx)
	if err != nil {
		return false, err
	}
	for _, c := range candidates {
		if s.CompactorOn && c.Judgement == "" && slices.Contains(compactor.Categories, c.Category) && len(hoods[c.Repo]) > 0 {
			continue // the Compactor checks it first: a related repository may handle it
		}
		start := s.Engineer.StartFix
		if s.Architect != nil && s.Architect.Plans() {
			start = s.Architect.PlanFix
		}
		started, err := start(ctx, c, s.Parallel)
		if started {
			s.Log.Info("fixer: started", "finding", c.Finding, "severity", c.Severity, "category", c.Category)
		}
		return started, err
	}
	return false, nil
}
