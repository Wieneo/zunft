package runs

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zunft/internal/core"
	"zunft/internal/db/dbq"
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

// kindInfo is what Zunft knows about a kind of run.
type kindInfo struct {
	role string
	// prompt is the template the run's prompt is made from, in roles/. A brief may pick another
	// (a part of a split review, its synthesis).
	prompt string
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
	// change is what the run works on: the commit it starts from and the head of the change it
	// looks at. A run that looks at one commit has both the same.
	change func(s *Service, ctx context.Context, run Run, repo Repo) (base, head string, err error)
	// brief writes the kind's part of the briefing: its title, the prompt's variables, and
	// whatever else its runner needs.
	brief func(s *Service, ctx context.Context, run Run, repo Repo, d *draft) error
	// again starts an ended run's work again for a person, as the run's page offers. Nil: it
	// can't be started again from there.
	again func(s *Service, ctx context.Context, by core.User, run Run) (RetryResult, error)
}

// draft is a briefing being written: the briefing, the variables of its prompt, and the template
// the prompt is made from.
type draft struct {
	*Briefing
	vars   map[string]string
	prompt string
}

// kinds holds every kind of run. It's filled in init, since what it names refers back to it.
var kinds map[Kind]kindInfo

func init() {
	kinds = map[Kind]kindInfo{
		KindSummary: {
			role: RoleIndexer, prompt: "indexer.md",
			reminder: `You haven't submitted the summary yet. Call the %[1]ssubmit_summary tool now, once. Its arguments look like this: {"purpose": "What the repository is for, in 2 to 4 sentences.", "kind": "service", "languages": ["Go"], "build": "make build", "test": "go test ./...", "structure": [{"path": "cmd/api", "description": "the server's main"}], "offers": ["HTTP API /v1/invoices"], "uses": ["Postgres"], "services": [{"name": "billing-api", "workloads": ["payments/Deployment/billing-api"], "images": ["ghcr.io/example-org/billing-api"], "evidence": ["deploy/billing.yaml"]}], "connections": [{"to": "payments/ledger", "kind": "calls", "path": "deploy/billing.yaml", "line": 14, "quote": "http://ledger.payments.svc:8080", "note": "LEDGER_URL points at the ledger service."}], "unmatched": []}. Lists are lists of strings, except structure, services, connections and unmatched.`,
			limits:   func(c Config) (int, time.Duration) { return c.SummaryTokenBudget, c.SummaryTimeout },
			change:   (*Service).summaryChange, brief: (*Service).briefSummary, again: (*Service).summarizeAgain,
		},
		KindAudit: {
			role: RoleAuditor, prompt: "auditor.md",
			reminder: `You haven't submitted the audit yet. Report each problem you found with %[1]sreport_finding if you haven't, then call the %[1]ssubmit_audit tool now, once. Its arguments look like this: {"note": "What you looked at, and what you didn't get to."}.`,
			limits:   func(c Config) (int, time.Duration) { return c.AuditTokenBudget, c.AuditTimeout },
			change:   (*Service).auditChange, brief: (*Service).briefAudit, again: (*Service).auditAgain,
		},
		KindFindingCheck: {
			role: RoleAuditor, prompt: "auditor-check.md",
			reminder: `You haven't said yet whether the finding still holds. Call the %[1]ssubmit_check tool now, once. Its arguments look like this: {"holds": false, "reason": "The handler checks the signature before parsing (internal/webhooks/handler.go:44)."}, or, when it still holds: {"holds": true, "reason": "Why it still holds.", "path": "internal/webhooks/handler.go", "line": 42, "quote": "body, _ := io.ReadAll(r.Body)"}.`,
			limits:   func(c Config) (int, time.Duration) { return c.TokenBudget, c.AuditTimeout },
			change:   defaultBranch, brief: (*Service).briefFindingCheck,
		},
		KindCompaction: {
			role: RoleCompactor, prompt: "compactor.md",
			reminder: `You haven't submitted the check yet. Judge each finding with %[1]sjudge_finding if you haven't, then call the %[1]ssubmit_compaction tool now, once. Its arguments look like this: {"note": "Which repositories you read, and what you couldn't check."}.`,
			limits:   func(c Config) (int, time.Duration) { return c.CompactorTokenBudget, c.CompactorTimeout },
			change:   (*Service).compactionChange, brief: (*Service).briefCompaction,
		},
		KindDesign: {
			role: RoleArchitect, prompt: "architect.md", reads: true, issues: true,
			reminder: `You haven't submitted the design yet. Call the %[1]ssubmit_design tool now, once. Its arguments look like this: {"summary": "The problem and what you recommend.", "options": [{"title": "Verify in billing-api", "approach": "What changes where.", "pros": ["…"], "cons": ["…"], "evidence": [{"repo": "billing-api", "path": "internal/webhooks/handler.go", "line": 42, "quote": "func (h *Handler) Receive(", "note": "where webhooks come in"}]}], "recommended": 0, "risks": ["…"], "tickets": [{"title": "Verify webhook signatures", "repo": "billing-api", "description": "What the Engineer changes.", "done": ["Unsigned webhooks get a 401"]}]}.`,
			limits:   func(c Config) (int, time.Duration) { return c.TokenBudget, c.ArchitectTimeout },
			change:   defaultBranch, brief: (*Service).briefDesign,
		},
		KindReview: {
			role: RoleQA, prompt: "qa.md", reads: true, issues: true,
			reminder: qaReminder,
			limits:   func(c Config) (int, time.Duration) { return c.TokenBudget, c.QATimeout },
			change:   (*Service).reviewChange, brief: (*Service).briefReview, again: (*Service).reviewAgain,
		},
		KindChangeReview: {
			role: RoleQA, prompt: "qa-change.md", reads: true, issues: true,
			reminder: qaReminder,
			limits:   func(c Config) (int, time.Duration) { return c.TokenBudget, c.QATimeout },
			change:   (*Service).changeReviewChange, brief: (*Service).briefChangeReview,
		},
		KindTicket: {
			role: RoleEngineer, prompt: "engineer.md", writes: true, reads: true, issues: true,
			reminder: `You haven't submitted your result yet. Commit your change (git add -A && git commit -m "…"), then call the %[1]ssubmit_result tool now, once. Its arguments look like this: {"summary": "What you changed and why, and how you tested it."}. If the ticket is unclear, add "question": "What an engineer should decide."`,
			limits:   func(c Config) (int, time.Duration) { return c.TokenBudget, c.EngineerTimeout },
			change:   (*Service).ticketChange, brief: (*Service).briefTicket, again: (*Service).engineerAgain,
		},
	}
}

const qaReminder = `You haven't submitted your review yet. Call the %[1]ssubmit_review tool now, once. Its arguments look like this: {"verdict": "comment", "summary": "What the change does and your main points.", "comments": [{"path": "stats/stats.go", "line": 12, "severity": "major", "body": "What to change and why."}], "missingTests": ["Median with an empty slice"]}. comments is a list, and line is one number.`

// Kinds lists every kind of run, for the tables other packages keep per kind.
func Kinds() []Kind {
	return []Kind{KindSummary, KindAudit, KindFindingCheck, KindCompaction, KindDesign, KindReview, KindChangeReview, KindTicket}
}

// Role is the agent that does runs of the kind.
func (k Kind) Role() string { return kinds[k].role }

// defaultBranch is the change of a run that looks at the repository as it is now.
func defaultBranch(_ *Service, _ context.Context, _ Run, repo Repo) (string, string, error) {
	return repo.DefaultBranch, repo.DefaultBranch, nil
}

// newRun is a run to queue: what it does, in which repository, and what it's attached to.
type newRun struct {
	kind Kind
	repo uuid.UUID
	// by is the person who asked for it; nil when Zunft started it on its own.
	by            *uuid.UUID
	reviewRequest *uuid.UUID
	part          *uuid.UUID
	workItem      *uuid.UUID
	changeSet     *uuid.UUID
	design        *uuid.UUID
	findingCheck  *uuid.UUID
}

// queueRun creates a run with its kind's limits, fixes which related repositories it may read,
// and queues it, in the caller's transaction. Whether the role may run at all, and the entry in
// the audit log, are the caller's: they differ by what starts the run.
func (s *Service) queueRun(ctx context.Context, tx pgx.Tx, q *dbq.Queries, n newRun) (dbq.Run, error) {
	k := kinds[n.kind]
	tokens, work := k.limits(s.cfg)
	r, err := q.InsertRun(ctx, dbq.InsertRunParams{
		Role: k.role, RepoID: n.repo, CreatedBy: n.by,
		ReviewRequestID: n.reviewRequest, ReviewPartID: n.part, WorkItemID: n.workItem,
		ChangeSetID: n.changeSet, DesignID: n.design, FindingCheckID: n.findingCheck,
		TokenBudget: int32(tokens), TimeLimitSeconds: int32(work.Seconds()),
		Backend: s.cfg.Backend, Harness: s.cfg.Harness,
	})
	if err != nil {
		return dbq.Run{}, err
	}
	if k.reads {
		if err := s.addReads(ctx, q, r.ID, n.repo, k.role); err != nil {
			return dbq.Run{}, err
		}
	}
	return r, s.queue.EnqueueRun(ctx, tx, r.ID)
}
