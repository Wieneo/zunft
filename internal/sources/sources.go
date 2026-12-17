// Package sources connects Zunft to git servers (D77): a GitHub organisation or a group on a
// GitLab, with a read-only token that's stored encrypted. The worker lists each source's
// repositories and keeps Zunft's repositories in step: new ones are added and fetched, renamed and
// moved ones updated, and ones archived, deleted or filtered out are archived in Zunft too, kept
// for their history. A repository whose source was removed comes back when a source lists it
// again, in its own row. Repositories are fetched with their source's token.
package sources

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"zunft/internal/core"
	"zunft/internal/db/dbq"
	"zunft/internal/gitauth"
	"zunft/internal/githubapp"
	"zunft/internal/secretbox"
)

type Source struct {
	ID        uuid.UUID `json:"id"`
	Kind      string    `json:"kind" enum:"github,gitlab"`
	URL       string    `json:"url" doc:"The server, e.g. https://github.com or https://gitlab.example.com"`
	Scope     string    `json:"scope" doc:"The GitHub organisation (or user), or the GitLab group's path"`
	HasToken  bool      `json:"hasToken"`
	TokenHint string    `json:"tokenHint" doc:"The token's last characters, to recognise it"`
	// App: the GitHub App lists this source's repositories (D128), so it needs no token.
	App       bool       `json:"app"`
	Includes  []string   `json:"includes" doc:"Only repositories whose path matches one of these; all if empty"`
	Excludes  []string   `json:"excludes" doc:"No repositories whose path matches one of these"`
	Repos     int        `json:"repos" doc:"Repositories Zunft fetches from this source"`
	Archived  int        `json:"archived" doc:"Repositories archived, gone or filtered out"`
	SyncedAt  *time.Time `json:"syncedAt"`
	SyncError string     `json:"syncError"`
	CreatedAt time.Time  `json:"createdAt"`
}

// AppInstallation is one place the GitHub App is installed, as the worker last listed it (D128).
type AppInstallation struct {
	Org  string `json:"org" doc:"The organisation's or person's login"`
	Kind string `json:"kind" doc:"Organization or User"`
	// Selection: all or selected — whether the App sees every repository of the account.
	Selection string `json:"selection" enum:"all,selected"`
	HTMLURL   string `json:"htmlURL"`
	Repos     int    `json:"repos" doc:"Repositories the App listed there"`
	Error     string `json:"error"`
}

// AppStatus is what Settings › Sources shows about the GitHub App (D128).
type AppStatus struct {
	Configured    bool              `json:"configured"`
	Server        string            `json:"server"`
	SyncedAt      *time.Time        `json:"syncedAt"`
	Error         string            `json:"error"`
	Installations []AppInstallation `json:"installations"`
}

type Input struct {
	Kind, URL, Scope, Token string
	Includes, Excludes      []string
}

// Queue starts the worker's jobs: listing a source, listing the App's installations, fetching a
// repository.
type Queue interface {
	EnqueueSourceSync(ctx context.Context, id uuid.UUID) error
	EnqueueAppSync(ctx context.Context) error
	EnqueueRepoSync(ctx context.Context, id uuid.UUID) error
}

type Service struct {
	pool  *pgxpool.Pool
	q     *dbq.Queries
	box   *secretbox.Box
	http  *http.Client
	queue Queue
	// The GitHub App (D33): its ID and server for Settings, and the App itself where this process
	// holds its key. Where it's installed on a source's organisation, listing goes through it and
	// the source needs no token (D128).
	app    *githubapp.App
	appID  int64
	appURL string
	// AllowHTTP permits http servers and remotes, for development only.
	allowHTTP bool
	log       *slog.Logger

	mu sync.Mutex
	// The App's installations as last listed, remembered briefly so one sync of several sources
	// lists them once.
	installs   []githubapp.Installation
	installsAt time.Time
}

type Config struct {
	Box       *secretbox.Box
	Queue     Queue
	AllowHTTP bool
	// AppID and AppURL: the GitHub App's ID and server, for Settings even where this process
	// has no key. App is the App itself, nil without its key.
	AppID  int64
	AppURL string
	App    *githubapp.App
	// HTTP is the client for the servers' APIs; nil for a default with a timeout.
	HTTP *http.Client
}

func New(pool *pgxpool.Pool, c Config, log *slog.Logger) *Service {
	client := c.HTTP
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	return &Service{pool: pool, q: dbq.New(pool), box: c.Box, http: client, queue: c.Queue, allowHTTP: c.AllowHTTP,
		app: c.App, appID: c.AppID, appURL: strings.TrimRight(c.AppURL, "/"), log: log}
}

var scopePattern = regexp.MustCompile(`^[A-Za-z0-9._-]+(/[A-Za-z0-9._-]+)*$`)

// clean checks an input and brings it into one form.
func (s *Service) clean(in *Input) error {
	in.Kind, in.Scope = strings.TrimSpace(in.Kind), strings.Trim(strings.TrimSpace(in.Scope), "/")
	in.URL = strings.TrimRight(strings.TrimSpace(in.URL), "/")
	if in.Kind == "github" && in.URL == "" {
		in.URL = "https://github.com"
	}
	switch {
	case in.Kind != "github" && in.Kind != "gitlab":
		return core.Invalid("A source is a GitHub organisation or a GitLab group.")
	case !scopePattern.MatchString(in.Scope):
		return core.Invalid("Name the organisation or group, e.g. example-org or platform/payments.")
	}
	if err := s.checkURL(in.URL); err != nil {
		return err
	}
	in.Includes, in.Excludes = cleanPatterns(in.Includes), cleanPatterns(in.Excludes)
	for _, p := range append(append([]string{}, in.Includes...), in.Excludes...) {
		if _, err := path.Match(p, ""); err != nil {
			return core.Invalid(fmt.Sprintf("%q isn't a valid pattern: use * and ?, e.g. payments/*.", p))
		}
	}
	return nil
}

func (s *Service) checkURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "https" && !(s.allowHTTP && u.Scheme == "http")) {
		return core.Invalid("The server must be an https address, e.g. https://gitlab.example.com.")
	}
	return nil
}

func cleanPatterns(ps []string) []string {
	out := []string{}
	for _, p := range ps {
		if p = strings.Trim(strings.TrimSpace(p), "/"); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func hint(token string) string {
	if len(token) <= 8 {
		return ""
	}
	return "…" + token[len(token)-4:]
}

// Add stores a source after checking that Zunft can list its repositories, then lets the worker
// list them.
func (s *Service) Add(ctx context.Context, by core.User, in Input) (Source, error) {
	if err := s.clean(&in); err != nil {
		return Source{}, err
	}
	in.Token = strings.TrimSpace(in.Token)
	var sealed []byte
	if in.Token != "" {
		var err error
		if sealed, err = s.box.Seal([]byte(in.Token)); err != nil {
			return Source{}, core.Invalid("Zunft can't store tokens: " + err.Error())
		}
	}
	remotes, viaApp, err := s.addList(ctx, in)
	if err != nil {
		return Source{}, core.Invalid("Zunft can't list the repositories: " + err.Error())
	}
	var src dbq.Source
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		src, err = q.InsertSource(ctx, dbq.InsertSourceParams{
			Kind: in.Kind, Url: in.URL, Scope: in.Scope, Token: sealed, TokenHint: hint(in.Token),
			Includes: in.Includes, Excludes: in.Excludes, CreatedBy: &by.ID,
		})
		if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok && pgErr.Code == "23505" {
			return core.Invalid("This organisation or group is a source already.")
		}
		if err != nil {
			return err
		}
		return core.WriteAudit(ctx, q, core.UserActor(by), "source.add", src.ID.String(), map[string]any{
			"kind": in.Kind, "url": in.URL, "scope": in.Scope, "repositories": len(remotes), "token": in.Token != "", "app": viaApp,
		})
	})
	if err != nil {
		return Source{}, err
	}
	s.syncSoon(ctx, src.ID)
	return s.Get(ctx, src.ID)
}

// Update replaces a source's token (when token isn't nil; empty removes it) and its filters
// (when they aren't nil), then lists its repositories again.
func (s *Service) Update(ctx context.Context, by core.User, id uuid.UUID, token *string, includes, excludes []string) (Source, error) {
	src, err := s.q.GetSource(ctx, id)
	if err != nil {
		return Source{}, notFound(err)
	}
	in := Input{Kind: src.Kind, URL: src.Url, Scope: src.Scope, Includes: src.Includes, Excludes: src.Excludes}
	if includes != nil {
		in.Includes = includes
	}
	if excludes != nil {
		in.Excludes = excludes
	}
	if err := s.clean(&in); err != nil {
		return Source{}, err
	}
	var sealed []byte
	if token != nil {
		t := strings.TrimSpace(*token)
		if t != "" {
			if sealed, err = s.box.Seal([]byte(t)); err != nil {
				return Source{}, core.Invalid("Zunft can't store tokens: " + err.Error())
			}
		}
		if _, err := list(ctx, s.http, src.Kind, src.Url, src.Scope, t); err != nil {
			return Source{}, core.Invalid("Zunft can't list the repositories with this token: " + err.Error())
		}
		*token = t
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		if token != nil {
			if err := q.UpdateSourceToken(ctx, dbq.UpdateSourceTokenParams{ID: id, Token: sealed, TokenHint: hint(*token)}); err != nil {
				return err
			}
		}
		if err := q.UpdateSourceFilters(ctx, dbq.UpdateSourceFiltersParams{ID: id, Includes: in.Includes, Excludes: in.Excludes}); err != nil {
			return err
		}
		return core.WriteAudit(ctx, q, core.UserActor(by), "source.update", id.String(), map[string]any{
			"token": token != nil, "includes": in.Includes, "excludes": in.Excludes,
		})
	})
	if err != nil {
		return Source{}, err
	}
	s.syncSoon(ctx, id)
	return s.Get(ctx, id)
}

// SetRepoToken stores or clears the https token of a repository added by hand, encrypted; a
// repository that has a source keeps the source's token.
func (s *Service) SetRepoToken(ctx context.Context, by core.User, repo uuid.UUID, token *string) error {
	if token == nil {
		return nil
	}
	cur, err := s.q.GetRepo(ctx, repo)
	if err != nil {
		return notFound(err)
	}
	if cur.SourceID != nil {
		return core.Invalid("This repository belongs to a source; its token is the source's.")
	}
	t := strings.TrimSpace(*token)
	var sealed []byte
	if t != "" {
		if sealed, err = s.box.Seal([]byte(t)); err != nil {
			return core.Invalid("Zunft can't store tokens: " + err.Error())
		}
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		if err := q.SetRepoToken(ctx, dbq.SetRepoTokenParams{ID: repo, Token: sealed, TokenHint: hint(t)}); err != nil {
			return err
		}
		return core.WriteAudit(ctx, q, core.UserActor(by), "repo.set_token", repo.String(), map[string]any{"hasToken": t != ""})
	})
}

// Remove deletes a source; its repositories stay, archived, for their history.
func (s *Service) Remove(ctx context.Context, by core.User, id uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		if err := q.ArchiveSourceRepos(ctx, dbq.ArchiveSourceReposParams{SourceID: &id, ArchivedReason: "Its source was removed."}); err != nil {
			return err
		}
		n, err := q.DeleteSource(ctx, id)
		if err != nil {
			return err
		}
		if n == 0 {
			return core.ErrNotFound
		}
		return core.WriteAudit(ctx, q, core.UserActor(by), "source.remove", id.String(), nil)
	})
}

// SyncNow lets the worker list a source's repositories now.
func (s *Service) SyncNow(ctx context.Context, id uuid.UUID) error {
	if _, err := s.q.GetSource(ctx, id); err != nil {
		return notFound(err)
	}
	return s.queue.EnqueueSourceSync(ctx, id)
}

func (s *Service) syncSoon(ctx context.Context, id uuid.UUID) {
	if s.queue == nil {
		return
	}
	if err := s.queue.EnqueueSourceSync(ctx, id); err != nil {
		s.log.Warn("source: queue its sync", "source", id, "err", err)
	}
}

func (s *Service) List(ctx context.Context) ([]Source, error) {
	rows, err := s.q.ListSources(ctx)
	if err != nil {
		return nil, err
	}
	appCovered := s.appCovered(ctx)
	out := make([]Source, len(rows))
	for i, r := range rows {
		out[i] = Source{
			ID: r.ID, Kind: r.Kind, URL: r.Url, Scope: r.Scope, HasToken: r.Token != nil, TokenHint: r.TokenHint,
			App:      r.Kind == "github" && appCovered[scopeKey(r.Url, r.Scope)],
			Includes: r.Includes, Excludes: r.Excludes, Repos: int(r.RepoCount), Archived: int(r.ArchivedCount),
			SyncedAt: r.SyncedAt, SyncError: r.SyncError, CreatedAt: r.CreatedAt,
		}
	}
	return out, err
}

func (s *Service) Get(ctx context.Context, id uuid.UUID) (Source, error) {
	all, err := s.List(ctx)
	if err != nil {
		return Source{}, err
	}
	for _, src := range all {
		if src.ID == id {
			return src, nil
		}
	}
	return Source{}, core.ErrNotFound
}

// SourceIDs lists every source, for the worker's regular listing.
func (s *Service) SourceIDs(ctx context.Context) ([]uuid.UUID, error) {
	all, err := s.List(ctx)
	ids := make([]uuid.UUID, len(all))
	for i, src := range all {
		ids[i] = src.ID
	}
	return ids, err
}

// ---- The GitHub App (D33, D128) ----

// appConfigured: the GitHub App is configured, even where this process has no key (the server).
func (s *Service) appConfigured() bool { return s.appID != 0 }

// sameServer: two addresses are the same GitHub server.
func sameServer(a, b string) bool { return strings.TrimRight(a, "/") == strings.TrimRight(b, "/") }

// scopeKey is a place on a server, for matching the App's installations.
func scopeKey(server, scope string) string {
	return strings.ToLower(hostOf(server)) + " " + strings.ToLower(strings.Trim(scope, "/"))
}

// appInstallations are where the App is installed, remembered for five minutes so a sync of
// several sources asks GitHub once.
func (s *Service) appInstallations(ctx context.Context) ([]githubapp.Installation, error) {
	if s.app == nil {
		return nil, nil
	}
	s.mu.Lock()
	if s.installs != nil && time.Since(s.installsAt) < 5*time.Minute {
		cached := s.installs
		s.mu.Unlock()
		return cached, nil
	}
	s.mu.Unlock()
	ins, err := s.app.Installations(ctx)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.installs, s.installsAt = ins, time.Now()
	s.mu.Unlock()
	return ins, nil
}

// appCovered is where the App is installed, as the worker last listed it: server-scope keys.
func (s *Service) appCovered(ctx context.Context) map[string]bool {
	st := s.AppStatus(ctx)
	if st.Error != "" {
		return nil
	}
	server := st.Server
	if server == "" {
		server = s.appURL
	}
	out := make(map[string]bool, len(st.Installations))
	for _, in := range st.Installations {
		out[scopeKey(server, in.Org)] = true
	}
	return out
}

// SyncAppNow lets the worker list the App's installations now.
func (s *Service) SyncAppNow(ctx context.Context) error {
	if !s.appConfigured() {
		return core.Invalid("No GitHub App is configured.")
	}
	if s.queue == nil {
		return nil
	}
	return s.queue.EnqueueAppSync(ctx)
}

// SyncApp lists the App's installations and records what it sees (D128): the installations
// Settings shows, with the repositories the App listed there. It runs at every source listing.
func (s *Service) SyncApp(ctx context.Context) error {
	if s.app == nil {
		return nil
	}
	installs, err := s.appInstallations(ctx)
	if err != nil {
		_ = s.recordAppStatus(context.WithoutCancel(ctx), s.appURL, err.Error(), nil)
		return err
	}
	out := make([]AppInstallation, 0, len(installs))
	for _, in := range installs {
		a := AppInstallation{Org: in.Account, Kind: in.Type, Selection: in.RepositorySelection, HTMLURL: in.HTMLURL}
		if repos, err := s.app.InstallationRepos(ctx, in.ID); err == nil {
			a.Repos = len(repos)
		} else {
			a.Error = err.Error()
			s.log.Warn("github app: list an installation's repositories", "org", in.Account, "err", err)
		}
		out = append(out, a)
	}
	return s.recordAppStatus(ctx, s.app.Server(), "", out)
}

// recordAppStatus stores the App's listing, or its failure, for Settings (D128).
func (s *Service) recordAppStatus(ctx context.Context, server, appErr string, ins []AppInstallation) error {
	raw, err := json.Marshal(ins)
	if err != nil {
		raw = []byte("[]")
	}
	return s.q.UpsertAppStatus(ctx, dbq.UpsertAppStatusParams{Server: server, Error: appErr, Installations: raw})
}

// AppStatus is the GitHub App as Settings shows it (D128): configured or not, and the worker's
// last listing of its installations.
func (s *Service) AppStatus(ctx context.Context) AppStatus {
	st := AppStatus{Configured: s.appConfigured(), Server: s.appURL}
	row, err := s.q.GetAppStatus(ctx)
	if err != nil {
		return st // never listed; the server's own answer, Configured alone
	}
	if row.Server != "" {
		st.Server = row.Server
	}
	st.SyncedAt, st.Error = row.SyncedAt, row.Error
	_ = json.Unmarshal(row.Installations, &st.Installations)
	return st
}

// addList lists what a source would bring, for Add. Where the App covers it (same server, no
// token), nothing is checked now: the server has no App key, and the worker lists it through the
// App when the source is stored. Else: its repositories.
func (s *Service) addList(ctx context.Context, in Input) (remotes []Remote, viaApp bool, err error) {
	viaApp = in.Kind == "github" && s.appConfigured() && sameServer(in.URL, s.appURL) && in.Token == ""
	if !viaApp {
		remotes, err = s.listRemotes(ctx, in.Kind, in.URL, in.Scope, in.Token)
	}
	return remotes, viaApp, err
}

// listRemotes lists a source's repositories: through the App where it's configured on the same
// server and installed on the account (D128), else with the source's token. Where the App doesn't
// cover the account and there's no token, it says so instead of trying a public listing.
func (s *Service) listRemotes(ctx context.Context, kind, server, scope, token string) ([]Remote, error) {
	if kind == "github" && s.app != nil && sameServer(server, s.appURL) {
		notInstalled := false
		if installs, err := s.appInstallations(ctx); err == nil {
			if remotes, err := listGitHubViaApp(ctx, s.app, installs, scope); err == nil {
				return remotes, nil
			} else if !errors.Is(err, githubapp.ErrNotInstalled) {
				return nil, err
			} else {
				notInstalled = true // the App is on this server, but not on this account
			}
		}
		if notInstalled && token == "" {
			return nil, fmt.Errorf("the GitHub App isn't installed on %s, and there's no token", scope)
		}
	}
	return list(ctx, s.http, kind, server, scope, token)
}

// Result is what one listing changed.
type Result struct{ Added, Updated, Archived int }

// Sync lists a source's repositories and brings Zunft's in step with them.
func (s *Service) Sync(ctx context.Context, id uuid.UUID) (Result, error) {
	src, err := s.q.GetSource(ctx, id)
	if err != nil {
		return Result{}, notFound(err)
	}
	token, err := s.token(src.Token)
	if err == nil {
		var remotes []Remote
		if remotes, err = s.listRemotes(ctx, src.Kind, src.Url, src.Scope, token); err == nil {
			var res Result
			res, err = s.apply(ctx, src, remotes)
			if err == nil {
				_ = s.q.RecordSourceSync(ctx, dbq.RecordSourceSyncParams{ID: id})
				return res, nil
			}
		}
	}
	_ = s.q.RecordSourceSync(context.WithoutCancel(ctx), dbq.RecordSourceSyncParams{ID: id, SyncError: err.Error()})
	return Result{}, err
}

var repoName = regexp.MustCompile(`^[A-Za-z0-9._-]+(/[A-Za-z0-9._-]+)*$`)

// apply brings the source's repositories in step with what the server listed.
func (s *Service) apply(ctx context.Context, src dbq.Source, remotes []Remote) (Result, error) {
	existing, err := s.q.SourceRepos(ctx, &src.ID)
	if err != nil {
		return Result{}, err
	}
	byExt := map[string]dbq.Repo{}
	for _, r := range existing {
		byExt[r.ExternalID] = r
	}
	// The archived rows of removed sources, among the external ids this listing brings: a
	// repository whose source was removed comes back ("they come back if they reappear"), in its
	// row, not as a twin under a host-prefixed name.
	orphans, err := s.orphanTwins(ctx, remotes)
	if err != nil {
		return Result{}, err
	}
	listed := map[string]Remote{}
	failed := map[string]bool{}
	var res Result
	var fetch []uuid.UUID
	host := hostOf(src.Url)
	for _, rm := range remotes {
		listed[rm.ExternalID] = rm
		if rm.Archived || rm.Empty || !matches(src.Includes, src.Excludes, rm.Path) {
			continue
		}
		if err := s.checkRemote(rm.CloneURL); err != nil || !repoName.MatchString(rm.Path) {
			s.log.Warn("source: repository skipped", "source", src.Scope, "repo", rm.Path, "remote", rm.CloneURL)
			continue
		}
		branch := rm.DefaultBranch
		if branch == "" {
			branch = "main"
		}
		cur, known := byExt[rm.ExternalID]
		twin, twinFor := orphans[rm.ExternalID]
		revived := false
		switch {
		case known && cur.ArchivedAt == nil && twinFor && cur.ID != twin.ID:
			// The source holds this repository under a host-prefixed name, added by a Zunft that
			// couldn't bring its original row back when this source was set up again. The original
			// is back now: the prefixed row stays, archived, for its history.
			if err := s.q.DetachRepo(ctx, dbq.DetachRepoParams{ID: cur.ID, ArchivedReason: "Its original row came back."}); err != nil {
				return res, err
			}
			res.Archived++
			cur, known, revived = twin, true, true
		case !known && twinFor:
			// The repository's row, archived with its removed source, comes back under this one.
			cur, known, revived = twin, true, true
		}
		name := rm.Path
		if !known || cur.Name != name {
			// Two servers can have the same path: the second gets its server's name in front. A
			// name held by the row that's coming back isn't a conflict: it keeps it.
			if taken, err := s.q.RepoNameTaken(ctx, name); err != nil {
				return res, err
			} else if taken && !(revived && twin.Name == name) {
				name = host + "/" + rm.Path
			}
		}
		switch {
		case !known:
			r, err := s.q.InsertSourceRepo(ctx, dbq.InsertSourceRepoParams{
				Name: name, Remote: rm.CloneURL, DefaultBranch: branch, SourceID: &src.ID, ExternalID: rm.ExternalID,
			})
			if err != nil {
				s.log.Warn("source: add repository", "repo", name, "err", err)
				continue
			}
			res.Added++
			fetch = append(fetch, r.ID)
		case revived || cur.Name != name || cur.Remote != rm.CloneURL || cur.DefaultBranch != branch || cur.ArchivedAt != nil:
			if revived {
				if err := s.q.ReviveRepo(ctx, dbq.ReviveRepoParams{
					ID: cur.ID, Name: name, Remote: rm.CloneURL, DefaultBranch: branch,
					SourceID: &src.ID, ExternalID: rm.ExternalID,
				}); err != nil {
					s.log.Warn("source: bring back repository", "repo", name, "err", err)
					failed[rm.ExternalID] = true
					continue
				}
			} else if err := s.q.UpdateSourceRepo(ctx, dbq.UpdateSourceRepoParams{ID: cur.ID, Name: name, Remote: rm.CloneURL, DefaultBranch: branch}); err != nil {
				s.log.Warn("source: update repository", "repo", name, "err", err)
				// A listed repository whose update failed stays as it is; the next listing tries again.
				failed[rm.ExternalID] = true
				continue
			}
			res.Updated++
			fetch = append(fetch, cur.ID)
		}
		delete(byExt, rm.ExternalID)
	}
	// What's left wasn't listed, or is archived or filtered out now; a repository whose update
	// failed just now is none of those and waits for the next listing.
	for ext, r := range byExt {
		if r.ArchivedAt != nil || failed[ext] {
			continue
		}
		reason := "It's no longer in " + src.Scope + "."
		if rm, ok := listed[ext]; ok {
			switch {
			case rm.Archived:
				reason = "It's archived on " + host + "."
			case rm.Empty:
				reason = "It's empty."
			default:
				reason = "The source's filters leave it out."
			}
		}
		if err := s.q.ArchiveRepo(ctx, dbq.ArchiveRepoParams{ID: r.ID, ArchivedReason: reason}); err != nil {
			return res, err
		}
		res.Archived++
	}
	if res != (Result{}) {
		if err := core.WriteAudit(ctx, s.q, core.SystemActor(), "source.sync", src.ID.String(), map[string]any{
			"added": res.Added, "updated": res.Updated, "archived": res.Archived,
		}); err != nil {
			return res, err
		}
	}
	for _, id := range fetch {
		if err := s.queue.EnqueueRepoSync(ctx, id); err != nil {
			s.log.Warn("source: queue a repository's fetch", "repo", id, "err", err)
		}
	}
	return res, nil
}

// orphanTwins is, among the remotes' external ids, the archived rows of removed sources: the rows
// a repository's re-added source would otherwise leave shadowed under a host-prefixed name.
func (s *Service) orphanTwins(ctx context.Context, remotes []Remote) (map[string]dbq.Repo, error) {
	ids := make([]string, 0, len(remotes))
	for _, rm := range remotes {
		if rm.ExternalID != "" {
			ids = append(ids, rm.ExternalID)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := s.q.ArchivedOrphans(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make(map[string]dbq.Repo, len(rows))
	for _, r := range rows {
		out[r.ExternalID] = r
	}
	return out, nil
}

func (s *Service) checkRemote(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "https" && !(s.allowHTTP && u.Scheme == "http")) {
		return errors.New("not an https remote")
	}
	return nil
}

func hostOf(raw string) string {
	if u, err := url.Parse(raw); err == nil {
		return u.Hostname()
	}
	return raw
}

// matches: the path matches one of includes (or there are none) and none of excludes.
func matches(includes, excludes []string, p string) bool {
	in := len(includes) == 0
	for _, pat := range includes {
		if ok, _ := path.Match(pat, p); ok {
			in = true
		}
	}
	for _, pat := range excludes {
		if ok, _ := path.Match(pat, p); ok {
			return false
		}
	}
	return in
}

func (s *Service) token(sealed []byte) (string, error) {
	if sealed == nil {
		return "", nil
	}
	plain, err := s.box.Open(sealed)
	return string(plain), err
}

// Credential is a repository's credential for fetching and pushing: its source's token if it has
// one, its own token if it was added by hand, and none for a public repository.
func (s *Service) Credential(ctx context.Context, repo uuid.UUID) (gitauth.Credential, error) {
	row, err := s.q.RepoSourceToken(ctx, repo)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return gitauth.Credential{}, err
	}
	if err == nil {
		// A source's repositories are fetched with the source's token.
		token, err := s.token(row.Token)
		if err != nil {
			return gitauth.Credential{}, err
		}
		user := "x-access-token" // GitHub takes any user name with a token
		if row.Kind == "gitlab" {
			user = "oauth2"
		}
		return gitauth.Credential{Username: user, Token: token}, nil
	}
	// A repository added by hand is fetched with its own token, or anonymously if it has none.
	sealed, err := s.q.RepoOwnToken(ctx, repo)
	if errors.Is(err, pgx.ErrNoRows) {
		return gitauth.Credential{}, nil
	}
	if err != nil {
		return gitauth.Credential{}, err
	}
	token, err := s.token(sealed)
	if err != nil {
		return gitauth.Credential{}, err
	}
	if token == "" {
		return gitauth.Credential{}, nil
	}
	return gitauth.Credential{Username: "oauth2", Token: token}, nil
}

func notFound(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return core.ErrNotFound
	}
	return err
}
