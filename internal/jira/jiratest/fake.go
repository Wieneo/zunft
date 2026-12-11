// Package jiratest is a fake Jira Data Center for tests and development: the parts of the REST
// API (v2) Zunft reads, over projects held in memory, with a sample project to try Zunft with.
package jiratest

import (
	"encoding/json"
	"html"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Issue is an issue of the fake.
type Issue struct {
	ID, Key, Type, Status, Resolution, Priority, Summary, Description string
	// Category: new, indeterminate or done.
	Category           string
	Labels, Components []string
	Epic, Parent       string
	Assignee, Reporter string
	Links              []Link
	Comments           []Comment
	Created, Updated   time.Time
	Resolved           *time.Time
}

type Link struct {
	// Outward: as this issue reads it, e.g. "blocks"; Inward: "is blocked by".
	Outward, Inward string
	Key             string
	// In: the link points at this issue (it reads Inward).
	In bool
}

type Comment struct {
	Author  string
	Body    string
	Created time.Time
}

// Project is a project of the fake.
type Project struct {
	ID, Key, Name string
	Components    []string
	Issues        []Issue
}

// Server is the fake. Token is the only token it accepts; empty accepts any.
type Server struct {
	Token string

	mu       sync.Mutex
	projects map[string]*Project
	// Searches counts the search requests, for tests.
	Searches []string
}

// EpicField is the id of the Epic Link field in the fake.
const EpicField = "customfield_10008"

func New(token string, projects ...Project) *Server {
	s := &Server{Token: token, projects: map[string]*Project{}}
	for i := range projects {
		p := projects[i]
		s.projects[p.Key] = &p
	}
	return s
}

// Put adds or replaces an issue, as if someone changed it in Jira now.
func (s *Server) Put(project string, is Issue) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.projects[project]
	if is.Updated.IsZero() {
		is.Updated = time.Now()
	}
	for i := range p.Issues {
		if p.Issues[i].ID == is.ID {
			p.Issues[i] = is
			return
		}
	}
	p.Issues = append(p.Issues, is)
}

// Delete removes an issue.
func (s *Server) Delete(project, key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.projects[project]
	p.Issues = slices.DeleteFunc(p.Issues, func(is Issue) bool { return is.Key == key })
}

var (
	projectPath = regexp.MustCompile(`/rest/api/2/project/([^/]+)$`)
	jqlProject  = regexp.MustCompile(`project\s*=\s*"?([A-Z][A-Z0-9_]*)"?`)
	jqlUpdated  = regexp.MustCompile(`updated\s*>=\s*"?-(\d+)m"?`)
)

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// An issue's page, as people open it from Zunft: no token, plain HTML.
	if key, ok := strings.CutPrefix(r.URL.Path, "/browse/"); ok && r.Method == http.MethodGet {
		s.mu.Lock()
		is := s.find(key)
		var page string
		if is != nil {
			page = "<!doctype html><title>" + html.EscapeString(is.Key) + "</title><h1>" + html.EscapeString(is.Key+": "+is.Summary) +
				"</h1><p>" + html.EscapeString(is.Status) + "</p><pre style=\"white-space:pre-wrap\">" + html.EscapeString(is.Description) + "</pre>"
			for _, c := range is.Comments {
				page += "<p><b>" + html.EscapeString(c.Author) + "</b>: " + html.EscapeString(c.Body) + "</p>"
			}
		}
		s.mu.Unlock()
		if is == nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(page))
		return
	}
	auth := r.Header.Get("Authorization")
	if !strings.HasPrefix(auth, "Bearer ") || (s.Token != "" && auth != "Bearer "+s.Token) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"errorMessages": []string{"You are not authenticated."}})
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case r.Method != http.MethodGet:
		w.WriteHeader(http.StatusMethodNotAllowed)
	case strings.HasSuffix(r.URL.Path, "/rest/api/2/field"):
		writeJSON(w, http.StatusOK, []map[string]any{
			{"id": "summary", "name": "Summary", "custom": false, "schema": map[string]any{}},
			{"id": EpicField, "name": "Epic Link", "custom": true, "schema": map[string]any{"custom": "com.pyxis.greenhopper.jira:gh-epic-link"}},
		})
	case strings.HasSuffix(r.URL.Path, "/rest/api/2/search"):
		s.search(w, r)
	case projectPath.MatchString(r.URL.Path):
		key := projectPath.FindStringSubmatch(r.URL.Path)[1]
		p, ok := s.projects[key]
		if !ok {
			writeJSON(w, http.StatusNotFound, map[string]any{"errorMessages": []string{"No project could be found with key '" + key + "'."}})
			return
		}
		comps := []map[string]string{}
		for i, c := range p.Components {
			comps = append(comps, map[string]string{"id": strconv.Itoa(i + 1), "name": c})
		}
		writeJSON(w, http.StatusOK, map[string]any{"id": p.ID, "key": p.Key, "name": p.Name, "components": comps})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (s *Server) search(w http.ResponseWriter, r *http.Request) {
	jql := r.URL.Query().Get("jql")
	s.Searches = append(s.Searches, jql)
	m := jqlProject.FindStringSubmatch(jql)
	if m == nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"errorMessages": []string{"The fake needs project = KEY."}})
		return
	}
	p, ok := s.projects[m[1]]
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]any{"errorMessages": []string{"The value '" + m[1] + "' does not exist for the field 'project'."}})
		return
	}
	var since time.Time
	if u := jqlUpdated.FindStringSubmatch(jql); u != nil {
		n, _ := strconv.Atoi(u[1])
		since = time.Now().Add(-time.Duration(n) * time.Minute)
	}
	var found []Issue
	for _, is := range p.Issues {
		if !is.Updated.Before(since) {
			found = append(found, is)
		}
	}
	slices.SortFunc(found, func(a, b Issue) int {
		if c := a.Updated.Compare(b.Updated); c != 0 {
			return c
		}
		return strings.Compare(a.Key, b.Key)
	})
	start, _ := strconv.Atoi(r.URL.Query().Get("startAt"))
	max, _ := strconv.Atoi(r.URL.Query().Get("maxResults"))
	if max <= 0 {
		max = 50
	}
	page := []map[string]any{}
	for i := start; i < len(found) && i < start+max; i++ {
		page = append(page, s.render(found[i]))
	}
	writeJSON(w, http.StatusOK, map[string]any{"startAt": start, "maxResults": max, "total": len(found), "issues": page})
}

const jiraTime = "2006-01-02T15:04:05.000-0700"

func (s *Server) find(key string) *Issue {
	for _, p := range s.projects {
		for i := range p.Issues {
			if p.Issues[i].Key == key {
				return &p.Issues[i]
			}
		}
	}
	return nil
}

func (s *Server) render(is Issue) map[string]any {
	named := func(v string) any {
		if v == "" {
			return nil
		}
		return map[string]string{"name": v}
	}
	person := func(v string) any {
		if v == "" {
			return nil
		}
		return map[string]string{"displayName": v}
	}
	comps := []map[string]string{}
	for _, c := range is.Components {
		comps = append(comps, map[string]string{"name": c})
	}
	links := []map[string]any{}
	for _, l := range is.Links {
		other := map[string]any{"key": l.Key, "fields": map[string]any{"summary": "", "status": map[string]string{"name": ""}}}
		if o := s.find(l.Key); o != nil {
			other["fields"] = map[string]any{"summary": o.Summary, "status": map[string]string{"name": o.Status}}
		}
		link := map[string]any{"type": map[string]string{"name": "Link", "inward": l.Inward, "outward": l.Outward}}
		if l.In {
			link["inwardIssue"] = other
		} else {
			link["outwardIssue"] = other
		}
		links = append(links, link)
	}
	comments := []map[string]any{}
	for _, c := range is.Comments {
		comments = append(comments, map[string]any{"author": map[string]string{"displayName": c.Author}, "body": c.Body, "created": c.Created.Format(jiraTime)})
	}
	var resolved any
	if is.Resolved != nil {
		resolved = is.Resolved.Format(jiraTime)
	}
	labels := is.Labels
	if labels == nil {
		labels = []string{}
	}
	fields := map[string]any{
		"summary":        is.Summary,
		"description":    is.Description,
		"issuetype":      named(is.Type),
		"status":         map[string]any{"name": is.Status, "statusCategory": map[string]string{"key": is.Category}},
		"resolution":     named(is.Resolution),
		"priority":       named(is.Priority),
		"labels":         labels,
		"components":     comps,
		"assignee":       person(is.Assignee),
		"reporter":       person(is.Reporter),
		"created":        is.Created.Format(jiraTime),
		"updated":        is.Updated.Format(jiraTime),
		"resolutiondate": resolved,
		"issuelinks":     links,
		"comment":        map[string]any{"comments": comments, "total": len(comments), "maxResults": len(comments)},
		EpicField:        nil,
	}
	if is.Epic != "" {
		fields[EpicField] = is.Epic
	}
	if is.Parent != "" {
		fields["parent"] = map[string]string{"key": is.Parent}
	}
	return map[string]any{"id": is.ID, "key": is.Key, "fields": fields}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
