package runs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"zunft/internal/core"
	"zunft/internal/db/dbq"
)

type Repo struct {
	ID            uuid.UUID `json:"id"`
	Name          string    `json:"name" doc:"e.g. billing-api or example-org/billing-api"`
	Remote        string    `json:"remote" doc:"https URL, or a local path in development"`
	DefaultBranch string    `json:"defaultBranch"`
	CreatedAt     time.Time `json:"createdAt"`
	// The worker's clone (the repo cache): last fetched, the default branch's commit then, and
	// the error if the last fetch failed.
	SyncedAt  *time.Time `json:"syncedAt"`
	HeadSHA   string     `json:"headSha"`
	SyncError string     `json:"syncError"`
	// SourceID is the git server it comes from (sources); nil for one added by hand.
	SourceID *uuid.UUID `json:"sourceId"`
	// A repository added by hand can carry its own https token, encrypted; HasToken and
	// TokenHint tell the UI one is set without exposing it.
	HasToken  bool   `json:"hasToken"`
	TokenHint string `json:"tokenHint"`
	// Archived: archived on its server, gone from its source, or filtered out. Kept for its
	// history, no longer fetched.
	ArchivedAt     *time.Time `json:"archivedAt"`
	ArchivedReason string     `json:"archivedReason"`
}

func repoFrom(r dbq.Repo) Repo {
	return Repo{
		ID: r.ID, Name: r.Name, Remote: r.Remote, DefaultBranch: r.DefaultBranch, CreatedAt: r.CreatedAt,
		SyncedAt: r.SyncedAt, HeadSHA: r.HeadSha, SyncError: r.SyncError,
		SourceID: r.SourceID, HasToken: r.Token != nil, TokenHint: r.TokenHint,
		ArchivedAt: r.ArchivedAt, ArchivedReason: r.ArchivedReason,
	}
}

// RecordSync stores the outcome of fetching a repository into the repo cache.
func (s *Service) RecordSync(ctx context.Context, id uuid.UUID, head string, syncErr error) error {
	msg := ""
	if syncErr != nil {
		msg = syncErr.Error()
		if len(msg) > 2000 {
			msg = msg[:2000]
		}
	}
	return s.q.RecordRepoSync(ctx, dbq.RecordRepoSyncParams{ID: id, HeadSha: head, Error: msg})
}

var repoName = regexp.MustCompile(`^[A-Za-z0-9._-]+(/[A-Za-z0-9._-]+)?$`)

type RepoInput struct {
	Name          string
	Remote        string
	DefaultBranch string
}

func (in *RepoInput) clean() error {
	in.Name, in.Remote = strings.TrimSpace(in.Name), strings.TrimSpace(in.Remote)
	in.DefaultBranch = strings.TrimSpace(in.DefaultBranch)
	if in.DefaultBranch == "" {
		in.DefaultBranch = "main"
	}
	if !ValidRef(in.DefaultBranch) {
		return core.Invalid("Default branch must be a branch name.")
	}
	return nil
}

func (s *Service) AddRepo(ctx context.Context, by core.User, in RepoInput) (Repo, error) {
	if err := in.clean(); err != nil {
		return Repo{}, err
	}
	if !repoName.MatchString(in.Name) || strings.Contains(in.Name, "..") {
		return Repo{}, core.Invalid("Name must look like billing-api or example-org/billing-api.")
	}
	if err := s.checkRemote(in.Remote); err != nil {
		return Repo{}, err
	}
	var out Repo
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		r, err := q.InsertRepo(ctx, dbq.InsertRepoParams{Name: in.Name, Remote: in.Remote, DefaultBranch: in.DefaultBranch, CreatedBy: &by.ID})
		if err != nil {
			if pe, ok := errors.AsType[*pgconn.PgError](err); ok && pe.ConstraintName == "repos_name_key" {
				return core.Invalid("A repository with this name exists.")
			}
			return err
		}
		out = repoFrom(r)
		return core.WriteAudit(ctx, q, core.UserActor(by), "repo.add", r.ID.String(), map[string]any{"name": r.Name})
	})
	return out, err
}

// UpdateRepo changes a repository's default branch; name and remote stay.
func (s *Service) UpdateRepo(ctx context.Context, by core.User, id uuid.UUID, in RepoInput) (Repo, error) {
	if err := in.clean(); err != nil {
		return Repo{}, err
	}
	var out Repo
	err := dbq.InTx(ctx, s.pool, func(_ pgx.Tx, q *dbq.Queries) error {
		r, err := q.UpdateRepo(ctx, dbq.UpdateRepoParams{ID: id, DefaultBranch: in.DefaultBranch})
		if err != nil {
			return core.NotFound(err)
		}
		out = repoFrom(r)
		return core.WriteAudit(ctx, q, core.UserActor(by), "repo.update", id.String(), map[string]any{"defaultBranch": r.DefaultBranch})
	})
	return out, err
}

// checkRemote accepts https URLs, and local repositories when allowed (development).
func (s *Service) checkRemote(remote string) error {
	switch {
	case strings.HasPrefix(remote, "https://"):
		return nil
	case strings.HasPrefix(remote, "http://") && s.cfg.AllowLocalRepos:
		return nil // a git server in development, such as the fake GitHub
	case filepath.IsAbs(remote):
		if !s.cfg.AllowLocalRepos {
			return core.Invalid("Remote must be an https URL.")
		}
		if _, err := os.Stat(filepath.Join(remote, ".git")); err == nil {
			return nil
		}
		if _, err := os.Stat(filepath.Join(remote, "HEAD")); err == nil {
			return nil // a bare repository
		}
		return core.Invalid("No git repository at this path.")
	default:
		if s.cfg.AllowLocalRepos {
			return core.Invalid("Remote must be an https URL or an absolute path to a local repository.")
		}
		return core.Invalid("Remote must be an https URL.")
	}
}

func (s *Service) ListRepos(ctx context.Context) ([]Repo, error) {
	rows, err := s.q.ListRepos(ctx)
	out := make([]Repo, len(rows))
	for i, r := range rows {
		out[i] = repoFrom(r)
	}
	return out, err
}

func (s *Service) Repo(ctx context.Context, id uuid.UUID) (Repo, error) {
	r, err := s.q.GetRepo(ctx, id)
	return repoFrom(r), core.NotFound(err)
}

func (s *Service) RepoByName(ctx context.Context, name string) (Repo, error) {
	r, err := s.q.GetRepoByName(ctx, name)
	return repoFrom(r), core.NotFound(err)
}

func (s *Service) DeleteRepo(ctx context.Context, by core.User, id uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		n, err := q.DeleteRepo(ctx, id)
		if err != nil {
			return err
		}
		if n == 0 {
			return core.Invalid("Only repositories without review requests, tickets or runs can be removed.")
		}
		return core.WriteAudit(ctx, q, core.UserActor(by), "repo.delete", id.String(), nil)
	})
}
