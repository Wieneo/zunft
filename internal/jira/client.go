package jira

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// client reads a Jira Data Center server's REST API (v2) with a personal access token. Zunft
// needs only a small part of it (D39): a project, the fields, and the issue search.
type client struct {
	http  *http.Client
	base  string
	token string
}

// remoteProject is what Jira says about a project.
type remoteProject struct {
	ID         string `json:"id"`
	Key        string `json:"key"`
	Name       string `json:"name"`
	Components []struct {
		Name string `json:"name"`
	} `json:"components"`
}

func (c *client) get(ctx context.Context, path string, query url.Values, out any) error {
	u := c.base + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.token)
	res, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("Jira doesn't answer: %w", err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 64<<20))
	switch {
	case res.StatusCode == http.StatusUnauthorized:
		return errors.New("Jira doesn't accept the token (401)")
	case res.StatusCode == http.StatusForbidden:
		return errors.New("the token's account may not do this (403)")
	case res.StatusCode == http.StatusGone:
		return errors.New("Jira no longer offers " + path + " (410); Zunft reads Jira Data Center, not Jira Cloud")
	case res.StatusCode != http.StatusOK:
		return fmt.Errorf("Jira answered %d: %s", res.StatusCode, jiraMessage(body))
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("Jira's answer isn't readable: %w", err)
	}
	return nil
}

// jiraMessage is the error Jira gives, or the start of the body.
func jiraMessage(body []byte) string {
	var e struct {
		ErrorMessages []string          `json:"errorMessages"`
		Errors        map[string]string `json:"errors"`
	}
	if json.Unmarshal(body, &e) == nil {
		msgs := e.ErrorMessages
		for _, m := range e.Errors {
			msgs = append(msgs, m)
		}
		if len(msgs) > 0 {
			return strings.Join(msgs, "; ")
		}
	}
	s := strings.TrimSpace(string(body))
	if len(s) > 200 {
		s = s[:200] + "…"
	}
	return s
}

func (c *client) project(ctx context.Context, key string) (remoteProject, error) {
	var p remoteProject
	err := c.get(ctx, "/rest/api/2/project/"+url.PathEscape(key), nil, &p)
	if err != nil && strings.Contains(err.Error(), "answered 404") {
		return p, fmt.Errorf("Jira has no project %s, or the token's account can't see it", key)
	}
	return p, err
}

// epicField finds the id of the Epic IssueLink field (Jira Software), which differs between servers.
func (c *client) epicField(ctx context.Context) (string, error) {
	var fields []struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Schema struct {
			Custom string `json:"custom"`
		} `json:"schema"`
	}
	if err := c.get(ctx, "/rest/api/2/field", nil, &fields); err != nil {
		return "", err
	}
	for _, f := range fields {
		if f.Schema.Custom == "com.pyxis.greenhopper.jira:gh-epic-link" || f.Name == "Epic IssueLink" {
			return f.ID, nil
		}
	}
	return "", nil
}

// remoteIssue is an issue as the search returns it, with the fields Zunft asks for.
type remoteIssue struct {
	ID     string                     `json:"id"`
	Key    string                     `json:"key"`
	Fields map[string]json.RawMessage `json:"fields"`
}

var issueFields = []string{
	"summary", "description", "issuetype", "status", "resolution", "priority", "labels", "components",
	"assignee", "reporter", "created", "updated", "resolutiondate", "parent", "issuelinks", "comment",
}

// search returns one page of the issues the JQL finds.
func (c *client) search(ctx context.Context, jql string, startAt, max int, fields []string) ([]remoteIssue, int, error) {
	var page struct {
		Total  int           `json:"total"`
		Issues []remoteIssue `json:"issues"`
	}
	q := url.Values{
		"jql": {jql}, "startAt": {strconv.Itoa(startAt)}, "maxResults": {strconv.Itoa(max)},
		"fields": {strings.Join(fields, ",")}, "validateQuery": {"strict"},
	}
	if err := c.get(ctx, "/rest/api/2/search", q, &page); err != nil {
		return nil, 0, err
	}
	return page.Issues, page.Total, nil
}

// Jira's timestamps: 2026-01-12T10:21:33.000+0100.
const jiraTime = "2006-01-02T15:04:05.000-0700"

func parseTime(raw json.RawMessage) *time.Time {
	var s string
	if json.Unmarshal(raw, &s) != nil || s == "" {
		return nil
	}
	for _, layout := range []string{jiraTime, time.RFC3339Nano, "2006-01-02T15:04:05-0700"} {
		if t, err := time.Parse(layout, s); err == nil {
			return &t
		}
	}
	return nil
}

// IssueLink is a link from an issue to another.
type IssueLink struct {
	Type    string `json:"type" doc:"How they relate, as the issue reads it: blocks, is blocked by, relates to"`
	Key     string `json:"key"`
	Summary string `json:"summary"`
	Status  string `json:"status"`
}

// IssueComment is a comment on an issue.
type IssueComment struct {
	Author  string    `json:"author"`
	Created time.Time `json:"created"`
	Body    string    `json:"body"`
}

// Limits on what Zunft keeps of an issue.
const (
	maxDescription = 20000
	maxComments    = 50
	maxComment     = 4000
)

// fields are an issue's fields as Zunft keeps them.
type fields struct {
	JiraID, Key, Type, Status, Category, Resolution, Priority, Summary, Description string
	Labels, Components                                                              []string
	Epic, Parent, Assignee, Reporter                                                string
	Links                                                                           []IssueLink
	Comments                                                                        []IssueComment
	Created, Updated                                                                time.Time
	Resolved                                                                        *time.Time
}

func (r remoteIssue) fields(epicField string) fields {
	f := fields{JiraID: r.ID, Key: r.Key, Labels: []string{}, Components: []string{}, Links: []IssueLink{}, Comments: []IssueComment{}}
	str := func(name string) string {
		var s string
		_ = json.Unmarshal(r.Fields[name], &s)
		return s
	}
	named := func(name, attr string) string {
		var m map[string]any
		if json.Unmarshal(r.Fields[name], &m) != nil {
			return ""
		}
		s, _ := m[attr].(string)
		return s
	}
	f.Summary = str("summary")
	f.Description = clip(str("description"), maxDescription)
	f.Type = named("issuetype", "name")
	f.Resolution = named("resolution", "name")
	f.Priority = named("priority", "name")
	f.Assignee = named("assignee", "displayName")
	f.Reporter = named("reporter", "displayName")
	f.Parent = named("parent", "key")
	if epicField != "" {
		f.Epic = str(epicField)
	}
	var status struct {
		Name     string `json:"name"`
		Category struct {
			Key string `json:"key"`
		} `json:"statusCategory"`
	}
	_ = json.Unmarshal(r.Fields["status"], &status)
	f.Status, f.Category = status.Name, status.Category.Key
	_ = json.Unmarshal(r.Fields["labels"], &f.Labels)
	if f.Labels == nil {
		f.Labels = []string{}
	}
	var comps []struct {
		Name string `json:"name"`
	}
	_ = json.Unmarshal(r.Fields["components"], &comps)
	for _, c := range comps {
		f.Components = append(f.Components, c.Name)
	}
	if t := parseTime(r.Fields["created"]); t != nil {
		f.Created = *t
	}
	if t := parseTime(r.Fields["updated"]); t != nil {
		f.Updated = *t
	}
	f.Resolved = parseTime(r.Fields["resolutiondate"])
	if f.Updated.IsZero() {
		f.Updated = f.Created
	}

	type linked struct {
		Key    string `json:"key"`
		Fields struct {
			Summary string `json:"summary"`
			Status  struct {
				Name string `json:"name"`
			} `json:"status"`
		} `json:"fields"`
	}
	var links []struct {
		Type struct {
			Inward  string `json:"inward"`
			Outward string `json:"outward"`
		} `json:"type"`
		Inward  *linked `json:"inwardIssue"`
		Outward *linked `json:"outwardIssue"`
	}
	_ = json.Unmarshal(r.Fields["issuelinks"], &links)
	for _, l := range links {
		typ, other := l.Type.Outward, l.Outward
		if other == nil {
			typ, other = l.Type.Inward, l.Inward
		}
		if other != nil {
			f.Links = append(f.Links, IssueLink{Type: typ, Key: other.Key, Summary: other.Fields.Summary, Status: other.Fields.Status.Name})
		}
	}

	var comment struct {
		Comments []struct {
			Author struct {
				DisplayName string `json:"displayName"`
			} `json:"author"`
			Body    string          `json:"body"`
			Created json.RawMessage `json:"created"`
		} `json:"comments"`
	}
	_ = json.Unmarshal(r.Fields["comment"], &comment)
	all := comment.Comments
	if len(all) > maxComments {
		all = all[len(all)-maxComments:]
	}
	for _, c := range all {
		cm := IssueComment{Author: c.Author.DisplayName, Body: clip(c.Body, maxComment)}
		if t := parseTime(c.Created); t != nil {
			cm.Created = *t
		}
		f.Comments = append(f.Comments, cm)
	}
	return f
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && !utf8Start(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

func utf8Start(b byte) bool { return b&0xC0 != 0x80 }
