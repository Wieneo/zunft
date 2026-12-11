// Package llm is Zunft's model proxy: every model call from runs and from Mem0 waits in one
// priority queue, runs under an adaptive limit below a hard cap, and is measured.
package llm

import (
	"context"
	"time"
)

// Priority orders waiting calls: lower runs first. Within a priority, first come first served.
type Priority int

const (
	PriorityAlert     Priority = iota // investigating an alert
	PriorityMemory                    // memory extraction: an engineer's tool waits for it
	PriorityReview                    // PR reviews
	PriorityEngineer                  // Engineer and planning runs
	PriorityOrganizer                 // work organizer jobs
	PrioritySweep                     // sweeps, at night
)

func (p Priority) String() string {
	switch p {
	case PriorityAlert:
		return "alert"
	case PriorityMemory:
		return "memory"
	case PriorityReview:
		return "review"
	case PriorityEngineer:
		return "engineer"
	case PriorityOrganizer:
		return "organizer"
	default:
		return "sweep"
	}
}

// Schedule tells the hard cap at a given time, and whether it's night.
type Schedule interface {
	HardCap(t time.Time) (limit int, night bool)
}

// Sample is the outcome of one call, fed back into the limit.
type Sample struct {
	Start time.Time
	// Slow marks a call that failed, was rate limited, or was slower than the target: the
	// limit halves.
	Slow bool
	// Ignore leaves the limit alone, e.g. when the caller hung up.
	Ignore bool
}

// Limiter hands out slots for chat calls.
type Limiter interface {
	// Acquire waits for a slot; higher priorities go first. The release function must be
	// called exactly once, with the call's outcome.
	Acquire(ctx context.Context, p Priority) (release func(Sample), err error)
	// Limit is the number of calls allowed at once, as last seen.
	Limit() int
}
