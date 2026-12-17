// Package mcpserver is Zunft's MCP server. Engineers connect OpenCode with a personal
// token; the tools act as that person. Agent runs get their own, role-scoped tool sets later.
package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"zunft/internal/core"
	"zunft/internal/memory"
)

const instructions = `Zunft is the team's AI hub. Its memory holds what the team has learned about our services, repos and ways of working.
- Before you start a task, call search_memory with a few words about it.
- When you learn something worth remembering (a convention, a gotcha, how a service behaves), call propose_memory with one short fact that makes sense on its own.
- Facts are personal by default: only the user sees them. Use scope repo, team or global for knowledge the team should share; an engineer reviews those before agents rely on them.
- Never put secrets, credentials or personal data into memory.`

type server struct {
	core   *core.Core
	memory *memory.Service
	log    *slog.Logger
}

// Handler serves MCP over streamable HTTP. Every request needs a personal token
// (Authorization: Bearer zft_…).
func Handler(c *core.Core, mem *memory.Service, src *Sources, version string, log *slog.Logger) http.Handler {
	s := &server{core: c, memory: mem, log: log}
	srv := mcp.NewServer(&mcp.Implementation{Name: "zunft", Title: "Zunft", Version: version}, &mcp.ServerOptions{Instructions: instructions})
	addTool(srv, &mcp.Tool{
		Name:        "search_memory",
		Description: "Search the team's memory and your personal memory. Returns confirmed entries, best matches first.",
	}, s.search)
	addTool(srv, &mcp.Tool{
		Name:        "propose_memory",
		Description: "Store one fact. Personal facts (the default) are available immediately; shared facts (repo, team, global) require confirmation by an engineer.",
	}, s.propose)
	addTool(srv, &mcp.Tool{
		Name:        "get_memory",
		Description: "Get one memory with its source and review status.",
	}, s.get)
	addCatalogTools(srv, src, func(context.Context, *mcp.CallToolRequest, string, any, any, error) error { return nil })
	addRepoTools(srv, src, func(context.Context, *mcp.CallToolRequest, string, any, any, error) error { return nil })
	addJiraTools(srv, src, func(context.Context, *mcp.CallToolRequest, string, any, any, error) error { return nil })
	addCaseTools(srv, src, func(context.Context, *mcp.CallToolRequest, string, any, any, error) error { return nil })
	s.addBriefingTool(srv, src)
	s.addConsultTools(srv, src)
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil)
	return auth.RequireBearerToken(s.verify, nil)(h)
}

func (s *server) verify(ctx context.Context, token string, _ *http.Request) (*auth.TokenInfo, error) {
	u, expires, err := s.core.UserForToken(ctx, token)
	if errors.Is(err, core.ErrNotFound) {
		return nil, auth.ErrInvalidToken
	}
	if err != nil {
		s.log.Error("mcp: check token", "err", err)
		return nil, err
	}
	return &auth.TokenInfo{UserID: u.ID.String(), Expiration: expires, Extra: map[string]any{"user": u}}, nil
}

func userOf(req *mcp.CallToolRequest) (core.User, error) {
	if req.Extra != nil && req.Extra.TokenInfo != nil {
		if u, ok := req.Extra.TokenInfo.Extra["user"].(core.User); ok {
			return u, nil
		}
	}
	return core.User{}, errors.New("not authenticated")
}

// clientName is the MCP client's name, e.g. "opencode".
func clientName(req *mcp.CallToolRequest) string {
	if req.Session != nil {
		if p := req.Session.InitializeParams(); p != nil && p.ClientInfo != nil && p.ClientInfo.Name != "" {
			return p.ClientInfo.Name
		}
	}
	return "unknown client"
}

// userError turns domain errors into messages the model can act on.
func userError(err error) error {
	if ve, ok := errors.AsType[*core.ValidationError](err); ok {
		return errors.New(ve.Msg)
	}
	if fe, ok := errors.AsType[*core.ForbiddenError](err); ok {
		return errors.New(fe.Msg)
	}
	if errors.Is(err, core.ErrNotFound) {
		return errors.New("no such memory entry")
	}
	return err
}

type item struct {
	ID      string `json:"id"`
	Content string `json:"content"`
	Scope   string `json:"scope"`
	Repo    string `json:"repo,omitempty"`
	Status  string `json:"status"`
}

func itemOf(e memory.Entry) item {
	return item{ID: e.ID.String(), Content: e.Content, Scope: string(e.Scope), Repo: e.ScopeRef, Status: e.Status}
}

type searchIn struct {
	Query string `json:"query" jsonschema:"What to look for, in a few words"`
	Limit int    `json:"limit,omitempty" jsonschema:"At most this many entries (default 8, at most 20)"`
}

type entriesOut struct {
	Entries []item `json:"entries"`
	Note    string `json:"note,omitempty"`
}

func (s *server) search(ctx context.Context, req *mcp.CallToolRequest, in searchIn) (*mcp.CallToolResult, entriesOut, error) {
	u, err := userOf(req)
	if err != nil {
		return nil, entriesOut{}, err
	}
	limit := in.Limit
	if limit <= 0 {
		limit = 8
	}
	found, err := s.memory.Search(ctx, u, in.Query, "", min(limit, 20))
	if err != nil {
		return nil, entriesOut{}, userError(err)
	}
	res := entriesOut{Entries: make([]item, len(found))}
	for i, e := range found {
		res.Entries[i] = itemOf(e)
	}
	if len(found) == 0 {
		res.Note = "No results. Try different search terms."
	}
	return nil, res, nil
}

type proposeIn struct {
	Text  string `json:"text" jsonschema:"One short fact, written so it makes sense on its own"`
	Scope string `json:"scope,omitempty" jsonschema:"personal (default, only you see it), repo, team or global (shared after an engineer reviews it)"`
	Repo  string `json:"repo,omitempty" jsonschema:"The repo or service the fact is about; needed for scope repo"`
}

func (s *server) propose(ctx context.Context, req *mcp.CallToolRequest, in proposeIn) (*mcp.CallToolResult, entriesOut, error) {
	u, err := userOf(req)
	if err != nil {
		return nil, entriesOut{}, err
	}
	scope := memory.Scope(strings.ToLower(strings.TrimSpace(in.Scope)))
	var owner *core.User
	if scope == "" || scope == memory.Personal {
		scope, owner = memory.Personal, &u
	}
	stored, err := s.memory.Propose(ctx, core.UserActor(u), owner, memory.ProposeInput{
		Text: in.Text, Scope: scope, ScopeRef: in.Repo, Source: "MCP (" + clientName(req) + ")",
	})
	if err != nil {
		return nil, entriesOut{}, userError(err)
	}
	res := entriesOut{Entries: make([]item, len(stored))}
	for i, e := range stored {
		res.Entries[i] = itemOf(e)
	}
	switch {
	case len(stored) == 0:
		res.Note = "Nothing stored: the memory engine extracted no fact."
	case scope == memory.Personal:
		res.Note = "Stored in personal memory."
	default:
		res.Note = fmt.Sprintf("Proposed for scope %s. It requires confirmation by another engineer before agents use it.", scope)
	}
	return nil, res, nil
}

type getIn struct {
	ID string `json:"id" jsonschema:"The entry's id, from search_memory"`
}

type getOut struct {
	item
	Source     string `json:"source,omitempty"`
	ProposedBy string `json:"proposedBy"`
	CreatedAt  string `json:"createdAt"`
	ReviewedBy string `json:"reviewedBy,omitempty"`
}

func (s *server) get(ctx context.Context, req *mcp.CallToolRequest, in getIn) (*mcp.CallToolResult, getOut, error) {
	u, err := userOf(req)
	if err != nil {
		return nil, getOut{}, err
	}
	id, err := uuid.Parse(strings.TrimSpace(in.ID))
	if err != nil {
		return nil, getOut{}, errors.New("the id is not valid; take it from search_memory")
	}
	e, err := s.memory.Get(ctx, u, id)
	if err != nil {
		return nil, getOut{}, userError(err)
	}
	return nil, getOut{
		item: itemOf(e), Source: e.Source, ProposedBy: e.ProposedBy.Name,
		CreatedAt: e.CreatedAt.Format("2006-01-02"), ReviewedBy: e.ReviewedBy,
	}, nil
}
