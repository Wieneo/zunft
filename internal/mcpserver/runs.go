package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"zunft/internal/agents"
	"zunft/internal/architect"
	"zunft/internal/audit"
	"zunft/internal/compactor"
	"zunft/internal/core"
	"zunft/internal/dependencies"
	"zunft/internal/engineer"
	"zunft/internal/enum"
	"zunft/internal/indexer"
	"zunft/internal/memory"
	"zunft/internal/qa"
	"zunft/internal/runs"
)

// shownAsMarkdown ends the description of every tool whose texts people read in the UI, which
// renders them as Markdown (D121): unquoted, a name like __init__ or a pattern like *.go would
// come out as bold or italic text.
const shownAsMarkdown = " People read your texts rendered as Markdown: put names from the code in backticks, use a short list for several points, and no headings. A title is shown as plain text, so it takes no backticks."

const runInstructions = `Zunft is the team's AI hub, and you are one of its agents, working on one task.
- search_memory finds what the team has learned and confirmed about our services, repos and ways of working. Use it before you start.
- propose_memory suggests a fact for the team's shared memory; an engineer confirms it before agents use it. At most 3 of your facts wait for a decision at a time; propose only durable, non-obvious facts that summaries don't already hold. Never put secrets or personal data into memory.
- refute_memory disputes a confirmed memory you believe is wrong, and may say what should replace it. The memory keeps serving until an engineer decides; same limit as proposals.
- Your sandbox has no internet. request_dependencies installs dependencies it lacks.
- Finish by calling your submit tool exactly once.`

type runServer struct {
	runs      *runs.Service
	indexer   *indexer.Service
	audit     *audit.Service
	compactor *compactor.Service
	architect *architect.Service
	engineer  *engineer.Service
	qa        *qa.Service
	deps      *dependencies.Service
	memory    *memory.Service
	web       *WebTools
	src       *Sources
	log       *slog.Logger
}

// RunHandler serves MCP to agent runs, on the internal port. Every request needs the run's
// token; the tools act for the run, never for a person. Each kind of run sees its own tools to
// report and submit with.
func RunHandler(ag agents.Set, mem *memory.Service, webTools *WebTools, src *Sources, version string, log *slog.Logger) http.Handler {
	s := &runServer{runs: ag.Runs, indexer: ag.Indexer, audit: ag.Audit, compactor: ag.Compactor, architect: ag.Architect, engineer: ag.Engineer, qa: ag.QA, deps: ag.Dependencies, memory: mem, web: webTools, src: src, log: log}
	servers := map[runs.Kind]*mcp.Server{}
	for _, kind := range runs.Kinds() {
		servers[kind] = s.server(version, kind)
	}
	h := mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		if info := auth.TokenInfoFromContext(r.Context()); info != nil {
			if run, ok := info.Extra["run"].(runs.Run); ok {
				return servers[run.Kind()]
			}
		}
		return nil
	}, &mcp.StreamableHTTPOptions{
		// The SDK refuses requests that arrive over loopback with another Host header, against
		// DNS rebinding from browsers. On a laptop, runs come through the Docker gateway exactly
		// like that (Host: run-gateway:8071). Every request here carries a run's token, checked
		// before this handler, which a browser never has.
		DisableLocalhostProtection: true,
	})
	return auth.RequireBearerToken(s.verify, nil)(h)
}

// server is the MCP server for runs of a kind: the tools every run has, and the kind's own.
func (s *runServer) server(version string, kind runs.Kind) *mcp.Server {
	srv := mcp.NewServer(&mcp.Implementation{Name: "zunft", Title: "Zunft", Version: version}, &mcp.ServerOptions{Instructions: runInstructions})
	addTool(srv, &mcp.Tool{
		Name:        "search_memory",
		Description: "Search the team's confirmed memory. Returns the best matches first.",
	}, s.search)
	addTool(srv, &mcp.Tool{
		Name:        "get_memory",
		Description: "Get one memory with its source.",
	}, s.get)
	addTool(srv, &mcp.Tool{
		Name:        "propose_memory",
		Description: "Propose one fact for the team's shared memory: scope repo (this repository, the default), team or global. An engineer confirms it before agents use it.",
	}, s.propose)
	addTool(srv, &mcp.Tool{
		Name:        "refute_memory",
		Description: "Dispute a confirmed memory you believe is wrong: its id (from search_memory), why it's wrong, and, when you can, the fact that should replace it. The memory keeps serving until an engineer acks or rejects your refusal.",
	}, s.refute)
	s.addWebTools(srv)
	s.addDependencyTool(srv)
	addCatalogTools(srv, s.src, func(ctx context.Context, req *mcp.CallToolRequest, tool string, in, out any, err error) error {
		run, rerr := s.runOf(ctx, req)
		if rerr != nil {
			return rerr
		}
		s.record(ctx, run, tool, in, out, err)
		return nil
	})
	addRepoTools(srv, s.src, func(ctx context.Context, req *mcp.CallToolRequest, tool string, in, out any, err error) error {
		run, rerr := s.runOf(ctx, req)
		if rerr != nil {
			return rerr
		}
		s.record(ctx, run, tool, in, out, err)
		return nil
	})
	addJiraTools(srv, s.src, func(ctx context.Context, req *mcp.CallToolRequest, tool string, in, out any, err error) error {
		run, rerr := s.runOf(ctx, req)
		if rerr != nil {
			return rerr
		}
		s.record(ctx, run, tool, in, out, err)
		return nil
	})
	addCaseTools(srv, s.src, func(ctx context.Context, req *mcp.CallToolRequest, tool string, in, out any, err error) error {
		run, rerr := s.runOf(ctx, req)
		if rerr != nil {
			return rerr
		}
		s.record(ctx, run, tool, in, out, err)
		return nil
	})
	if add, ok := s.resultTools()[kind]; ok {
		add(srv)
	}
	return srv
}

// resultTools adds, per kind of run, the tools its agent reports and submits with. A test checks
// that every kind has an entry: a run without a submit tool could never finish.
func (s *runServer) resultTools() map[runs.Kind]func(*mcp.Server) {
	review := func(srv *mcp.Server) {
		addTool(srv, &mcp.Tool{
			Name:        "submit_review",
			Description: "Submit your review of the change. Call it exactly once, when you're done; it ends your task. Errors say what to fix." + shownAsMarkdown,
			InputSchema: qa.ReviewInputSchema,
		}, s.submitReview)
	}
	return map[runs.Kind]func(*mcp.Server){
		runs.KindSummary: func(srv *mcp.Server) {
			addTool(srv, &mcp.Tool{
				Name:        "submit_summary",
				Description: "Submit your summary of the repository. Call it exactly once, when you're done; it ends your task. Errors say what to fix.",
				InputSchema: indexer.SummaryInputSchema,
			}, s.submitSummary)
		},
		runs.KindAudit: s.addAuditTools,
		runs.KindFindingCheck: func(srv *mcp.Server) {
			addTool(srv, &mcp.Tool{
				Name:        "submit_check",
				Description: "Say whether the finding still holds. Call it exactly once, when you're done; it ends your task. Errors say what to fix." + shownAsMarkdown,
			}, s.submitCheck)
		},
		runs.KindCompaction:   s.addCompactorTools,
		runs.KindReview:       review,
		runs.KindChangeReview: review,
		runs.KindDesign: func(srv *mcp.Server) {
			addTool(srv, &mcp.Tool{
				Name:        "submit_design",
				Description: "Submit your design: options with the evidence in the code each rests on, the one you recommend, the risks and the tickets. Call it exactly once, when you're done; it ends your task. Errors say what to fix." + shownAsMarkdown,
				InputSchema: architect.DesignInputSchema,
			}, s.submitDesign)
		},
		runs.KindTicket: func(srv *mcp.Server) {
			addTool(srv, &mcp.Tool{
				Name:        "submit_result",
				Description: "Submit your result once you've committed your change, or ask a question instead if the task is unclear. Name in elsewhere what another repository must change for yours to work; you change only your own. Call it exactly once; it ends your task. Errors say what to fix." + shownAsMarkdown,
			}, s.submitResult)
		},
	}
}

func (s *runServer) verify(ctx context.Context, token string, _ *http.Request) (*auth.TokenInfo, error) {
	run, err := s.runs.ActiveRunForToken(ctx, token)
	if errors.Is(err, core.ErrNotFound) {
		return nil, auth.ErrInvalidToken
	}
	if err != nil {
		return nil, err
	}
	return &auth.TokenInfo{UserID: "run:" + run.ID.String(), Expiration: run.Deadline, Extra: map[string]any{"run": run}}, nil
}

// runOf returns the run the request belongs to, read fresh so a cancelled run stops at once.
func (s *runServer) runOf(ctx context.Context, req *mcp.CallToolRequest) (runs.Run, error) {
	if req.Extra != nil && req.Extra.TokenInfo != nil {
		if r, ok := req.Extra.TokenInfo.Extra["run"].(runs.Run); ok {
			fresh, err := s.runs.Run(ctx, r.ID)
			if err != nil {
				return runs.Run{}, err
			}
			if !fresh.Active() {
				return runs.Run{}, errors.New("this run has ended")
			}
			return fresh, nil
		}
	}
	return runs.Run{}, errors.New("not authenticated")
}

// record adds the tool call to the run's transcript.
func (s *runServer) record(ctx context.Context, run runs.Run, tool string, in any, out any, err error) {
	result := ""
	if err != nil {
		result = err.Error()
	} else if b, e := json.Marshal(out); e == nil {
		result = string(b)
		if len(result) > 4000 {
			result = result[:4000] + "…"
		}
	}
	s.runs.Tool(ctx, run.ID, tool, in, result, err != nil)
}

func (s *runServer) search(ctx context.Context, req *mcp.CallToolRequest, in searchIn) (*mcp.CallToolResult, entriesOut, error) {
	run, err := s.runOf(ctx, req)
	if err != nil {
		return nil, entriesOut{}, err
	}
	limit := in.Limit
	if limit <= 0 {
		limit = 8
	}
	// No viewer: agents see confirmed shared memory only, never anyone's personal entries.
	found, err := s.memory.Search(ctx, core.User{}, in.Query, "", min(limit, 20))
	res := entriesOut{Entries: make([]item, len(found))}
	for i, e := range found {
		res.Entries[i] = itemOf(e)
	}
	if err == nil && len(found) == 0 {
		res.Note = "No results. Try different search terms."
	}
	s.record(ctx, run, "search_memory", in, res, err)
	return nil, res, userError(err)
}

func (s *runServer) get(ctx context.Context, req *mcp.CallToolRequest, in getIn) (*mcp.CallToolResult, getOut, error) {
	run, err := s.runOf(ctx, req)
	if err != nil {
		return nil, getOut{}, err
	}
	var out getOut
	id, err := uuid.Parse(strings.TrimSpace(in.ID))
	if err != nil {
		err = errors.New("the id is not valid; take it from search_memory")
	} else {
		var e memory.Entry
		e, err = s.memory.Get(ctx, core.User{}, id)
		if err == nil {
			out = getOut{item: itemOf(e), Source: e.Source, ProposedBy: e.ProposedBy.Name, CreatedAt: e.CreatedAt.Format("2006-01-02")}
		}
	}
	s.record(ctx, run, "get_memory", in, out, err)
	return nil, out, userError(err)
}

type runProposeIn struct {
	Text  string `json:"text" jsonschema:"One short fact, written so it makes sense on its own"`
	Scope string `json:"scope,omitempty" jsonschema:"repo (default: this repository), team or global"`
}

func (s *runServer) propose(ctx context.Context, req *mcp.CallToolRequest, in runProposeIn) (*mcp.CallToolResult, entriesOut, error) {
	run, err := s.runOf(ctx, req)
	if err != nil {
		return nil, entriesOut{}, err
	}
	var res entriesOut
	scope := memory.Scope(strings.ToLower(strings.TrimSpace(in.Scope)))
	if scope == "" {
		scope = memory.Repo
	}
	if scope == memory.Personal {
		err = errors.New("agents propose shared memory only: scope repo, team or global")
	} else if left, err2 := s.ackItemsLeft(ctx, run); err2 != nil {
		err = err2
	} else if left <= 0 {
		err = ackCapErr()
	} else {
		var repo runs.Repo
		repo, err = s.runs.Repo(ctx, run.RepoID)
		if err == nil {
			var stored []memory.Entry
			stored, err = s.memory.Propose(ctx, run.Actor(), nil, memory.ProposeInput{
				Text: in.Text, Scope: scope, ScopeRef: repo.Name, Source: run.Actor().Name,
			})
			res.Entries = make([]item, len(stored))
			for i, e := range stored {
				res.Entries[i] = itemOf(e)
			}
			if err == nil {
				res.Note = "Proposed. An engineer confirms it before agents use it."
			}
		}
	}
	s.record(ctx, run, "propose_memory", in, res, err)
	return nil, res, userError(err)
}

type runRefuteIn struct {
	ID         string `json:"id" jsonschema:"The memory's id, as search_memory and get_memory return it"`
	Claim      string `json:"claim" jsonschema:"Why the memory is wrong, in a few words"`
	Correction string `json:"correction,omitempty" jsonschema:"The fact that should replace it, when you can say one"`
}

type refuteOut struct {
	Status string `json:"status"`
	Note   string `json:"note"`
}

func (s *runServer) refute(ctx context.Context, req *mcp.CallToolRequest, in runRefuteIn) (*mcp.CallToolResult, refuteOut, error) {
	run, err := s.runOf(ctx, req)
	if err != nil {
		return nil, refuteOut{}, err
	}
	var out refuteOut
	id, err := uuid.Parse(strings.TrimSpace(in.ID))
	if err != nil {
		err = errors.New("the id is not valid; take it from search_memory or get_memory")
	} else if left, err2 := s.ackItemsLeft(ctx, run); err2 != nil {
		err = err2
	} else if left <= 0 {
		err = ackCapErr()
	} else {
		var r memory.Refusal
		r, err = s.memory.Refuse(ctx, run.Actor(), id, in.Claim, in.Correction)
		if err == nil {
			out = refuteOut{Status: r.Status, Note: "The memory keeps serving until an engineer acks or rejects your refusal."}
		}
	}
	s.record(ctx, run, "refute_memory", in, out, err)
	return nil, out, userError(err)
}

// runAckCap is how many of a run's proposals and refusals may wait for an engineer at once:
// the confirmation queue stays small enough for an engineer to read each item.
const runAckCap = 3

func (s *runServer) ackItemsLeft(ctx context.Context, run runs.Run) (int, error) {
	n, err := s.memory.Outstanding(ctx, run.Actor())
	if err != nil {
		return 0, err
	}
	return runAckCap - n, nil
}

func ackCapErr() error {
	return fmt.Errorf("at most %d of your proposals and refusals may wait for an engineer at a time; keep the most useful, and propose again once one is decided", runAckCap)
}

type submitOut struct {
	Note string `json:"note"`
}

func (s *runServer) submitSummary(ctx context.Context, req *mcp.CallToolRequest, raw indexer.RawSummaryInput) (*mcp.CallToolResult, submitOut, error) {
	run, err := s.runOf(ctx, req)
	if err != nil {
		return nil, submitOut{}, err
	}
	var out submitOut
	f, err := indexer.DecodeSummary(raw)
	if err == nil {
		_, err = s.indexer.SubmitSummary(ctx, run, f)
	}
	if errors.Is(err, runs.ErrAlreadySubmitted) {
		err = errors.New("you submitted the summary already; your task is done")
	}
	if err == nil {
		out.Note = "Summary submitted. Your task is done: stop now."
	}
	s.record(ctx, run, "submit_summary", raw, out, err)
	return nil, out, userError(err)
}

func (s *runServer) submitReview(ctx context.Context, req *mcp.CallToolRequest, raw qa.RawReviewInput) (*mcp.CallToolResult, submitOut, error) {
	run, err := s.runOf(ctx, req)
	if err != nil {
		return nil, submitOut{}, err
	}
	var out submitOut
	in, err := qa.DecodeReviewInput(raw)
	if err == nil {
		_, err = s.qa.SubmitReview(ctx, run, in)
	}
	if errors.Is(err, runs.ErrAlreadySubmitted) {
		err = errors.New("you submitted your review already; your task is done")
	}
	if err == nil {
		out.Note = "Review submitted. Your task is done: stop now."
	}
	s.record(ctx, run, "submit_review", raw, out, err)
	return nil, out, userError(err)
}

func (s *runServer) submitCheck(ctx context.Context, req *mcp.CallToolRequest, in audit.FindingCheckInput) (*mcp.CallToolResult, submitOut, error) {
	run, err := s.runOf(ctx, req)
	if err != nil {
		return nil, submitOut{}, err
	}
	var out submitOut
	_, err = s.audit.SubmitFindingCheck(ctx, run, in)
	if errors.Is(err, runs.ErrAlreadySubmitted) {
		err = errors.New("you submitted the check already; your task is done")
	}
	if err == nil {
		out.Note = "Check submitted. Your task is done: stop now."
	}
	s.record(ctx, run, "submit_check", in, out, err)
	return nil, out, userError(err)
}

func (s *runServer) submitDesign(ctx context.Context, req *mcp.CallToolRequest, raw architect.RawDesignInput) (*mcp.CallToolResult, submitOut, error) {
	run, err := s.runOf(ctx, req)
	if err != nil {
		return nil, submitOut{}, err
	}
	var out submitOut
	in, err := architect.DecodeDesignInput(raw)
	if err == nil {
		_, err = s.architect.SubmitDesign(ctx, run, in)
	}
	if errors.Is(err, runs.ErrAlreadySubmitted) {
		err = errors.New("you submitted your design already; your task is done")
	}
	if err == nil {
		out.Note = "Design submitted. Zunft checks your evidence, then an engineer decides. Your task is done: stop now."
	}
	s.record(ctx, run, "submit_design", raw, out, err)
	return nil, out, userError(err)
}

func (s *runServer) submitResult(ctx context.Context, req *mcp.CallToolRequest, in engineer.ResultInput) (*mcp.CallToolResult, submitOut, error) {
	run, err := s.runOf(ctx, req)
	if err != nil {
		return nil, submitOut{}, err
	}
	var out submitOut
	cs, err := s.engineer.SubmitResult(ctx, run, in)
	if errors.Is(err, runs.ErrAlreadySubmitted) {
		err = errors.New("you submitted your result already; your task is done")
	}
	if err == nil {
		out.Note = "Result submitted. Zunft packs your commits on this branch as a change set for an engineer to review. Your task is done: stop now."
		if cs.Status == enum.ChangeSetPaused {
			out.Note = "Result submitted. Your change waits for an engineer's decision on the dependencies you asked for; Zunft continues the task in a new run once they decided. Your task is done: stop now."
		}
		if len(in.Elsewhere) > 0 {
			out.Note += " What you named in elsewhere goes to the Architect, who plans it as a task of its own."
		}
		if cs.Status == enum.ChangeSetQuestion {
			out.Note = "Question submitted. Zunft keeps your commits; once an engineer answers, a new run continues the task from them, with the answer. Your task is done: stop now."
		}
	}
	s.record(ctx, run, "submit_result", in, out, err)
	return nil, out, userError(err)
}
