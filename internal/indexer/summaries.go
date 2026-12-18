package indexer

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zunft/internal/core"
	"zunft/internal/db/dbq"
	"zunft/internal/modeljson"
	"zunft/internal/runs"
)

// Service holds the repositories' summaries (D77): the sweep that starts the Indexer's runs, and
// what they submit.
type Service struct {
	pool *pgxpool.Pool
	q    *dbq.Queries
	runs *runs.Service
	cfg  Config
	// known lists the repositories and services the Indexer can name as connections (D93).
	known func(ctx context.Context, repo uuid.UUID) (string, error)
}

// Config is the Indexer's settings (D77).
type Config struct {
	// TokenBudget is the model tokens a run may use; 0: what every run may. Reading a repository
	// costs at least as much as reviewing a change: every step resends everything read so far.
	TokenBudget int
	// Timeout is a run's working time.
	Timeout time.Duration
	// Parallel is how many runs are at work at once (at least 1).
	Parallel int
}

// New makes the service, registers the Indexer's kind of run, and gives briefings what the
// summaries say.
func New(pool *pgxpool.Pool, rs *runs.Service, cfg Config) *Service {
	s := &Service{pool: pool, q: dbq.New(pool), runs: rs, cfg: cfg}
	rs.Handle(runs.KindSummary, runs.Work{
		Change: s.summaryChange, Brief: s.briefSummary, Again: s.summarizeAgain, Tokens: cfg.TokenBudget, Time: cfg.Timeout,
	})
	rs.WithSummaries(s)
	return s
}

// WithKnown gives the Indexer's briefing the repositories and services it can name as
// connections (D93), as the relations package lists them.
func (s *Service) WithKnown(f func(ctx context.Context, repo uuid.UUID) (string, error)) {
	s.known = f
}

// SummaryFields is a repository's summary, as an Indexer run submits it (submit_summary): what
// engineers and agents who haven't seen the repository need to start working in it.
type SummaryFields struct {
	Purpose     string        `json:"purpose" doc:"What the repository is for"`
	Kind        string        `json:"kind" enum:"service,library,tool,infrastructure,docs,other"`
	Languages   TextList      `json:"languages"`
	Build       string        `json:"build" doc:"How to build it"`
	Test        string        `json:"test" doc:"How to run its tests"`
	Run         string        `json:"run" doc:"How to run it locally"`
	Structure   []SummaryArea `json:"structure" doc:"The main directories and entry points"`
	Offers      TextList      `json:"offers" doc:"APIs, events, commands or packages it provides"`
	Uses        TextList      `json:"uses" doc:"Services, databases, queues and external APIs it depends on"`
	Deployment  string        `json:"deployment" doc:"Where and how it's deployed, as far as the repository shows"`
	Conventions TextList      `json:"conventions" doc:"How code is written here"`
	Owners      string        `json:"owners"`
	Notes       string        `json:"notes" doc:"Anything else to know before changing it"`
	// Services the repository builds or deploys, for the catalog (D81).
	Services []SummaryService `json:"services"`
	// How it connects to other repositories and services (D93): to names on the list its briefing
	// gave, and the references it couldn't match. Zunft checks each file and line.
	Connections []SummaryConnection `json:"connections"`
	Unmatched   []SummaryReference  `json:"unmatched"`
}

// SummaryConnection is a connection the Indexer read: this repository deploys, calls or uses as a
// library a repository or service on its briefing's list, as the file shows at the line.
type SummaryConnection struct {
	To    string     `json:"to" doc:"A repository or service from the briefing's list"`
	Kind  string     `json:"kind" enum:"deploys,calls,library"`
	Path  string     `json:"path" doc:"The file that shows it"`
	Line  LineNumber `json:"line" doc:"The line in the file"`
	Quote string     `json:"quote" doc:"The text in the file that names it, copied exactly; Zunft finds the line by it"`
	Note  string     `json:"note" doc:"What the line says, in one sentence"`
}

// A quote must be long enough to stand for a reference, not a line of punctuation.
const minQuote = 6

// SummaryReference is a reference to another repository or service that matched nothing on the
// list, as written in the file: Zunft finds the line by it. External: clearly not one of the
// team's (a public chart or image).
type SummaryReference struct {
	Reference string     `json:"reference" doc:"As written, e.g. a URL, an image or a name"`
	Kind      string     `json:"kind" enum:"deploys,calls,library"`
	Path      string     `json:"path"`
	Line      LineNumber `json:"line"`
	External  bool       `json:"external" doc:"Clearly not the team's own, e.g. a public chart or image"`
}

// LineNumber is a line in a file. Small models send "12", "12-14" or 12; it's the first number.
type LineNumber = modeljson.LineNumber

var connectionKinds = map[string]bool{"deploys": true, "calls": true, "library": true}

// splitPathLine repairs a path sent as "deploy/app.yaml:12" without a line.
func splitPathLine(path string, line LineNumber) (string, LineNumber) {
	path = strings.Trim(strings.TrimSpace(path), "`")
	if line == 0 {
		if i := strings.LastIndex(path, ":"); i > 0 {
			if n := modeljson.Line(path[i+1:]); n > 0 {
				return path[:i], LineNumber(n)
			}
		}
	}
	return path, line
}

// SummaryService is a service the Indexer saw in the repository: built from its code, or deployed
// by its manifests, with the files that show it. Zunft checks the files before the catalog takes it.
type SummaryService struct {
	Name       string   `json:"name" doc:"e.g. billing-api"`
	Workloads  TextList `json:"workloads" doc:"Kubernetes workloads as namespace/Kind/name, e.g. payments/Deployment/billing-api"`
	Images     TextList `json:"images" doc:"Container images it builds or runs, e.g. ghcr.io/example-org/billing-api"`
	Charts     TextList `json:"charts" doc:"Helm charts"`
	Owners     TextList `json:"owners" doc:"Teams or people from CODEOWNERS, e.g. @example-org/payments"`
	DependsOn  TextList `json:"dependsOn" doc:"Other services it calls"`
	AlertRules TextList `json:"alertRules" doc:"Its alert rules, as file#rule"`
	Evidence   TextList `json:"evidence" doc:"The files that show the service, e.g. deploy/billing.yaml"`
}

// SummaryArea is a directory or file and what it holds.
type SummaryArea struct {
	Path        string `json:"path"`
	Description string `json:"description"`
}

// TextList is a list of short texts. Small models often send one string instead of a list;
// it's split into lines.
type TextList []string

func (l *TextList) UnmarshalJSON(b []byte) error {
	var list []string
	if err := json.Unmarshal(b, &list); err == nil {
		*l = list
		return nil
	}
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return errors.New("expected a list of texts")
	}
	*l = splitLines(s)
	return nil
}

// UnmarshalJSON accepts an area as {"path", "description"} or as "path: description".
func (a *SummaryArea) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		p, d, _ := strings.Cut(s, ":")
		*a = SummaryArea{Path: strings.Trim(strings.TrimSpace(p), "`"), Description: strings.TrimSpace(d)}
		return nil
	}
	type plain SummaryArea
	var v plain
	if err := json.Unmarshal(b, &v); err != nil {
		return errors.New("expected {\"path\": …, \"description\": …}")
	}
	*a = SummaryArea(v)
	return nil
}

func splitLines(s string) []string {
	var out []string
	for line := range strings.SplitSeq(s, "\n") {
		if line = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "-*•")); line != "" {
			out = append(out, line)
		}
	}
	return out
}

// RawSummaryInput is submit_summary's input as it arrives; structure may be a list or a string,
// and services, connections and unmatched a list, one object, or a string holding either.
type RawSummaryInput struct {
	SummaryFields
	Structure   json.RawMessage `json:"structure,omitempty"`
	Services    json.RawMessage `json:"services,omitempty"`
	Connections json.RawMessage `json:"connections,omitempty"`
	Unmatched   json.RawMessage `json:"unmatched,omitempty"`
}

// objects reads a list of objects as small models send it: a list, one object, or a string with
// a list, one object or several objects in it. The tool's schema allows all of these, as the
// harness checks arguments against it and would refuse them before Zunft could say what to fix.
func objects[T any](raw json.RawMessage, name, example string) ([]T, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		text = strings.TrimSpace(text)
		if text == "" {
			return nil, nil
		}
		raw = json.RawMessage(text)
	}
	var list []T
	if json.Unmarshal(raw, &list) == nil {
		return list, nil
	}
	var one T
	if json.Unmarshal(raw, &one) == nil {
		return []T{one}, nil
	}
	if json.Unmarshal([]byte("["+string(raw)+"]"), &list) == nil {
		return list, nil
	}
	return nil, core.Invalid(fmt.Sprintf("%s must be a list of objects, e.g. [%s].", name, example))
}

// DecodeSummary turns the raw input into the summary.
func DecodeSummary(raw RawSummaryInput) (SummaryFields, error) {
	f := raw.SummaryFields
	var err error
	if f.Services, err = objects[SummaryService](raw.Services, "services", `{"name": "billing-api", "images": ["ghcr.io/example-org/billing-api"], "evidence": ["deploy/billing.yaml"]}`); err != nil {
		return f, err
	}
	if f.Connections, err = objects[SummaryConnection](raw.Connections, "connections", `{"to": "payments/ledger", "kind": "calls", "path": "deploy/billing.yaml", "line": 14, "quote": "http://ledger.payments.svc:8080"}`); err != nil {
		return f, err
	}
	if f.Unmatched, err = objects[SummaryReference](raw.Unmatched, "unmatched", `{"reference": "git.example.com/platform/fleet", "kind": "deploys", "path": "clusters/prod.yaml", "line": 3}`); err != nil {
		return f, err
	}
	f.Structure = nil
	if len(raw.Structure) > 0 && string(raw.Structure) != "null" {
		var areas []SummaryArea
		if err := json.Unmarshal(raw.Structure, &areas); err != nil {
			var s string
			if json.Unmarshal(raw.Structure, &s) != nil {
				return f, core.Invalid("structure must be a list of {\"path\", \"description\"}.")
			}
			for _, line := range splitLines(s) {
				var a SummaryArea
				b, _ := json.Marshal(line)
				_ = a.UnmarshalJSON(b)
				areas = append(areas, a)
			}
		}
		f.Structure = areas
	}
	return f, nil
}

// SummaryInputSchema is the JSON schema submit_summary shows the model: the clean shape, with
// the slips DecodeSummary repairs allowed.
var SummaryInputSchema = json.RawMessage(`{
	"type": "object",
	"required": ["purpose", "kind"],
	"properties": {
		"purpose": {"type": "string", "description": "What the repository is for, in 2 to 4 sentences."},
		"kind": {"type": "string", "enum": ["service", "library", "tool", "infrastructure", "docs", "other"]},
		"languages": {"type": ["array", "string"], "items": {"type": "string"}},
		"build": {"type": "string", "description": "How to build it, e.g. make build."},
		"test": {"type": "string", "description": "How to run its tests, e.g. go test ./..."},
		"run": {"type": "string", "description": "How to run it locally, if it's something that runs."},
		"structure": {"type": ["array", "string"], "description": "The main directories and entry points, at most 20.",
			"items": {"type": "object", "properties": {"path": {"type": "string"}, "description": {"type": "string"}}}},
		"offers": {"type": ["array", "string"], "description": "APIs, events, commands or packages it provides.", "items": {"type": "string"}},
		"uses": {"type": ["array", "string"], "description": "Services, databases, queues and external APIs it depends on.", "items": {"type": "string"}},
		"deployment": {"type": "string", "description": "Where and how it's deployed, as far as the repository shows."},
		"conventions": {"type": ["array", "string"], "description": "How code is written here, at most 15.", "items": {"type": "string"}},
		"owners": {"type": "string"},
		"notes": {"type": "string", "description": "Anything else to know before changing it."},
		"services": {"type": ["array", "object", "string"], "description": "The services the repository builds or deploys, for the service catalog. Leave it empty for a library or tool.",
			"items": {"type": "object", "required": ["name", "evidence"], "properties": {
				"name": {"type": "string", "description": "The service's name, e.g. billing-api"},
				"workloads": {"type": ["array", "string"], "items": {"type": "string"}, "description": "Kubernetes workloads as namespace/Kind/name, e.g. payments/Deployment/billing-api"},
				"images": {"type": ["array", "string"], "items": {"type": "string"}, "description": "Container images it builds or runs, e.g. ghcr.io/example-org/billing-api"},
				"charts": {"type": ["array", "string"], "items": {"type": "string"}},
				"owners": {"type": ["array", "string"], "items": {"type": "string"}, "description": "From CODEOWNERS, e.g. @example-org/payments"},
				"dependsOn": {"type": ["array", "string"], "items": {"type": "string"}, "description": "Other services it calls, by name"},
				"alertRules": {"type": ["array", "string"], "items": {"type": "string"}, "description": "Its alert rules, as file#rule"},
				"evidence": {"type": ["array", "string"], "items": {"type": "string"}, "description": "The files that show the service, e.g. deploy/billing.yaml, cmd/billing-api/main.go"}
			}}},
		"connections": {"type": ["array", "object", "string"], "description": "Each place this repository deploys, calls or uses another repository or service on the list in your briefing.",
			"items": {"type": "object", "required": ["to", "kind", "path", "line", "quote"], "properties": {
				"to": {"type": "string", "description": "The repository or service, exactly as the list names it"},
				"kind": {"type": "string", "enum": ["deploys", "calls", "library"], "description": "deploys: deploys it, runs its image, or starts its pipeline; calls: calls it over the network; library: uses its code, package, module, chart or templates"},
				"path": {"type": "string", "description": "The file that shows it"},
				"line": {"type": ["integer", "string"], "description": "The line in the file"},
				"quote": {"type": "string", "description": "The text in the file that names it, copied exactly, e.g. the URL, image or address as written"},
				"note": {"type": "string", "description": "What the line says, in one sentence"}
			}}},
		"unmatched": {"type": ["array", "object", "string"], "description": "References to other repositories or services that match nothing on the list.",
			"items": {"type": "object", "required": ["reference", "kind", "path", "line"], "properties": {
				"reference": {"type": "string", "description": "Copied exactly as written in the file, e.g. a URL, an image or a name"},
				"kind": {"type": "string", "enum": ["deploys", "calls", "library"]},
				"path": {"type": "string"},
				"line": {"type": ["integer", "string"]},
				"external": {"type": "boolean", "description": "true when it's clearly not the team's own, e.g. a public chart, image or API"}
			}}}
	}
}`)

var summaryKinds = map[string]bool{"service": true, "library": true, "tool": true, "infrastructure": true, "docs": true, "other": true}

// Check returns every problem at once, so the agent can fix them in one go.
func (f *SummaryFields) Check() error {
	var problems []string
	f.Purpose = strings.TrimSpace(f.Purpose)
	if n := len(f.Purpose); n < 20 || n > 1500 {
		problems = append(problems, "purpose must be 20 to 1500 characters")
	}
	if !summaryKinds[f.Kind] {
		problems = append(problems, "kind must be service, library, tool, infrastructure, docs or other")
	}
	for _, s := range []struct {
		name string
		v    *string
		max  int
	}{{"build", &f.Build, 500}, {"test", &f.Test, 500}, {"run", &f.Run, 500}, {"deployment", &f.Deployment, 1000}, {"owners", &f.Owners, 300}, {"notes", &f.Notes, 1500}} {
		*s.v = strings.TrimSpace(*s.v)
		if len(*s.v) > s.max {
			problems = append(problems, fmt.Sprintf("%s must be at most %d characters", s.name, s.max))
		}
	}
	for _, l := range []struct {
		name string
		v    TextList
		max  int
	}{{"languages", f.Languages, 10}, {"offers", f.Offers, 20}, {"uses", f.Uses, 20}, {"conventions", f.Conventions, 15}} {
		if len(l.v) > l.max {
			problems = append(problems, fmt.Sprintf("at most %d %s", l.max, l.name))
		}
		for _, item := range l.v {
			if len(item) > 300 {
				problems = append(problems, fmt.Sprintf("each of %s must be at most 300 characters", l.name))
				break
			}
		}
	}
	if len(f.Structure) > 20 {
		problems = append(problems, "at most 20 entries in structure")
	}
	if len(f.Services) > 30 {
		problems = append(problems, "at most 30 services")
	}
	for _, sv := range f.Services {
		if n := len(strings.TrimSpace(sv.Name)); n == 0 || n > 63 {
			problems = append(problems, "each service needs a name of at most 63 characters")
			break
		}
		if len(sv.Evidence) == 0 || len(sv.Evidence) > 10 {
			problems = append(problems, "each service needs 1 to 10 evidence files: the files that show it")
			break
		}
		if len(sv.Workloads)+len(sv.Images)+len(sv.Charts)+len(sv.Owners)+len(sv.DependsOn)+len(sv.AlertRules) > 100 {
			problems = append(problems, "at most 100 facts per service")
			break
		}
	}
	if len(f.Connections) > 100 {
		problems = append(problems, "at most 100 connections")
	}
	for i := range f.Connections {
		c := &f.Connections[i]
		c.To, c.Kind, c.Note, c.Quote = strings.TrimSpace(c.To), strings.TrimSpace(c.Kind), strings.TrimSpace(c.Note), strings.TrimSpace(c.Quote)
		c.Path, c.Line = splitPathLine(c.Path, c.Line)
		if c.To == "" || len(c.To) > 300 || !connectionKinds[c.Kind] || c.Path == "" || len(c.Path) > 300 || c.Line < 1 || len(c.Note) > 300 {
			problems = append(problems, "each connection needs to (a name from the list), kind (deploys, calls or library), path and line (1 or more); note at most 300 characters")
			break
		}
		if len(c.Quote) < minQuote || len(c.Quote) > 300 {
			problems = append(problems, fmt.Sprintf("each connection needs quote: the text in the file that names it, copied exactly, %d to 300 characters", minQuote))
			break
		}
	}
	if len(f.Unmatched) > 100 {
		problems = append(problems, "at most 100 unmatched references")
	}
	for i := range f.Unmatched {
		r := &f.Unmatched[i]
		r.Reference, r.Kind = strings.TrimSpace(r.Reference), strings.TrimSpace(r.Kind)
		r.Path, r.Line = splitPathLine(r.Path, r.Line)
		if len(r.Reference) < minQuote || len(r.Reference) > 300 || !connectionKinds[r.Kind] || r.Path == "" || len(r.Path) > 300 || r.Line < 1 {
			problems = append(problems, fmt.Sprintf("each unmatched reference needs reference (copied exactly from the file, %d to 300 characters), kind (deploys, calls or library), path and line (1 or more)", minQuote))
			break
		}
	}
	for _, a := range f.Structure {
		if a.Path == "" || len(a.Path) > 200 || len(a.Description) > 300 {
			problems = append(problems, "each structure entry needs a path (at most 200 characters) and a description (at most 300)")
			break
		}
	}
	if len(problems) > 0 {
		return core.Invalid("Fix these and call submit_summary again: " + strings.Join(problems, "; ") + ".")
	}
	if f.Languages == nil {
		f.Languages = TextList{}
	}
	for _, p := range []*TextList{&f.Offers, &f.Uses, &f.Conventions} {
		if *p == nil {
			*p = TextList{}
		}
	}
	if f.Structure == nil {
		f.Structure = []SummaryArea{}
	}
	if f.Services == nil {
		f.Services = []SummaryService{}
	}
	if f.Connections == nil {
		f.Connections = []SummaryConnection{}
	}
	if f.Unmatched == nil {
		f.Unmatched = []SummaryReference{}
	}
	for i := range f.Services {
		sv := &f.Services[i]
		for _, l := range []*TextList{&sv.Workloads, &sv.Images, &sv.Charts, &sv.Owners, &sv.DependsOn, &sv.AlertRules, &sv.Evidence} {
			if *l == nil {
				*l = TextList{}
			}
		}
	}
	return nil
}

// Text is the summary as Markdown, for briefings, search and the UI.
func (f SummaryFields) Text(repo string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s (%s", repo, f.Kind)
	if len(f.Languages) > 0 {
		fmt.Fprintf(&b, "; %s", strings.Join(f.Languages, ", "))
	}
	fmt.Fprintf(&b, "): %s\n", f.Purpose)
	line := func(label, v string) {
		if v != "" {
			fmt.Fprintf(&b, "\n%s: %s", label, v)
		}
	}
	line("Build", f.Build)
	line("Test", f.Test)
	line("Run", f.Run)
	list := func(label string, items []string) {
		if len(items) > 0 {
			fmt.Fprintf(&b, "\n\n%s:", label)
			for _, it := range items {
				fmt.Fprintf(&b, "\n- %s", it)
			}
		}
	}
	if len(f.Structure) > 0 {
		b.WriteString("\n\nStructure:")
		for _, a := range f.Structure {
			fmt.Fprintf(&b, "\n- %s: %s", a.Path, a.Description)
		}
	}
	list("Offers", f.Offers)
	list("Uses", f.Uses)
	if f.Deployment != "" {
		fmt.Fprintf(&b, "\n\nDeployment: %s", f.Deployment)
	}
	list("Conventions", f.Conventions)
	if f.Owners != "" {
		fmt.Fprintf(&b, "\n\nOwners: %s", f.Owners)
	}
	if f.Notes != "" {
		fmt.Fprintf(&b, "\n\nNotes: %s", f.Notes)
	}
	if len(f.Services) > 0 {
		b.WriteString("\n\nServices:")
		for _, sv := range f.Services {
			fmt.Fprintf(&b, "\n- %s", sv.Name)
			for _, part := range []struct {
				label string
				items []string
			}{{"workloads", sv.Workloads}, {"images", sv.Images}, {"depends on", sv.DependsOn}} {
				if len(part.items) > 0 {
					fmt.Fprintf(&b, "; %s %s", part.label, strings.Join(part.items, ", "))
				}
			}
		}
	}
	if len(f.Connections) > 0 {
		b.WriteString("\n\nConnections:")
		for _, c := range f.Connections {
			fmt.Fprintf(&b, "\n- %s %s (%s:%d)", c.Kind, c.To, c.Path, c.Line)
		}
	}
	return b.String()
}

// RepoSummary is one summary of a repository, finished or not.
type RepoSummary struct {
	ID         uuid.UUID      `json:"id"`
	RepoID     uuid.UUID      `json:"repoId"`
	Commit     string         `json:"commit" doc:"The commit of the default branch it describes"`
	RunID      *uuid.UUID     `json:"runId"`
	Status     string         `json:"status" enum:"queued,running,done,failed"`
	Fields     *SummaryFields `json:"fields"`
	Text       string         `json:"text"`
	Error      string         `json:"error"`
	CreatedAt  time.Time      `json:"createdAt"`
	FinishedAt *time.Time     `json:"finishedAt"`
}

func summaryFrom(s dbq.RepoSummary) RepoSummary {
	out := RepoSummary{
		ID: s.ID, RepoID: s.RepoID, Commit: s.CommitSha, RunID: s.RunID, Status: s.Status, Text: s.Text,
		Error: s.Error, CreatedAt: s.CreatedAt, FinishedAt: s.FinishedAt,
	}
	if len(s.Summary) > 0 {
		var f SummaryFields
		if json.Unmarshal(s.Summary, &f) == nil {
			out.Fields = &f
		}
	}
	return out
}

// SummaryState is what the UI shows of a repository's summaries: the newest finished one, and
// a newer one that's queued, being written or failed.
type SummaryState struct {
	Latest  *RepoSummary `json:"latest"`
	Pending *RepoSummary `json:"pending"`
	Ahead   int          `json:"ahead" doc:"When the pending summary is queued: the queued summaries that start before it"`
}

func (s *Service) SummaryState(ctx context.Context, repoID uuid.UUID) (SummaryState, error) {
	rows, err := s.q.RepoSummaries(ctx, dbq.RepoSummariesParams{RepoID: repoID, MaxRows: 20})
	if err != nil {
		return SummaryState{}, err
	}
	var out SummaryState
	for _, r := range rows {
		v := summaryFrom(r)
		if r.Status == "done" {
			out.Latest = &v
			break
		}
		if out.Pending == nil {
			out.Pending = &v
		}
	}
	if p := out.Pending; p != nil && p.Status == "queued" {
		n, err := s.q.SummariesAhead(ctx, dbq.SummariesAheadParams{CreatedAt: p.CreatedAt, ID: p.ID})
		if err != nil {
			return out, err
		}
		out.Ahead = int(n)
	}
	return out, nil
}

// LatestSummary is a repository's newest finished summary, nil without one.
func (s *Service) LatestSummary(ctx context.Context, repoID uuid.UUID) (*RepoSummary, error) {
	r, err := s.q.LatestSummary(ctx, repoID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	v := summaryFrom(r)
	return &v, nil
}

// SummaryLimits bound the summaries the sweep starts: how often a repository whose branch moves
// is summarised again, and when after a failure. How many run at once is Config.SummaryParallel,
// for summaries started by hand as well.
type SummaryLimits struct {
	Refresh time.Duration
	Retry   runs.Retry
}

var indexerActor = core.Actor{Kind: "system", ID: runs.RoleIndexer, Name: "Indexer"}

// summaryLockKey identifies the advisory lock that serialises starting summaries.
const summaryLockKey int64 = 0x7a756e6674737573 // "zunftsus"

func (s *Service) summaryParallel() int { return max(s.cfg.Parallel, 1) }

// StartSummaries starts Indexer runs while fewer than the parallel limit run: queued ones first
// ("Summarise now"), then repositories without a current summary. It returns how many it started.
func (s *Service) StartSummaries(ctx context.Context, l SummaryLimits) (int, error) {
	if !s.runs.RoleOn(runs.RoleIndexer) {
		return 0, nil
	}
	started := 0
	err := dbq.InTx(ctx, s.pool, func(tx pgx.Tx, q *dbq.Queries) error {
		if err := q.LockSummaryStarts(ctx, summaryLockKey); err != nil {
			return err
		}
		var err error
		started, err = s.fillSummarySlots(ctx, tx, q, &l)
		return err
	})
	return started, err
}

// fillSummarySlots starts summaries in the free slots: the queued ones, oldest first; then, with
// limits, the repositories the sweep picks. The caller holds the lock, so that two replicas
// don't both fill the same slot.
func (s *Service) fillSummarySlots(ctx context.Context, tx pgx.Tx, q *dbq.Queries, l *SummaryLimits) (int, error) {
	running, err := q.RunningSummaries(ctx)
	if err != nil {
		return 0, err
	}
	slots := s.summaryParallel() - int(running)
	if slots <= 0 {
		return 0, nil
	}
	queued, err := q.QueuedSummaries(ctx, int32(slots))
	if err != nil {
		return 0, err
	}
	started := 0
	for _, sum := range queued {
		r, err := q.GetRepo(ctx, sum.RepoID)
		if err != nil {
			return started, err
		}
		if r.ArchivedAt != nil {
			if err := q.FailQueuedSummary(ctx, dbq.FailQueuedSummaryParams{
				ID: sum.ID, Error: "The repository was archived before the summary started.",
			}); err != nil {
				return started, err
			}
			continue
		}
		run, err := s.startIndexer(ctx, tx, q, r, sum.RequestedBy)
		if err != nil {
			return started, err
		}
		if err := q.StartQueuedSummary(ctx, dbq.StartQueuedSummaryParams{ID: sum.ID, CommitSha: r.HeadSha, RunID: &run.ID}); err != nil {
			return started, err
		}
		started++
	}
	if l == nil || started >= slots {
		return started, nil
	}
	repos, err := q.ReposToSummarise(ctx, dbq.ReposToSummariseParams{
		Refresh: dbq.Interval(l.Refresh), RetryAfter: dbq.Interval(l.Retry.After), Retries: int32(max(l.Retry.Times, 0)),
		MaxRows: int32(slots - started),
	})
	if err != nil {
		return started, err
	}
	for _, r := range repos {
		sum, err := q.InsertSummary(ctx, dbq.InsertSummaryParams{RepoID: r.ID, CommitSha: r.HeadSha})
		if err != nil {
			return started, err
		}
		run, err := s.startIndexer(ctx, tx, q, r, nil)
		if err != nil {
			return started, err
		}
		if err := q.SetSummaryRun(ctx, dbq.SetSummaryRunParams{ID: sum.ID, RunID: &run.ID}); err != nil {
			return started, err
		}
		started++
	}
	return started, nil
}

// SummarizeNow queues a summary of a repository's default branch first in line: it starts at
// once if fewer than the parallel limit run, else when the next one ends, ahead of the sweep's.
// The run reads the branch as the worker last fetched it when the run starts.
func (s *Service) SummarizeNow(ctx context.Context, by core.User, repoID uuid.UUID) (RepoSummary, error) {
	if !s.runs.RoleOn(runs.RoleIndexer) {
		return RepoSummary{}, s.runs.OffErr(runs.RoleIndexer)
	}
	var out RepoSummary
	err := dbq.InTx(ctx, s.pool, func(tx pgx.Tx, q *dbq.Queries) error {
		if err := q.LockSummaryStarts(ctx, summaryLockKey); err != nil {
			return err
		}
		r, err := q.GetRepo(ctx, repoID)
		if err != nil {
			return core.NotFound(err)
		}
		switch {
		case r.ArchivedAt != nil:
			return core.Invalid("The repository is archived.")
		case r.HeadSha == "":
			return core.Invalid("The worker hasn't fetched the repository yet; try again once it has.")
		}
		rows, err := q.RepoSummaries(ctx, dbq.RepoSummariesParams{RepoID: repoID, MaxRows: 1})
		if err != nil {
			return err
		}
		if len(rows) > 0 {
			switch rows[0].Status {
			case "running":
				return core.Invalid("A summary of this repository is being written.")
			case "queued":
				return core.Invalid("A summary of this repository is queued.")
			}
		}
		sum, err := q.InsertQueuedSummary(ctx, dbq.InsertQueuedSummaryParams{RepoID: r.ID, CommitSha: r.HeadSha, RequestedBy: &by.ID})
		if err != nil {
			return err
		}
		if err := core.WriteAudit(ctx, q, core.UserActor(by), "summary.request", sum.ID.String(), map[string]any{"repo": r.Name}); err != nil {
			return err
		}
		if _, err := s.fillSummarySlots(ctx, tx, q, nil); err != nil {
			return err
		}
		rows, err = q.RepoSummaries(ctx, dbq.RepoSummariesParams{RepoID: repoID, MaxRows: 1})
		if err != nil || len(rows) == 0 {
			return cmp.Or(err, errors.New("the queued summary is gone"))
		}
		out = summaryFrom(rows[0])
		return nil
	})
	return out, err
}

// startIndexer creates and enqueues an Indexer run of the repository's default branch.
func (s *Service) startIndexer(ctx context.Context, tx pgx.Tx, q *dbq.Queries, r dbq.Repo, by *uuid.UUID) (runs.Run, error) {
	run, err := s.runs.Queue(ctx, tx, q, runs.NewRun{Kind: runs.KindSummary, Repo: r.ID, By: by})
	if err != nil {
		return runs.Run{}, err
	}
	detail := map[string]any{"role": runs.RoleIndexer, "repo": r.Name, "commit": r.HeadSha}
	if by != nil {
		detail["requestedBy"] = by.String()
	}
	return run, core.WriteAudit(ctx, q, indexerActor, "run.start", run.ID.String(), detail)
}

// summaryChange is the commit an Indexer run summarises.
func (s *Service) summaryChange(ctx context.Context, run runs.Run, _ runs.Repo) (string, string, error) {
	sum, err := s.q.SummaryForRun(ctx, &run.ID)
	return sum.CommitSha, sum.CommitSha, err
}

// briefSummary fills an Indexer run's briefing: the commit, and the repositories and services it
// can name as connections (D93).
func (s *Service) briefSummary(ctx context.Context, _ runs.Run, repo runs.Repo, b *runs.Draft) (err error) {
	b.Title = "Summary of " + repo.Name
	b.Vars["Commit"], b.Vars["DefaultBranch"] = b.Base, repo.DefaultBranch
	b.Vars["Summary"] = "" // it writes the new one
	if s.known != nil {
		b.Vars["Known"], err = s.known(ctx, repo.ID)
	}
	return err
}

// summarizeAgain summarises the run's repository again.
func (s *Service) summarizeAgain(ctx context.Context, by core.User, run runs.Run) (runs.RetryResult, error) {
	sum, err := s.SummarizeNow(ctx, by, run.RepoID)
	return runs.RetryResult{RunID: sum.RunID, Note: "The summary is queued; it starts when a slot is free."}, err
}

// SubmitSummary stores what an Indexer run submits. A run submits once.
func (s *Service) SubmitSummary(ctx context.Context, run runs.Run, f SummaryFields) (RepoSummary, error) {
	if err := f.Check(); err != nil {
		return RepoSummary{}, err
	}
	repo, err := s.runs.Repo(ctx, run.RepoID)
	if err != nil {
		return RepoSummary{}, err
	}
	raw, _ := json.Marshal(f)
	var out RepoSummary
	err = s.runs.Submit(ctx, run, func(_ pgx.Tx, q *dbq.Queries) (runs.Submitted, error) {
		sum, err := q.CompleteSummary(ctx, dbq.CompleteSummaryParams{RunID: &run.ID, Summary: raw, Text: f.Text(repo.Name)})
		if errors.Is(err, pgx.ErrNoRows) {
			return runs.Submitted{}, core.Invalid("This run's summary isn't open any more.")
		}
		if err != nil {
			return runs.Submitted{}, err
		}
		out = summaryFrom(sum)
		return runs.Submitted{Action: "summary.submit", Target: sum.ID.String(), Data: map[string]any{"repo": repo.Name, "commit": sum.CommitSha}}, nil
	}, runs.KindSummary)
	return out, err
}

// SummaryOfRun is the summary an Indexer run writes.
func (s *Service) SummaryOfRun(ctx context.Context, runID uuid.UUID) (RepoSummary, error) {
	r, err := s.q.SummaryForRun(ctx, &runID)
	if err != nil {
		return RepoSummary{}, core.NotFound(err)
	}
	return summaryFrom(r), nil
}

// FinishSummary marks the summary of an Indexer run that ended without one as failed.
func (s *Service) FinishSummary(ctx context.Context, run runs.Run) error {
	if run.Role != runs.RoleIndexer {
		return nil
	}
	return s.q.FailSummary(ctx, dbq.FailSummaryParams{RunID: &run.ID, Error: run.Error})
}

// FailOrphanedSummaries ends summaries whose run ended without them, e.g. after a worker died.
func (s *Service) FailOrphanedSummaries(ctx context.Context) (int, error) {
	n, err := s.q.FailOrphanedSummaries(ctx)
	return int(n), err
}

// SearchHit is a repository whose summary matches a search.
type SearchHit struct {
	RepoID  uuid.UUID `json:"repoId"`
	Repo    string    `json:"repo"`
	Kind    string    `json:"kind"`
	Purpose string    `json:"purpose"`
	Commit  string    `json:"commit"`
}

// SearchRepos finds repositories by what their summaries say.
func (s *Service) SearchRepos(ctx context.Context, query string, limit int) ([]SearchHit, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, core.Invalid("Say what you're looking for, e.g. invoices or payment retries.")
	}
	rows, err := s.q.SearchSummaries(ctx, dbq.SearchSummariesParams{Query: query, MaxRows: int32(min(max(limit, 1), 50))})
	out := make([]SearchHit, 0, len(rows))
	for _, r := range rows {
		h := SearchHit{RepoID: r.RepoID, Repo: r.RepoName, Commit: r.CommitSha}
		var f SummaryFields
		if json.Unmarshal(r.Summary, &f) == nil {
			h.Kind, h.Purpose = f.Kind, f.Purpose
		}
		out = append(out, h)
	}
	return out, err
}

// BriefingText is a repository's newest summary as text, cut to fit a briefing; "" without one.
func (s *Service) BriefingText(ctx context.Context, repoID uuid.UUID) string {
	sum, err := s.LatestSummary(ctx, repoID)
	if err != nil || sum == nil {
		return ""
	}
	text := sum.Text
	if len(text) > 6000 {
		text = text[:6000] + "\n…"
	}
	return fmt.Sprintf("%s\n(Written by Zunft's Indexer at commit %s of the default branch.)", text, short8(sum.Commit))
}

func short8(sha string) string {
	if len(sha) > 8 {
		return sha[:8]
	}
	return sha
}

// SummaryBrief is what a list of repositories shows of each one's summary.
type SummaryBrief struct {
	// State of the newest summary: none, running, failed or done.
	State string
	// The newest finished summary, nil without one, and whether it describes the branch as
	// the worker last fetched it.
	Fields  *SummaryFields
	Current bool
}

// SummaryOverview is every repository's SummaryBrief, by repository.
func (s *Service) SummaryOverview(ctx context.Context) (map[uuid.UUID]SummaryBrief, error) {
	rows, err := s.q.SummaryOverview(ctx)
	if err != nil {
		return nil, err
	}
	heads := map[uuid.UUID]string{}
	if repos, err := s.q.ListRepos(ctx); err == nil {
		for _, r := range repos {
			heads[r.ID] = r.HeadSha
		}
	}
	out := make(map[uuid.UUID]SummaryBrief, len(rows))
	for _, r := range rows {
		b := SummaryBrief{State: r.Status}
		if len(r.DoneSummary) > 0 {
			var f SummaryFields
			if json.Unmarshal(r.DoneSummary, &f) == nil {
				b.Fields = &f
			}
			b.Current = r.DoneCommit != nil && *r.DoneCommit == heads[r.RepoID]
		}
		out[r.RepoID] = b
	}
	return out, nil
}

// Facts is what the newest finished summary of each repository says about it that other packages
// build on, by repository.
func (s *Service) Facts(ctx context.Context) (map[uuid.UUID]runs.RepoFacts, error) {
	sums, err := s.SummaryOverview(ctx)
	out := make(map[uuid.UUID]runs.RepoFacts, len(sums))
	for id, b := range sums {
		if b.Fields != nil {
			out[id] = runs.RepoFacts{Purpose: b.Fields.Purpose, Uses: b.Fields.Uses}
		}
	}
	return out, err
}
