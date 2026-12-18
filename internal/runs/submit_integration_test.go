package runs_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"zunft/internal/core"
	"zunft/internal/db/dbq"
	"zunft/internal/runs"
)

// Submit stores a result exactly when it marks the run submitted: a result that can't be stored
// leaves the run free to submit again, another kind of run is refused, and a run submits once.
func TestSubmit(t *testing.T) {
	e := setup(t, 1000)
	ctx := t.Context()
	run, _, err := e.Runs.Start(ctx, e.Request(t).LatestRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	stored := 0
	store := func(pgx.Tx, *dbq.Queries) (runs.Submitted, error) {
		stored++
		return runs.Submitted{Action: "test.submit", Target: run.ID.String()}, nil
	}

	var denied *core.ForbiddenError
	if err := e.Runs.Submit(ctx, run, store, runs.KindTicket, runs.KindDesign); !errors.As(err, &denied) || stored != 0 {
		t.Fatalf("a review run submitting a ticket's result: %v, stored %d times", err, stored)
	}
	broken := errors.New("the result didn't fit")
	if err := e.Runs.Submit(ctx, run, func(pgx.Tx, *dbq.Queries) (runs.Submitted, error) { return runs.Submitted{}, broken }, runs.KindReview); !errors.Is(err, broken) {
		t.Fatalf("a result that can't be stored: %v", err)
	}
	if err := e.Runs.Submit(ctx, run, store, runs.KindReview); err != nil || stored != 1 {
		t.Fatalf("submit after a failed one: %v, stored %d times", err, stored)
	}
	if err := e.Runs.Submit(ctx, run, store, runs.KindReview); !errors.Is(err, runs.ErrAlreadySubmitted) || stored != 1 {
		t.Fatalf("a second submit: %v, stored %d times", err, stored)
	}
	var entries int
	if err := e.Pool.QueryRow(ctx, "SELECT count(*) FROM audit_log WHERE action = 'test.submit' AND actor_kind = 'agent'").Scan(&entries); err != nil {
		t.Fatal(err)
	}
	if entries != 1 {
		t.Errorf("the audit log has %d entries of the submit, want 1", entries)
	}
}

// Submit is the one way a result gets in: nothing else marks a run submitted.
func TestOnlySubmitMarksARunSubmitted(t *testing.T) {
	seen := false
	err := filepath.WalkDir("..", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") || strings.Contains(path, "/dbq/") {
			return err
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if !strings.Contains(string(raw), ".MarkRunSubmitted(") {
			return nil
		}
		if filepath.ToSlash(path) != "../runs/submit.go" {
			t.Errorf("%s marks a run submitted; only runs.Submit does", path)
		}
		seen = true
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !seen {
		t.Error("runs.Submit wasn't found: the test reads the wrong files")
	}
}
