package runs

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zunft/internal/core"
	"zunft/internal/db/dbq"
	"zunft/internal/enum"
)

// The agents' roles, as runs, settings and the API name them.
const (
	RoleIndexer   = "indexer"
	RoleAuditor   = "auditor"
	RoleCompactor = "compactor"
	RoleArchitect = "architect"
	RoleEngineer  = "engineer"
	RoleQA        = "qa"
)

// Role is one of Zunft's agents.
type Role struct {
	ID   string
	Name string // as people read it
}

// Roles lists the agents, in the order work passes through them.
var Roles = []Role{
	{RoleIndexer, "Indexer"}, {RoleAuditor, "Auditor"}, {RoleCompactor, "Compactor"},
	{RoleArchitect, "Architect"}, {RoleEngineer, "Engineer"}, {RoleQA, "QA"},
}

// RoleName is a role as people read it; one Zunft doesn't know keeps its ID.
func RoleName(id string) string {
	for _, r := range Roles {
		if r.ID == id {
			return r.Name
		}
	}
	return id
}

// HarnessOCR runs open-code-review natively (D134): the ocr CLI drives its own agent, calls the
// model through Zunft's proxy, and the runner hands its findings to Zunft. The default harness
// "opencode" runs an agent instead.
const HarnessOCR = "ocr"

// Kind is what a run does. A role can do several kinds of work: the Auditor audits a repository
// and checks one finding again; QA reviews a person's change and one of Zunft's own.
//
// What Zunft knows about a kind is in one place each: here its role, prompt, limits and
// briefing (kinds); in mcpserver the tools its runs get; in worker what follows when one ends.
// A test in each of those packages checks that its table names every kind, so a new kind is a
// new entry in each of the three, and nothing else has to know about it.
type Kind string

const (
	// KindSummary: the Indexer summarises a repository (D77).
	KindSummary Kind = "summary"
	// KindAudit: the Auditor reports what's wrong in a repository (D81).
	KindAudit Kind = "audit"
	// KindFindingCheck: the Auditor checks one finding again once its case's work is done (D104).
	KindFindingCheck Kind = "finding-check"
	// KindCompaction: the Compactor checks open findings against related repositories (D90).
	KindCompaction Kind = "compaction"
	// KindDesign: the Architect plans a case (D103).
	KindDesign Kind = "design"
	// KindReview: QA reviews a review request, whole or as a part of a split review.
	KindReview Kind = "review"
	// KindChangeReview: QA reviews one of Zunft's own change sets before the ack (D102).
	KindChangeReview Kind = "change-review"
	// KindTicket: the Engineer implements a ticket.
	KindTicket Kind = "ticket"
)

// Kind says what the run does, from its role and what it's attached to. It's empty for a run
// Zunft can't place, which no code path creates.
func (r Run) Kind() Kind {
	switch r.Role {
	case RoleIndexer:
		return KindSummary
	case RoleAuditor:
		if r.FindingCheckID != nil {
			return KindFindingCheck
		}
		return KindAudit
	case RoleCompactor:
		return KindCompaction
	case RoleArchitect:
		return KindDesign
	case RoleQA:
		switch {
		case r.ChangeSetID != nil:
			return KindChangeReview
		case r.ReviewRequestID != nil:
			return KindReview
		}
	case RoleEngineer:
		if r.WorkItemID != nil {
			return KindTicket
		}
	}
	return ""
}

// kindInfo is what Zunft knows about a kind of run before any package handles it.
type kindInfo struct {
	role string
	// prompt is the template the run's prompt is made from, in roles/. A brief may pick another
	// (a part of a split review, its synthesis).
	prompt string
	// submit is the tool a run of the kind hands its result in with, as Zunft's MCP server names
	// it. An agent that writes the tool's arguments as its answer instead of calling it has its
	// answer taken as the call (D115).
	submit string
	// reminder is what the runner tells an agent that stopped without submitting: which tool to
	// call, with an example. %[1]s is the prefix the harness gives Zunft's tools.
	reminder string
	// writes: the run changes files. The others get no file-editing tools.
	writes bool
	// reads: the run may read the repositories directly related to its own (D91).
	reads bool
	// issues: the briefing carries the Jira issues its task mentions.
	issues bool
	// limits are a run's token budget and its working time.
	limits func(Config) (tokens int, work time.Duration)
}

// kinds holds every kind of run. What a kind's runs work on and what their briefings say comes
// from the package of the agent that does them (Work).
var kinds = map[Kind]kindInfo{
	KindSummary: {
		role: RoleIndexer, prompt: "indexer.md", submit: "submit_summary",
		reminder: `You haven't submitted the summary yet. Call the %[1]ssubmit_summary tool now, once. Its arguments look like this: {"purpose": "What the repository is for, in 2 to 4 sentences.", "kind": "service", "languages": ["Go"], "build": "make build", "test": "go test ./...", "structure": [{"path": "cmd/api", "description": "the server's main"}], "offers": ["HTTP API /v1/invoices"], "uses": ["Postgres"], "services": [{"name": "billing-api", "workloads": ["payments/Deployment/billing-api"], "images": ["ghcr.io/example-org/billing-api"], "evidence": ["deploy/billing.yaml"]}], "connections": [{"to": "payments/ledger", "kind": "calls", "path": "deploy/billing.yaml", "line": 14, "quote": "http://ledger.payments.svc:8080", "note": "LEDGER_URL points at the ledger service."}], "unmatched": []}. Lists are lists of strings, except structure, services, connections and unmatched.`,
		limits:   func(c Config) (int, time.Duration) { return c.SummaryTokenBudget, c.SummaryTimeout },
	},
	KindAudit: {
		role: RoleAuditor, prompt: "auditor.md", submit: "submit_audit",
		reminder: `You haven't submitted the audit yet. Report each problem you found with %[1]sreport_finding if you haven't, then call the %[1]ssubmit_audit tool now, once. Its arguments look like this: {"note": "What you looked at, and what you didn't get to."}.`,
		limits:   func(c Config) (int, time.Duration) { return c.AuditTokenBudget, c.AuditTimeout },
	},
	KindFindingCheck: {
		role: RoleAuditor, prompt: "auditor-check.md", submit: "submit_check",
		reminder: `You haven't said yet whether the finding still holds. Call the %[1]ssubmit_check tool now, once. Its arguments look like this: {"holds": false, "reason": "The handler checks the signature before parsing (internal/webhooks/handler.go:44)."}, or, when it still holds: {"holds": true, "reason": "Why it still holds.", "path": "internal/webhooks/handler.go", "line": 42, "quote": "body, _ := io.ReadAll(r.Body)"}.`,
		limits:   func(c Config) (int, time.Duration) { return c.TokenBudget, c.AuditTimeout },
	},
	KindCompaction: {
		role: RoleCompactor, prompt: "compactor.md", submit: "submit_compaction",
		reminder: `You haven't submitted the check yet. Judge each finding with %[1]sjudge_finding if you haven't, then call the %[1]ssubmit_compaction tool now, once. Its arguments look like this: {"note": "Which repositories you read, and what you couldn't check."}.`,
		limits:   func(c Config) (int, time.Duration) { return c.CompactorTokenBudget, c.CompactorTimeout },
	},
	KindDesign: {
		role: RoleArchitect, prompt: "architect.md", submit: "submit_design", reads: true, issues: true,
		reminder: `You haven't submitted the design yet. Call the %[1]ssubmit_design tool now, once. Its arguments look like this: {"summary": "The problem and what you recommend.", "options": [{"title": "Verify in billing-api", "approach": "What changes where.", "pros": ["…"], "cons": ["…"], "evidence": [{"repo": "billing-api", "path": "internal/webhooks/handler.go", "line": 42, "quote": "func (h *Handler) Receive(", "note": "where webhooks come in"}]}], "recommended": 0, "risks": ["…"], "tickets": [{"title": "Verify webhook signatures", "repo": "billing-api", "description": "What the Engineer changes.", "done": ["Unsigned webhooks get a 401"]}]}.`,
		limits:   func(c Config) (int, time.Duration) { return c.TokenBudget, c.ArchitectTimeout },
	},
	KindReview: {
		role: RoleQA, prompt: "qa.md", submit: "submit_review", reads: true, issues: true,
		reminder: qaReminder,
		limits:   func(c Config) (int, time.Duration) { return c.TokenBudget, c.QATimeout },
	},
	KindChangeReview: {
		role: RoleQA, prompt: "qa-change.md", submit: "submit_review", reads: true, issues: true,
		reminder: qaReminder,
		limits:   func(c Config) (int, time.Duration) { return c.TokenBudget, c.QATimeout },
	},
	KindTicket: {
		role: RoleEngineer, prompt: "engineer.md", submit: "submit_result", writes: true, reads: true, issues: true,
		reminder: `You haven't submitted your result yet. Commit your change (git add -A && git commit -m "…"), then call the %[1]ssubmit_result tool now, once. Its arguments look like this: {"summary": "What you changed and why, and how you tested it."}. If the ticket is unclear, add "question": "What an engineer should decide." If another repository must change for your change to work, add "elsewhere": [{"repo": "its-name", "change": "What must change there."}]`,
		limits:   func(c Config) (int, time.Duration) { return c.TokenBudget, c.EngineerTimeout },
	},
}

const qaReminder = `You haven't submitted your review yet. Call the %[1]ssubmit_review tool now, once. Its arguments look like this: {"verdict": "comment", "summary": "What the change does and your main points.", "comments": [{"path": "stats/stats.go", "line": 12, "severity": "major", "body": "What to change and why."}], "missingTests": ["Median with an empty slice"]}. comments is a list, and line is one number.`

// Kinds lists every kind of run, for the tables other packages keep per kind.
func Kinds() []Kind {
	return []Kind{KindSummary, KindAudit, KindFindingCheck, KindCompaction, KindDesign, KindReview, KindChangeReview, KindTicket}
}

// Role is the agent that does runs of the kind.
func (k Kind) Role() string { return kinds[k].role }

// SubmitTool is the tool a run of the kind hands its result in with.
func (k Kind) SubmitTool() string { return kinds[k].submit }

// Work is what an agent's package does for the runs of a kind. The package registers it with
// Handle when its service is made, so this package needs to know none of them.
type Work struct {
	// Change is what the run works on: the commit it starts from and the head of the change it
	// looks at. A run that looks at one commit has both the same. Nil: the repository's default
	// branch as it is now.
	Change func(ctx context.Context, run Run, repo Repo) (base, head string, err error)
	// Brief writes the kind's part of the briefing: its title, the prompt's variables, and
	// whatever else its runner needs.
	Brief func(ctx context.Context, run Run, repo Repo, d *Draft) error
	// Again starts an ended run's work again for a person, as the run's page offers. Nil: it
	// can't be started again from there.
	Again func(ctx context.Context, by core.User, run Run) (RetryResult, error)
	// Uploads reports whether a run that has submitted still has to upload what it made. Nil:
	// runs of the kind upload nothing.
	Uploads func(ctx context.Context, run Run) (bool, error)
}

// Draft is a briefing being written: the briefing, the variables of its prompt, and the template
// the prompt is made from.
type Draft struct {
	*Briefing
	Vars   map[string]string
	Prompt string
}

// Handle registers what a kind's package does for its runs. Every kind needs one before the
// first run of it starts; Unhandled names those still missing.
func (s *Service) Handle(k Kind, w Work) { s.work[k] = w }

// Unhandled lists the kinds no package handles, for the test of how Zunft is put together.
func (s *Service) Unhandled() []Kind {
	var out []Kind
	for _, k := range Kinds() {
		if _, ok := s.work[k]; !ok {
			out = append(out, k)
		}
	}
	return out
}

// workOf is what a run's kind does for it.
func (s *Service) workOf(run Run) (Work, error) {
	k := run.Kind()
	if _, ok := kinds[k]; !ok {
		return Work{}, errNoKind
	}
	w, ok := s.work[k]
	if !ok {
		return Work{}, fmt.Errorf("no package handles runs of the kind %q", k)
	}
	return w, nil
}

// NewRun is a run to queue: what it does, in which repository, and what it's attached to.
type NewRun struct {
	Kind Kind
	Repo uuid.UUID
	// By is the person who asked for it; nil when Zunft started it on its own.
	By *uuid.UUID
	// Harness the run uses; empty: the deployment's (opencode). The "ocr" harness runs
	// open-code-review natively instead of an agent (D134).
	Harness string
	// Reason is why it starts; empty: from the start. Continues is the run whose commits it
	// goes on from, for a reason that continues one.
	Reason        enum.RunReason
	Continues     *uuid.UUID
	ReviewRequest *uuid.UUID
	Part          *uuid.UUID
	WorkItem      *uuid.UUID
	ChangeSet     *uuid.UUID
	Design        *uuid.UUID
	FindingCheck  *uuid.UUID
}

// Queue creates a run with its kind's limits, fixes which related repositories it may read, and
// queues it, in the caller's transaction. Whether the role may run at all, and the entry in the
// audit log, are the caller's: they differ by what starts the run.
func (s *Service) Queue(ctx context.Context, tx pgx.Tx, q *dbq.Queries, n NewRun) (Run, error) {
	k, ok := kinds[n.Kind]
	if !ok {
		return Run{}, fmt.Errorf("no kind of run is called %q", n.Kind)
	}
	tokens, work := k.limits(s.cfg)
	harness := n.Harness
	if harness == "" {
		harness = s.cfg.Harness
	}
	reason := n.Reason
	if reason == "" {
		reason = enum.RunStart
	}
	r, err := q.InsertRun(ctx, dbq.InsertRunParams{
		Role: k.role, RepoID: n.Repo, CreatedBy: n.By,
		ReviewRequestID: n.ReviewRequest, ReviewPartID: n.Part, WorkItemID: n.WorkItem,
		ChangeSetID: n.ChangeSet, DesignID: n.Design, FindingCheckID: n.FindingCheck,
		TokenBudget: int32(tokens), TimeLimitSeconds: int32(work.Seconds()),
		Backend: s.cfg.Backend, Harness: harness, Reason: reason, ContinuesRunID: n.Continues,
	})
	if err != nil {
		return Run{}, err
	}
	if k.reads {
		if err := s.addReads(ctx, q, r.ID, n.Repo, k.role); err != nil {
			return Run{}, err
		}
	}
	return RunFrom(r), s.queue.EnqueueRun(ctx, tx, r.ID)
}
