package engineer

import (
	"strings"
	"testing"
)

// The Engineer's texts are held to what a person sees of them without unfolding (D121), and the
// rejection names the length, so the agent knows how much to cut.
func TestResultLimits(t *testing.T) {
	err := ResultInput{Summary: strings.Repeat("s", 1340), Question: strings.Repeat("q", 801)}.Check()
	if err == nil || err.Error() != "summary is 1340 characters; at most 800; question is 801 characters; at most 800." {
		t.Errorf("too long: %v", err)
	}
	if err := (ResultInput{Summary: strings.Repeat("ä", 800), Question: strings.Repeat("q", 800)}).Check(); err != nil {
		t.Errorf("at the limit: %v", err)
	}
	if err := (ResultInput{Summary: "  "}).Check(); err == nil || err.Error() != "summary is missing." {
		t.Errorf("no summary: %v", err)
	}
}
