package runs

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
	if err := in.Check(); err != nil {
		t.Errorf("a repaired review must pass the checks: %v", err)
	}

	// Beyond repair: a clear message the model can act on.
	_, err = DecodeReviewInput(RawReviewInput{Verdict: "comment", Summary: "s", Comments: json.RawMessage(`"see above"`)})
	if err == nil || !strings.Contains(err.Error(), "comments must be a list") {
		t.Errorf("unreadable comments: %v", err)
	}
}
