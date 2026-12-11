// Package jira reads projects on a Jira Data Center (D15, D39, D77 step 9d). An engineer
// connects a project in the UI with the service account's personal access token, stored
// encrypted; the worker polls it every 5 minutes for issues updated since (Jira may not send
// webhooks, D16) and lists all of them once a day, to notice deleted and moved ones. The issues
// are derived state: searchable by agents and engineers, and read for knowledge worth keeping.
package jira

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"zunft/internal/core"
	"zunft/internal/db/dbq"
	"zunft/internal/secretbox"
)

type Project struct {
	ID         uuid.UUID   `json:"id"`
	URL        string      `json:"url" doc:"The Jira server, e.g. https://jira.example.com"`
	Key        string      `json:"key" doc:"The project's key, e.g. PAY"`
	Name       string      `json:"name"`
	Components []string    `json:"components"`
	TokenHint  string      `json:"tokenHint" doc:"The token's last characters, to recognise it"`
	LearnFrom  *time.Time  `json:"learnFrom" doc:"Issues finished since then are read for knowledge worth keeping; null: none"`
	Learn      LearnStatus `json:"learn"`
	Issues     int         `json:"issues"`
	Done       int         `json:"done" doc:"Issues in a done status"`
	SyncedAt   *time.Time  `json:"syncedAt"`
	SyncError  string      `json:"syncError"`
	CreatedAt  time.Time   `json:"createdAt"`
}

type Input struct {
	URL, Key, Token string
	LearnFrom       *time.Time
}

// Queue starts the worker's poll of a project.
type Queue interface {
	EnqueueJiraSync(ctx context.Context, id uuid.UUID) error
}

type Config struct {
	Box   *secretbox.Box
	Queue Queue
	// AllowHTTP permits http servers, for development only.
	AllowHTTP bool
	// HTTP is the client for Jira; nil for a default with a timeout.
	HTTP *http.Client
}

type Service struct {
	pool      *pgxpool.Pool
	q         *dbq.Queries
	box       *secretbox.Box
	http      *http.Client
	queue     Queue
	allowHTTP bool
	log       *slog.Logger
}

func New(pool *pgxpool.Pool, c Config, log *slog.Logger) *Service {
	h := c.HTTP
	if h == nil {
		h = &http.Client{Timeout: time.Minute}
	}
	return &Service{pool: pool, q: dbq.New(pool), box: c.Box, http: h, queue: c.Queue, allowHTTP: c.AllowHTTP, log: log}
}

var keyPattern = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,49}$`)

func (s *Service) clean(in *Input) error {
	in.URL = strings.TrimRight(strings.TrimSpace(in.URL), "/")
	in.Key = strings.ToUpper(strings.TrimSpace(in.Key))
	in.Token = strings.TrimSpace(in.Token)
	u, err := url.Parse(in.URL)
	switch {
	case err != nil || u.Host == "" || (u.Scheme != "https" && !(s.allowHTTP && u.Scheme == "http")):
		return core.Invalid("The server must be an https address, e.g. https://jira.example.com.")
	case !keyPattern.MatchString(in.Key):
		return core.Invalid("Name the project by its key, e.g. PAY.")
	case in.Token == "":
		return core.Invalid("A personal access token is required.")
	}
	return nil
}

func hint(token string) string {
	if len(token) <= 8 {
		return ""
	}
	return "…" + token[len(token)-4:]
}

// Add stores a project after checking that the token can read it, then lets the worker poll it.
func (s *Service) Add(ctx context.Context, by core.User, in Input) (Project, error) {
	if err := s.clean(&in); err != nil {
		return Project{}, err
	}
	c := &client{http: s.http, base: in.URL, token: in.Token}
	rp, err := c.project(ctx, in.Key)
	if err != nil {
		return Project{}, core.Invalid("Zunft can't read the project: " + err.Error() + ".")
	}
	if _, _, err := c.search(ctx, jqlProject(in.Key), 0, 1, []string{"updated"}); err != nil {
		return Project{}, core.Invalid("Zunft can't search the project's issues: " + err.Error() + ".")
	}
	epic, err := c.epicField(ctx)
	if err != nil {
		s.log.Warn("jira: no Epic IssueLink field", "project", in.Key, "err", err)
	}
	sealed, err := s.box.Seal([]byte(in.Token))
	if err != nil {
		return Project{}, core.Invalid("Zunft can't store tokens: " + err.Error())
	}
	var p dbq.JiraProject
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		p, err = q.InsertJiraProject(ctx, dbq.InsertJiraProjectParams{
			Url: in.URL, ProjectKey: in.Key, Name: rp.Name, Components: componentNames(rp), Token: sealed,
			TokenHint: hint(in.Token), LearnFrom: in.LearnFrom, EpicField: epic, CreatedBy: &by.ID,
		})
		if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok && pgErr.Code == "23505" {
			return core.Invalid("This project is connected already.")
		}
		if err != nil {
			return err
		}
		return core.WriteAudit(ctx, q, core.UserActor(by), "jira.add", p.ID.String(), map[string]any{
			"url": in.URL, "project": in.Key, "learnFrom": in.LearnFrom,
		})
	})
	if err != nil {
		return Project{}, err
	}
	s.syncSoon(ctx, p.ID)
	return s.Get(ctx, p.ID)
}

func componentNames(rp remoteProject) []string {
	out := []string{}
	for _, c := range rp.Components {
		out = append(out, c.Name)
	}
	return out
}

// Update replaces a project's token (when token isn't nil) and when its issues are read for
// knowledge (when setLearnFrom; learnFrom nil: none).
func (s *Service) Update(ctx context.Context, by core.User, id uuid.UUID, token *string, setLearnFrom bool, learnFrom *time.Time) (Project, error) {
	p, err := s.q.GetJiraProject(ctx, id)
	if err != nil {
		return Project{}, notFound(err)
	}
	var sealed []byte
	if token != nil {
		in := Input{URL: p.Url, Key: p.ProjectKey, Token: *token}
		if err := s.clean(&in); err != nil {
			return Project{}, err
		}
		if _, err := (&client{http: s.http, base: p.Url, token: in.Token}).project(ctx, p.ProjectKey); err != nil {
			return Project{}, core.Invalid("Zunft can't read the project with this token: " + err.Error() + ".")
		}
		if sealed, err = s.box.Seal([]byte(in.Token)); err != nil {
			return Project{}, core.Invalid("Zunft can't store tokens: " + err.Error())
		}
		*token = in.Token
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		if token != nil {
			if err := q.UpdateJiraProjectToken(ctx, dbq.UpdateJiraProjectTokenParams{ID: id, Token: sealed, TokenHint: hint(*token)}); err != nil {
				return err
			}
		}
		if setLearnFrom {
			if err := q.UpdateJiraProjectLearnFrom(ctx, dbq.UpdateJiraProjectLearnFromParams{ID: id, LearnFrom: learnFrom}); err != nil {
				return err
			}
		}
		detail := map[string]any{"token": token != nil}
		if setLearnFrom {
			detail["learnFrom"] = learnFrom
		}
		return core.WriteAudit(ctx, q, core.UserActor(by), "jira.update", id.String(), detail)
	})
	if err != nil {
		return Project{}, err
	}
	if token != nil {
		s.syncSoon(ctx, id)
	}
	return s.Get(ctx, id)
}

// Remove disconnects a project and forgets its issues.
func (s *Service) Remove(ctx context.Context, by core.User, id uuid.UUID) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		n, err := q.DeleteJiraProject(ctx, id)
		if err != nil {
			return err
		}
		if n == 0 {
			return core.ErrNotFound
		}
		return core.WriteAudit(ctx, q, core.UserActor(by), "jira.remove", id.String(), nil)
	})
}

// SyncNow lets the worker poll a project now.
func (s *Service) SyncNow(ctx context.Context, id uuid.UUID) error {
	if _, err := s.q.GetJiraProject(ctx, id); err != nil {
		return notFound(err)
	}
	return s.queue.EnqueueJiraSync(ctx, id)
}

func (s *Service) syncSoon(ctx context.Context, id uuid.UUID) {
	if s.queue == nil {
		return
	}
	if err := s.queue.EnqueueJiraSync(ctx, id); err != nil {
		s.log.Warn("jira: queue a poll", "project", id, "err", err)
	}
}

func (s *Service) List(ctx context.Context) ([]Project, error) {
	rows, err := s.q.ListJiraProjects(ctx)
	out := make([]Project, len(rows))
	for i, r := range rows {
		out[i] = Project{
			ID: r.ID, URL: r.Url, Key: r.ProjectKey, Name: r.Name, Components: r.Components, TokenHint: r.TokenHint,
			LearnFrom: r.LearnFrom, Issues: int(r.IssueCount), Done: int(r.DoneCount), SyncedAt: r.SyncedAt,
			SyncError: r.SyncError, CreatedAt: r.CreatedAt,
			Learn: LearnStatus{Finished: int(r.LearnableCount), Read: int(r.LearnedCount), Proposed: int(r.FactsCount)},
		}
	}
	return out, err
}

func (s *Service) Get(ctx context.Context, id uuid.UUID) (Project, error) {
	all, err := s.List(ctx)
	if err != nil {
		return Project{}, err
	}
	for _, p := range all {
		if p.ID == id {
			return p, nil
		}
	}
	return Project{}, core.ErrNotFound
}

// ProjectIDs lists every project, for the worker's regular poll.
func (s *Service) ProjectIDs(ctx context.Context) ([]uuid.UUID, error) {
	all, err := s.List(ctx)
	ids := make([]uuid.UUID, len(all))
	for i, p := range all {
		ids[i] = p.ID
	}
	return ids, err
}

// Result is what one poll changed.
type Result struct {
	Updated, Deleted int
	Full             bool
}

// ReconcileEvery is how often a poll lists all of a project's issues instead of the updated ones.
const ReconcileEvery = 24 * time.Hour

const pageSize = 100

func jqlProject(key string) string { return fmt.Sprintf("project = %q", key) }

// Sync polls a project: the issues updated since the last poll (with a margin for clock skew),
// or all of them once a day, when issues deleted or moved away are dropped.
func (s *Service) Sync(ctx context.Context, id uuid.UUID) (Result, error) {
	p, err := s.q.GetJiraProject(ctx, id)
	if err != nil {
		return Result{}, notFound(err)
	}
	full := p.Cursor == nil || p.ReconciledAt == nil || time.Since(*p.ReconciledAt) > ReconcileEvery
	res, cursor, err := s.sync(ctx, p, full)
	rec := dbq.RecordJiraSyncParams{ID: id, Cursor: cursor, Reconciled: full}
	if err != nil {
		rec.SyncError = err.Error()
	}
	if rerr := s.q.RecordJiraSync(context.WithoutCancel(ctx), rec); rerr != nil && err == nil {
		err = rerr
	}
	return res, err
}

func (s *Service) sync(ctx context.Context, p dbq.JiraProject, full bool) (Result, *time.Time, error) {
	token, err := s.box.Open(p.Token)
	if err != nil {
		return Result{}, nil, fmt.Errorf("the token can't be read: %w", err)
	}
	c := &client{http: s.http, base: p.Url, token: string(token)}
	rp, err := c.project(ctx, p.ProjectKey)
	if err != nil {
		return Result{}, nil, err
	}
	epic, err := c.epicField(ctx)
	if err != nil {
		epic = p.EpicField
	}
	if err := s.q.UpdateJiraProjectInfo(ctx, dbq.UpdateJiraProjectInfoParams{ID: p.ID, Name: rp.Name, Components: componentNames(rp), EpicField: epic}); err != nil {
		return Result{}, nil, err
	}

	jql := jqlProject(p.ProjectKey)
	if !full {
		// Relative to Jira's clock, so neither time zones nor clock skew lose an update: the
		// minutes since the newest update seen, and five more.
		minutes := int(math.Ceil(time.Since(*p.Cursor).Minutes())) + 5
		jql += fmt.Sprintf(" AND updated >= -%dm", minutes)
	}
	jql += " ORDER BY updated ASC, key ASC"
	fieldList := issueFields
	if epic != "" {
		fieldList = append(append([]string{}, issueFields...), epic)
	}
	var res Result
	res.Full = full
	var cursor *time.Time
	seen := []string{}
	for start := 0; ; {
		issues, total, err := c.search(ctx, jql, start, pageSize, fieldList)
		if err != nil {
			return res, cursor, err
		}
		for _, ri := range issues {
			f := ri.fields(epic)
			if err := s.store(ctx, p.ID, f); err != nil {
				return res, cursor, err
			}
			seen = append(seen, f.JiraID)
			res.Updated++
			if cursor == nil || f.Updated.After(*cursor) {
				u := f.Updated
				cursor = &u
			}
		}
		start += len(issues)
		if len(issues) == 0 || start >= total {
			break
		}
	}
	if full {
		n, err := s.q.DeleteJiraIssuesExcept(ctx, dbq.DeleteJiraIssuesExceptParams{ProjectID: p.ID, Keep: seen})
		if err != nil {
			return res, cursor, err
		}
		res.Deleted = int(n)
		if cursor == nil {
			now := time.Now()
			cursor = &now
		}
	}
	return res, cursor, nil
}

func (s *Service) store(ctx context.Context, project uuid.UUID, f fields) error {
	links, _ := json.Marshal(f.Links)
	comments, _ := json.Marshal(f.Comments)
	var text strings.Builder
	for _, c := range f.Comments {
		text.WriteString(c.Body)
		text.WriteString("\n")
	}
	return s.q.UpsertJiraIssue(ctx, dbq.UpsertJiraIssueParams{
		ProjectID: project, JiraID: f.JiraID, Key: f.Key, Type: f.Type, Status: f.Status, StatusCategory: f.Category,
		Resolution: f.Resolution, Priority: f.Priority, Summary: f.Summary, Description: f.Description,
		Labels: f.Labels, Components: f.Components, EpicKey: f.Epic, ParentKey: f.Parent, Assignee: f.Assignee,
		Reporter: f.Reporter, Links: links, Comments: comments, CommentsText: clip(text.String(), 100000),
		CreatedAt: f.Created, UpdatedAt: f.Updated, ResolvedAt: f.Resolved,
	})
}

// Hit is an issue that matches a search.
type Hit struct {
	Key            string     `json:"key"`
	URL            string     `json:"url"`
	Type           string     `json:"type"`
	Status         string     `json:"status"`
	StatusCategory string     `json:"statusCategory" enum:"new,indeterminate,done,"`
	Summary        string     `json:"summary"`
	Snippet        string     `json:"snippet,omitempty" doc:"Where the words occur in its description or comments"`
	Updated        time.Time  `json:"updated"`
	Resolved       *time.Time `json:"resolved,omitempty"`
}

func browse(base, key string) string { return strings.TrimRight(base, "/") + "/browse/" + key }

// Search finds issues by their words, or by key; without words, the newest updated. project
// limits it to one project.
func (s *Service) Search(ctx context.Context, query string, project *uuid.UUID, limit int) ([]Hit, error) {
	rows, err := s.q.SearchJiraIssues(ctx, dbq.SearchJiraIssuesParams{Query: strings.TrimSpace(query), ProjectID: project, MaxRows: int32(limit)})
	out := make([]Hit, len(rows))
	for i, r := range rows {
		snippet := strings.Join(strings.Fields(r.Snippet), " ")
		if strings.TrimSpace(query) == "" {
			snippet = ""
		}
		out[i] = Hit{
			Key: r.Key, URL: browse(r.ProjectUrl, r.Key), Type: r.Type, Status: r.Status, StatusCategory: r.StatusCategory,
			Summary: r.Summary, Snippet: snippet, Updated: r.UpdatedAt, Resolved: r.ResolvedAt,
		}
	}
	return out, err
}

// Issue is an issue as Zunft keeps it.
type Issue struct {
	Key            string         `json:"key"`
	URL            string         `json:"url"`
	Project        string         `json:"project"`
	Type           string         `json:"type"`
	Status         string         `json:"status"`
	StatusCategory string         `json:"statusCategory"`
	Resolution     string         `json:"resolution,omitempty"`
	Priority       string         `json:"priority,omitempty"`
	Summary        string         `json:"summary"`
	Description    string         `json:"description"`
	Labels         []string       `json:"labels"`
	Components     []string       `json:"components"`
	Epic           string         `json:"epic,omitempty"`
	Parent         string         `json:"parent,omitempty"`
	Assignee       string         `json:"assignee,omitempty"`
	Reporter       string         `json:"reporter,omitempty"`
	Links          []IssueLink    `json:"links"`
	Comments       []IssueComment `json:"comments"`
	Created        time.Time      `json:"created"`
	Updated        time.Time      `json:"updated"`
	Resolved       *time.Time     `json:"resolved,omitempty"`
	Learned        *time.Time     `json:"learned,omitempty" doc:"When Zunft read it for knowledge worth keeping"`
}

// Issue returns an issue by its key.
func (s *Service) Issue(ctx context.Context, key string) (Issue, error) {
	r, err := s.q.GetJiraIssue(ctx, strings.ToUpper(strings.TrimSpace(key)))
	if err != nil {
		return Issue{}, notFound(err)
	}
	return issueFrom(r), nil
}

func issueFrom(r dbq.GetJiraIssueRow) Issue {
	is := Issue{
		Key: r.Key, URL: browse(r.ProjectUrl, r.Key), Project: r.ProjectKey, Type: r.Type, Status: r.Status,
		StatusCategory: r.StatusCategory, Resolution: r.Resolution, Priority: r.Priority, Summary: r.Summary,
		Description: r.Description, Labels: r.Labels, Components: r.Components, Epic: r.EpicKey, Parent: r.ParentKey,
		Assignee: r.Assignee, Reporter: r.Reporter, Links: []IssueLink{}, Comments: []IssueComment{},
		Created: r.CreatedAt, Updated: r.UpdatedAt, Resolved: r.ResolvedAt, Learned: r.LearnedAt,
	}
	_ = json.Unmarshal(r.Links, &is.Links)
	_ = json.Unmarshal(r.Comments, &is.Comments)
	return is
}

// Text is the issue as Markdown for agents, its description and comments cut to fit limit
// characters (the newest comments kept).
func (is Issue) Text(limit int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s: %s\n", is.Key, is.Summary)
	meta := []string{is.Type, is.Status}
	if is.Resolution != "" {
		meta = append(meta, "resolution "+is.Resolution)
	}
	if is.Priority != "" {
		meta = append(meta, "priority "+is.Priority)
	}
	fmt.Fprintf(&b, "%s · created %s · updated %s", strings.Join(nonEmpty(meta), " · "), is.Created.Format("2006-01-02"), is.Updated.Format("2006-01-02"))
	if is.Resolved != nil {
		fmt.Fprintf(&b, " · resolved %s", is.Resolved.Format("2006-01-02"))
	}
	b.WriteString("\n")
	if len(is.Components) > 0 {
		fmt.Fprintf(&b, "Components: %s\n", strings.Join(is.Components, ", "))
	}
	if len(is.Labels) > 0 {
		fmt.Fprintf(&b, "Labels: %s\n", strings.Join(is.Labels, ", "))
	}
	if is.Epic != "" {
		fmt.Fprintf(&b, "Epic: %s\n", is.Epic)
	}
	if is.Parent != "" {
		fmt.Fprintf(&b, "Parent: %s\n", is.Parent)
	}
	if is.Assignee != "" {
		fmt.Fprintf(&b, "Assignee: %s\n", is.Assignee)
	}
	for _, l := range is.Links {
		fmt.Fprintf(&b, "Link: %s %s (%s, %s)\n", l.Type, l.Key, l.Summary, l.Status)
	}
	head := b.String()
	room := max(limit-len(head), 500)
	desc := strings.TrimSpace(is.Description)
	if desc == "" {
		desc = "(no description)"
	}
	desc = clip(desc, room*2/3)
	var tail strings.Builder
	used := len(desc)
	var comments []string
	for i := len(is.Comments) - 1; i >= 0; i-- {
		c := is.Comments[i]
		s := fmt.Sprintf("\n- %s, %s: %s", c.Author, c.Created.Format("2006-01-02"), strings.TrimSpace(c.Body))
		if used+len(s) > room {
			if len(comments) == 0 {
				comments = append(comments, clip(s, room-used))
			}
			break
		}
		used += len(s)
		comments = append(comments, s)
	}
	if n := len(is.Comments) - len(comments); n > 0 {
		fmt.Fprintf(&tail, "\n(%d older comments left out)", n)
	}
	for i := len(comments) - 1; i >= 0; i-- {
		tail.WriteString(comments[i])
	}
	out := head + "\nDescription:\n" + desc + "\n"
	if len(is.Comments) > 0 {
		out += "\nComments:" + tail.String() + "\n"
	}
	return out
}

func nonEmpty(ss []string) []string {
	out := ss[:0:0]
	for _, s := range ss {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

// Ref is a short line about an issue, for briefings.
type Ref struct {
	Key, Summary, Status, Category, Type string
}

// Refs returns the issues with these keys that Zunft has.
func (s *Service) Refs(ctx context.Context, keys []string) ([]Ref, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	rows, err := s.q.JiraIssuesByKeys(ctx, keys)
	out := make([]Ref, len(rows))
	for i, r := range rows {
		out[i] = Ref{Key: r.Key, Summary: r.Summary, Status: r.Status, Category: r.StatusCategory, Type: r.Type}
	}
	return out, err
}

// issueKey finds Jira keys in text: PAY-123.
var issueKey = regexp.MustCompile(`\b[A-Z][A-Z0-9_]{1,49}-[1-9][0-9]*\b`)

// KeysIn returns the issue keys a text mentions, each once, in order.
func KeysIn(texts ...string) []string {
	seen := map[string]bool{}
	var out []string
	for _, t := range texts {
		for _, k := range issueKey.FindAllString(t, -1) {
			if !seen[k] {
				seen[k] = true
				out = append(out, k)
			}
		}
	}
	return out
}

func notFound(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return core.ErrNotFound
	}
	return err
}

// MaxMentioned is how many issues a briefing carries in full; it names the others.
const MaxMentioned = 3

// Mentioned returns the issues Zunft has whose keys the texts mention, at most MaxMentioned, in
// the order they're mentioned; and the keys of the others it has.
func (s *Service) Mentioned(ctx context.Context, texts ...string) ([]Issue, []string, error) {
	var full []Issue
	var more []string
	for _, k := range KeysIn(texts...) {
		is, err := s.Issue(ctx, k)
		if errors.Is(err, core.ErrNotFound) {
			continue
		}
		if err != nil {
			return full, more, err
		}
		if len(full) < MaxMentioned {
			full = append(full, is)
		} else {
			more = append(more, is.Key)
		}
	}
	return full, more, nil
}

// Connected reports whether any Jira project is connected: only then do briefings point agents
// at search_jira.
func (s *Service) Connected(ctx context.Context) (bool, error) {
	all, err := s.q.ListJiraNames(ctx)
	return len(all) > 0, err
}
