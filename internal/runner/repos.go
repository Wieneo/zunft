package runner

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"zunft/internal/gitx"
)

// Related repositories are for reading (D91): each is checked out under neighbours/. A task
// changes one repository (D112), so nothing an agent does there is kept. The runner tells Zunft
// which of them the agent changed anyway, and the Architect plans what they need.

func neighbourDir(dir, name string) string { return filepath.Join(dir, "neighbours", name) }

// markNeighbours remembers where each related checkout stands before the agent starts.
func (r *runner) markNeighbours(ctx context.Context, dir string, b Briefing) {
	for _, read := range b.Reads {
		name := read.Name
		nd := neighbourDir(dir, name)
		if _, err := os.Stat(filepath.Join(nd, ".git")); err != nil {
			continue // not fetched
		}
		if _, err := gitx.Git(ctx, nd, "", "branch", "-f", "zunft-base", "HEAD"); err != nil {
			r.note(fmt.Sprintf("Couldn't mark where %s stands: %v", name, err))
		}
	}
}

// changedNeighbours names the related repositories the agent changed: files it left changed, or
// commits it made.
func (r *runner) changedNeighbours(ctx context.Context, dir string, b Briefing) []string {
	var out []string
	for _, read := range b.Reads {
		name := read.Name
		nd := neighbourDir(dir, name)
		if _, err := gitx.Git(ctx, nd, "", "rev-parse", "--verify", "--quiet", "zunft-base"); err != nil {
			continue // not marked
		}
		status, _ := gitx.Git(ctx, nd, "", "status", "--porcelain")
		commits, _ := gitx.Git(ctx, nd, "", "rev-list", "--count", "zunft-base..HEAD")
		if status != "" || (commits != "" && commits != "0") {
			out = append(out, name)
		}
	}
	return out
}
