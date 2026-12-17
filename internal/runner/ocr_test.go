package runner

import (
	"strings"
	"testing"
)

const ocrJava = `{"status":"complete","comments":[
	{"path":"a.go","content":"nil dereference before the check","start_line":4,"severity":"high"},
	{"path":"b.go","content":"format string mismatch","start_line":9,"severity":"low"},
	{"path":"c.go","content":"unused assignment","start_line":1,"severity":"unknown"}
],"llm":{"model":"qwen3.5:4b"},"manifest":{"coverage":{"failed":[]}}}`

func TestParseOCR(t *testing.T) {
	res, err := parseOCR([]byte(ocrJava))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Findings) != 3 || res.Model != "qwen3.5:4b" || len(res.Unreviewed) != 0 {
		t.Fatalf("parse: %+v, %v", res, err)
	}
	// Most severe first.
	if res.Findings[0].Path != "a.go" || res.Findings[1].Path != "b.go" {
		t.Fatalf("severity order: %+v", res.Findings)
	}
}

func TestParseOCRFailed(t *testing.T) {
	for _, s := range []string{
		`{"status":"failed","message":"the model refused"}`,
		`{"status":"partial","message":"ran out of time"}`, // no files named
		`not json`,
	} {
		if _, err := parseOCR([]byte(s)); err == nil {
			t.Errorf("parse %q: want error", s)
		}
	}
	// Partial with the skipped files is a review, with those files unreviewed.
	res, err := parseOCR([]byte(`{"status":"partial","comments":[],"llm":{"model":"m"},
		"manifest":{"coverage":{"failed":[{"path":"api/a.go"}]}}}`))
	if err != nil || len(res.Unreviewed) != 1 || res.Unreviewed[0] != "api/a.go" {
		t.Fatalf("partial: %+v, %v", res, err)
	}
}

func TestOCRReviewInput(t *testing.T) {
	res, _ := parseOCR([]byte(ocrJava))
	in := ocrReviewInput(res)
	if in["verdict"] != "comment" {
		t.Fatalf("verdict: %v", in["verdict"])
	}
	comments := in["comments"].([]map[string]any)
	if len(comments) != 3 {
		t.Fatalf("comments: %v", comments)
	}
	c := comments[0]
	if c["path"] != "a.go" || c["line"] != 4 || c["severity"] != "major" {
		t.Fatalf("first comment: %+v", c)
	}
	if got := in["summary"].(string); !strings.Contains(got, "3 finding") {
		t.Fatalf("summary: %s", got)
	}
	if in["missingTests"].([]string) == nil {
		t.Fatal("missingTests must be a list")
	}
}

func TestOCRReviewInputApprove(t *testing.T) {
	res, _ := parseOCR([]byte(`{"status":"complete","comments":[],"llm":{"model":"m"},"manifest":{"coverage":{"failed":[]}}}`))
	in := ocrReviewInput(res)
	if in["verdict"] != "approve" || len(in["comments"].([]map[string]any)) != 0 {
		t.Fatalf("empty review: %+v", in)
	}
}

func TestOCRBackground(t *testing.T) {
	b := Briefing{Title: "Round amounts", Description: "Shows amounts in euros.\n" + strings.Repeat("x", 5000)}
	bg := ocrBackground(b, "Facts.")
	if !strings.HasPrefix(bg, "Facts.") || !strings.Contains(bg, "titled: Round amounts") || !strings.Contains(bg, "author describes it as:") {
		t.Fatalf("background: %.200s", bg)
	}
	if len([]rune(bg)) > maxBackgroundRunes {
		t.Fatalf("background too long: %d", len([]rune(bg)))
	}
	if got := ocrBackground(Briefing{}, "Facts."); got != "Facts." {
		t.Fatalf("without a title or description: %q", got)
	}
}

func TestOCRSeverity(t *testing.T) {
	for in, want := range map[string]string{
		"critical": "blocker", "high": "major", "high\n": "major", "medium": "minor", "low": "nit", "": "nit",
	} {
		if got := zunftSeverity(in); got != want {
			t.Errorf("zunftSeverity(%q) = %q, want %q", in, got, want)
		}
	}
}
