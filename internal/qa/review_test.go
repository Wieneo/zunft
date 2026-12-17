package qa

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDecodeReviewInput(t *testing.T) {
	in, err := DecodeReviewInput(RawReviewInput{
		Verdict: " Request_Changes ", Summary: "s",
		Comments:     json.RawMessage(`[{"file": "a.go", "line": "12-14", "severity": "MAJOR", "comment": "fix it"}]`),
		MissingTests: json.RawMessage(`["one", "two"]`),
	})
	if err != nil {
		t.Fatal(err)
	}
	c := in.Comments[0]
	if in.Verdict != "request_changes" || c.Path != "a.go" || c.Line != 12 || c.Severity != "major" || c.Body != "fix it" || len(in.MissingTests) != 2 {
		t.Errorf("decoded %+v", in)
	}
	if err := in.Check(AgentLimits); err != nil {
		t.Errorf("a repaired review must pass the checks: %v", err)
	}

	// Beyond repair: a clear message the model can act on.
	_, err = DecodeReviewInput(RawReviewInput{Verdict: "comment", Summary: "s", Comments: json.RawMessage(`"see above"`)})
	if err == nil || !strings.Contains(err.Error(), "comments must be a list") {
		t.Errorf("unreadable comments: %v", err)
	}
}

// An agent's review is held to what a person sees of it without unfolding (D121), and the
// rejection names the length, so the agent knows how much to cut. A part's summary is for the
// final run and an engineer's edit is theirs to word: both keep the room they had.
func TestReviewLimits(t *testing.T) {
	long := ReviewInput{
		Verdict: "comment", Summary: strings.Repeat("s", 401),
		Comments: []Comment{{Path: "a.go", Line: 1, Severity: "minor", Body: strings.Repeat("b", 401)}},
	}
	got := strings.Join(long.Problems(AgentLimits), "; ")
	if got != "summary is 401 characters; at most 400; comment 1: body is 401 characters; at most 400" {
		t.Errorf("an agent's review: %q", got)
	}
	if got := strings.Join(long.Problems(PartLimits), "; "); got != "comment 1: body is 401 characters; at most 400" {
		t.Errorf("a part's review: %q", got)
	}
	if got := long.Problems(PersonLimits); len(got) != 0 {
		t.Errorf("an engineer's edit: %q", got)
	}
	fits := ReviewInput{Verdict: "approve", Summary: strings.Repeat("ä", 400)}
	if got := fits.Problems(AgentLimits); len(got) != 0 {
		t.Errorf("400 characters outside ASCII fit: %q", got)
	}
	// The schema states the limits the check holds the agent to.
	for _, want := range []string{"at most 400 characters", "up to 4000"} {
		if !strings.Contains(string(ReviewInputSchema), want) {
			t.Errorf("the schema doesn't say %q", want)
		}
	}
}
