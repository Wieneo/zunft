package qa

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zunft/internal/core"
	"zunft/internal/db/dbq"
	"zunft/internal/modeljson"
	"zunft/internal/runs"
)

// Review is what a QA run submits: a draft an engineer checks before anything is posted.
type Review struct {
	ID uuid.UUID `json:"id"`
	// RunID is empty for a review merged from parts by plain code, when the synthesis run failed.
	RunID *uuid.UUID `json:"runId"`
	// What it reviews: a review request, or a change set of Zunft's own before the ack (D102).
	ReviewRequestID *uuid.UUID `json:"reviewRequestId"`
	ChangeSetID     *uuid.UUID `json:"changeSetId"`
	// SplitID is set for a review merged from parts (work-organizer.md).
	SplitID *uuid.UUID `json:"splitId"`
	// Uncovered are the files no part reviewed: their runs failed twice.
	Uncovered    []string  `json:"uncovered"`
	Verdict      string    `json:"verdict" enum:"approve,comment,request_changes"`
	Summary      string    `json:"summary"`
	Comments     []Comment `json:"comments"`
	MissingTests []string  `json:"missingTests"`
	CreatedAt    time.Time `json:"createdAt"`
	// EditedAt: an engineer changed the draft before it was posted (D31).
	EditedAt *time.Time `json:"editedAt"`
}

type Comment struct {
	Path     string `json:"path" jsonschema:"file path in the repository, e.g. internal/api/memory.go"`
	Line     int    `json:"line" jsonschema:"line number in the new version of the file"`
	Severity string `json:"severity" jsonschema:"blocker, major, minor or nit"`
	Body     string `json:"body" jsonschema:"what to change and why, in at most 400 characters"`
}

// ReviewInput is the submit_review tool's input.
type ReviewInput struct {
	Verdict      string    `json:"verdict" jsonschema:"approve, comment or request_changes"`
	Summary      string    `json:"summary" jsonschema:"what the change does and your main points, in a few sentences: at most 400 characters"`
	Comments     []Comment `json:"comments,omitempty" jsonschema:"at most 15, most important first"`
	MissingTests []string  `json:"missingTests,omitempty" jsonschema:"behaviour that should have a test and doesn't"`
}

const maxComments = 15

// Limits are how long a review's texts may be, in characters.
type Limits struct{ Summary, Comment int }

var (
	// AgentLimits hold QA to what a person sees of a review without unfolding it in the UI (D121).
	AgentLimits = Limits{Summary: 400, Comment: 400}
	// PartLimits are for one part of a review in parts: its summary is read by the final run,
	// not by a person, and names what the other parts depend on; its comments may end up in the
	// final review as they are.
	PartLimits = Limits{Summary: 4000, Comment: 400}
	// PersonLimits are for an engineer's edit of QA's draft: theirs to word.
	PersonLimits = Limits{Summary: 4000, Comment: 2000}
)

var severities = map[string]bool{"blocker": true, "major": true, "minor": true, "nit": true}

// Check returns every problem with the input at once, so the agent can fix them in one go.
func (in ReviewInput) Check(l Limits) error {
	if problems := in.Problems(l); len(problems) > 0 {
		return core.Invalid("Fix these and call submit_review again: " + strings.Join(problems, "; ") + ".")
	}
	return nil
}

// Problems lists what's wrong with a review: the agent's, or an engineer's edit of it.
func (in ReviewInput) Problems(l Limits) []string {
	var problems []string
	switch in.Verdict {
	case "approve", "comment", "request_changes":
	default:
		problems = append(problems, "verdict must be approve, comment or request_changes")
	}
	if strings.TrimSpace(in.Summary) == "" {
		problems = append(problems, "summary is missing")
	} else if p, long := core.TooLong("summary", strings.TrimSpace(in.Summary), l.Summary); long {
		problems = append(problems, p)
	}
	if len(in.Comments) > maxComments {
		problems = append(problems, fmt.Sprintf("at most %d comments: keep the most important ones", maxComments))
	}
	for i, c := range in.Comments {
		n := i + 1
		if strings.TrimSpace(c.Path) == "" || strings.HasPrefix(c.Path, "/") || strings.Contains(c.Path, "..") {
			problems = append(problems, fmt.Sprintf("comment %d: path must be a file path in the repository", n))
		}
		if c.Line < 1 {
			problems = append(problems, fmt.Sprintf("comment %d: line must be 1 or more", n))
		}
		if !severities[c.Severity] {
			problems = append(problems, fmt.Sprintf("comment %d: severity must be blocker, major, minor or nit", n))
		}
		if strings.TrimSpace(c.Body) == "" {
			problems = append(problems, fmt.Sprintf("comment %d: body is missing", n))
		} else if p, long := core.TooLong(fmt.Sprintf("comment %d: body", n), strings.TrimSpace(c.Body), l.Comment); long {
			problems = append(problems, p)
		}
	}
	if len(in.MissingTests) > 20 {
		problems = append(problems, "at most 20 missing tests")
	}
	return problems
}

// Normalize trims the review's texts and fills empty lists.
func (in *ReviewInput) Normalize() {
	in.Summary = strings.TrimSpace(in.Summary)
	for i := range in.Comments {
		in.Comments[i].Path = strings.TrimSpace(in.Comments[i].Path)
		in.Comments[i].Body = strings.TrimSpace(in.Comments[i].Body)
	}
	if in.Comments == nil {
		in.Comments = []Comment{}
	}
	tests := []string{}
	for _, t := range in.MissingTests {
		if t = strings.TrimSpace(t); t != "" {
			tests = append(tests, t)
		}
	}
	in.MissingTests = tests
}

// SubmitReview stores a QA run's review. A run submits once.
func (s *Service) SubmitReview(ctx context.Context, run runs.Run, in ReviewInput) (Review, error) {
	if run.Role != runs.RoleQA || (run.ReviewRequestID == nil && run.ChangeSetID == nil) {
		return Review{}, core.Forbidden("Only QA runs submit reviews.")
	}
	limits := AgentLimits
	if run.PartID != nil {
		limits = PartLimits
	}
	if err := in.Check(limits); err != nil {
		return Review{}, err
	}
	for i := range in.Comments {
		in.Comments[i].Path = strings.TrimSpace(in.Comments[i].Path)
		in.Comments[i].Body = strings.TrimSpace(in.Comments[i].Body)
	}
	if in.Comments == nil {
		in.Comments = []Comment{}
	}
	if in.MissingTests == nil {
		in.MissingTests = []string{}
	}
	if run.PartID != nil {
		return s.submitPartReview(ctx, run, in)
	}
	comments, _ := json.Marshal(in.Comments)
	missing, _ := json.Marshal(in.MissingTests)
	var out Review
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		n, err := q.MarkRunSubmitted(ctx, run.ID)
		if err != nil {
			return err
		}
		if n == 0 {
			return runs.ErrAlreadySubmitted
		}
		rv, err := q.InsertReview(ctx, dbq.InsertReviewParams{
			RunID: &run.ID, ReviewRequestID: run.ReviewRequestID, ChangeSetID: run.ChangeSetID, Verdict: in.Verdict,
			Summary: strings.TrimSpace(in.Summary), Comments: comments, MissingTests: missing, Uncovered: []string{},
		})
		if err != nil {
			return err
		}
		out = ReviewFrom(rv)
		return core.WriteAudit(ctx, q, run.Actor(), "review.submit", rv.ID.String(), map[string]any{"verdict": in.Verdict, "comments": len(in.Comments)})
	})
	return out, err
}

// ReviewFrom is a stored review as people see it.
func ReviewFrom(r dbq.Review) Review {
	out := Review{
		ID: r.ID, RunID: r.RunID, ReviewRequestID: r.ReviewRequestID, ChangeSetID: r.ChangeSetID, SplitID: r.SplitID, Uncovered: r.Uncovered,
		Verdict: r.Verdict, Summary: r.Summary, CreatedAt: r.CreatedAt, EditedAt: r.EditedAt,
		Comments: []Comment{}, MissingTests: []string{},
	}
	if out.Uncovered == nil {
		out.Uncovered = []string{}
	}
	_ = json.Unmarshal(r.Comments, &out.Comments)
	_ = json.Unmarshal(r.MissingTests, &out.MissingTests)
	return out
}

// ReviewForRun returns a run's review, if it submitted one.
func (s *Service) ReviewForRun(ctx context.Context, runID uuid.UUID) (*Review, error) {
	r, err := s.q.ReviewForRun(ctx, &runID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	v := ReviewFrom(r)
	return &v, nil
}

// RawReviewInput is submit_review's input as it arrives. Models, small ones especially, often
// pass the comments as a JSON string instead of a list, or a line range instead of a line.
// DecodeReviewInput accepts those slips, so a review isn't lost over its shape.
type RawReviewInput struct {
	Verdict      string          `json:"verdict"`
	Summary      string          `json:"summary"`
	Comments     json.RawMessage `json:"comments,omitempty"`
	MissingTests json.RawMessage `json:"missingTests,omitempty"`
}

// ReviewInputSchema is the JSON schema submit_review shows the model. It asks for the clean
// shape, and allows the slips DecodeReviewInput repairs.
var ReviewInputSchema = json.RawMessage(`{
	"type": "object",
	"required": ["verdict", "summary"],
	"properties": {
		"verdict": {"type": "string", "enum": ["approve", "comment", "request_changes"]},
		"summary": {"type": "string", "description": "What the change does and your main points, in a few sentences: at most 400 characters. One part of a review in parts may take up to 4000, since the final run reads it."},
		"comments": {
			"type": ["array", "string"],
			"description": "A list of at most 15 comments, most important first.",
			"items": {
				"type": "object",
				"properties": {
					"path": {"type": "string", "description": "File path in the repository, e.g. stats/stats.go"},
					"line": {"type": ["integer", "string"], "description": "One line number in the new version of the file"},
					"severity": {"type": "string", "enum": ["blocker", "major", "minor", "nit"]},
					"body": {"type": "string", "description": "What to change and why, in at most 400 characters"}
				}
			}
		},
		"missingTests": {
			"type": ["array", "string"],
			"description": "Behaviour that should have a test and doesn't.",
			"items": {"type": "string"}
		}
	}
}`)

var lineRange = regexp.MustCompile(`("line"\s*:\s*)(\d+)\s*-\s*\d+`)

// DecodeReviewInput turns the raw input into a ReviewInput, repairing common slips. It
// returns an error the model can act on when the input can't be understood.
func DecodeReviewInput(raw RawReviewInput) (ReviewInput, error) {
	in := ReviewInput{Verdict: strings.ToLower(strings.TrimSpace(raw.Verdict)), Summary: raw.Summary}
	if b := modeljson.Unquote(raw.Comments); len(b) > 0 && string(b) != "null" {
		b = lineRange.ReplaceAll(b, []byte("${1}${2}")) // "line": 13-19 → "line": 13
		var items []map[string]any
		if err := json.Unmarshal(b, &items); err != nil {
			return in, core.Invalid(`comments must be a list like [{"path": "stats/stats.go", "line": 12, "severity": "major", "body": "…"}], with one line number each.`)
		}
		for _, it := range items {
			c := Comment{
				Path:     modeljson.String(it["path"], it["file"]),
				Line:     modeljson.Line(it["line"]),
				Severity: strings.ToLower(modeljson.String(it["severity"])),
				Body:     modeljson.String(it["body"], it["comment"], it["message"]),
			}
			in.Comments = append(in.Comments, c)
		}
	}
	if b := modeljson.Unquote(raw.MissingTests); len(b) > 0 && string(b) != "null" {
		if err := json.Unmarshal(b, &in.MissingTests); err != nil {
			var one string
			if json.Unmarshal(b, &one) != nil {
				return in, core.Invalid(`missingTests must be a list of strings.`)
			}
			in.MissingTests = []string{one}
		}
	}
	return in, nil
}
