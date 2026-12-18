package runs

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zunft/internal/core"
	"zunft/internal/db/dbq"
)

// What a run may read besides its own repository (D90, D91): fixed when the run is created,
// checked out by its runner, and named in its briefing.

// ReadRepo is a repository a Compactor run may read besides its own.
type ReadRepo struct {
	ID       uuid.UUID `json:"id"`
	Name     string    `json:"name"`
	HeadSha  string    `json:"headSha"`
	Relation string    `json:"relation" doc:"How it's related to the run's repository"`
}

// WithReads lets runs read their repository's direct neighbours (D91), as the relations package
// works them out. It builds on this one, so it comes in from outside.
func (s *Service) WithReads(f func(ctx context.Context, repo uuid.UUID, role string) ([]ReadRepo, error)) {
	s.reads = f
}

// addReads fixes, when a run is created, which other repositories it may read.
func (s *Service) addReads(ctx context.Context, q *dbq.Queries, runID, repo uuid.UUID, role string) error {
	if s.reads == nil {
		return nil
	}
	list, err := s.reads(ctx, repo, role)
	if err != nil {
		return err
	}
	for _, r := range list {
		if err := q.InsertRunRepo(ctx, dbq.InsertRunRepoParams{RunID: runID, RepoID: r.ID, Relation: r.Relation}); err != nil {
			return err
		}
	}
	return nil
}

// AddRead lets a run read one more repository, in the transaction that creates it (D144): the
// ticket a plan's task builds on is read at its change even when the map doesn't link the two
// repositories directly. It's the caller's that the run may have it; a repository the run may
// read already stays as it is.
func (s *Service) AddRead(ctx context.Context, tx pgx.Tx, q *dbq.Queries, runID, repoID uuid.UUID, relation string) error {
	ok, err := q.RunMayFetch(ctx, dbq.RunMayFetchParams{RunID: runID, RepoID: repoID})
	if err != nil {
		return err
	}
	if ok {
		return nil
	}
	return q.InsertRunRepo(ctx, dbq.InsertRunRepoParams{RunID: runID, RepoID: repoID, Relation: relation})
}

// RunReads lists the repositories a run may read besides its own: those that call or use its
// repository first.
func (s *Service) RunReads(ctx context.Context, runID uuid.UUID) ([]ReadRepo, error) {
	rows, err := s.q.RunRepos(ctx, runID)
	out := make([]ReadRepo, len(rows))
	for i, r := range rows {
		out[i] = ReadRepo{ID: r.RepoID, Name: r.Name, HeadSha: r.HeadSha, Relation: r.Relation}
	}
	caller := func(r ReadRepo) int {
		if strings.HasPrefix(r.Relation, "calls this repository") || strings.HasPrefix(r.Relation, "uses this repository") {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(out, func(a, b ReadRepo) int { return caller(a) - caller(b) })
	return out, err
}

// MayFetch reports whether a run may fetch a repository through the git proxy: its own, or one
// its briefing names (D90, D91).
func (s *Service) MayFetch(ctx context.Context, run Run, repoID uuid.UUID) (bool, error) {
	if repoID == run.RepoID {
		return true, nil
	}
	return s.q.RunMayFetch(ctx, dbq.RunMayFetchParams{RunID: run.ID, RepoID: repoID})
}

// RecordFetch notes in a run's transcript and the audit log that it fetched another repository.
func (s *Service) RecordFetch(ctx context.Context, run Run, repo Repo) error {
	s.Note(ctx, run.ID, "Fetched "+repo.Name+" through the git proxy.")
	actor := core.Actor{Kind: "system", ID: run.Role, Name: RoleName(run.Role)}
	return core.WriteAudit(ctx, s.q, actor, "run.fetch", run.ID.String(), map[string]any{"repo": repo.Name})
}

// ReadsText lists the repositories a run may read besides its own, for its briefing: how each is
// related, its purpose, and where the runner checked it out.
func (s *Service) ReadsText(ctx context.Context, runID uuid.UUID) (string, error) {
	reads, err := s.RunReads(ctx, runID)
	if err != nil || len(reads) == 0 {
		return "", err
	}
	facts, err := s.RepoFacts(ctx)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, r := range reads {
		fmt.Fprintf(&b, "- %s: %s", r.Name, r.Relation)
		if p := strings.Join(strings.Fields(facts[r.ID].Purpose), " "); p != "" {
			if rr := []rune(p); len(rr) > 200 {
				p = string(rr[:200]) + "…"
			}
			fmt.Fprintf(&b, ". %s", p)
		}
		fmt.Fprintf(&b, "\n  Checked out at `../neighbours/%s`.\n", r.Name)
	}
	return strings.TrimRight(b.String(), "\n"), nil
}
