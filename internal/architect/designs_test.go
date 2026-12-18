package architect

import (
	"encoding/json"
	"strings"
	"testing"
)

// The slips a small model made in the e2e run: no repository in the evidence, risks as one string,
// the recommendation as a string, done criteria as one string.
func TestDecodeDesignInput(t *testing.T) {
	var raw RawDesignInput
	if err := json.Unmarshal([]byte(`{
		"summary": "Greet by name.",
		"recommended": "1",
		"risks": "No migration needed.",
		"options": [
			{"name": "In greeting()", "description": "Check os.Args first.", "pros": "one place",
			 "evidence": {"file": "/home/agent/work/repo/main.go", "line": "13-18", "text": "func greeting() string {"}},
			{"title": "A helper", "approach": "Extract a helper.",
			 "evidence": "[{\"path\": \"../neighbours/deploy/greeter.yaml\", \"line\": 9, \"quote\": \"- name: GREETING\"}]"}
		],
		"tickets": "[{\"title\": \"Greet by name\", \"description\": \"Use os.Args[1].\", \"done\": \"greeter Ada prints hello Ada\"}]"
	}`), &raw); err != nil {
		t.Fatal(err)
	}
	in, err := DecodeDesignInput(raw)
	if err != nil {
		t.Fatal(err)
	}
	if in.Recommended != 1 || len(in.Risks) != 1 || len(in.Options) != 2 || len(in.Tickets) != 1 {
		t.Fatalf("decoded = %+v", in)
	}
	o := in.Options[0]
	if o.Title != "In greeting()" || o.Approach != "Check os.Args first." || len(o.Pros) != 1 || len(o.Evidence) != 1 {
		t.Errorf("option 0 = %+v", o)
	}
	if e := o.Evidence[0]; e.Path != "/home/agent/work/repo/main.go" || e.Line != 13 || e.Quote != "func greeting() string {" || e.Repo != "" {
		t.Errorf("evidence = %+v", e)
	}
	if tk := in.Tickets[0]; tk.Title != "Greet by name" || len(tk.Done) != 1 {
		t.Errorf("ticket = %+v", tk)
	}
	for path, want := range map[string][2]string{
		"/home/agent/work/repo/main.go":               {"", "main.go"},
		"home/agent/work/repo/main.go":                {"", "main.go"},
		"home/agent/work/neighbours/deploy/a/b.yaml":  {"deploy", "a/b.yaml"},
		"./cmd/app/main.go":                           {"", "cmd/app/main.go"},
		"../neighbours/deploy/greeter.yaml":           {"deploy", "greeter.yaml"},
		"/home/agent/work/neighbours/deploy/a/b.yaml": {"deploy", "a/b.yaml"},
		"internal/webhooks/handler.go":                {"", "internal/webhooks/handler.go"},
	} {
		if r, rel := placeIn(path); r != want[0] || rel != want[1] {
			t.Errorf("placeIn(%q) = %q, %q; want %q, %q", path, r, rel, want[0], want[1])
		}
	}
}

// The design's summary and each option's approach are held to what a person sees of them
// without unfolding (D121); a ticket's description, the Engineer's brief, keeps its room.
func TestDesignLimits(t *testing.T) {
	in := DesignInput{
		Summary: strings.Repeat("s", 501),
		Options: []DesignOption{{
			Title: "One way", Approach: strings.Repeat("a", 912),
			Evidence: []DesignEvidence{{Repo: "app", Path: "main.go", Line: 1, Quote: "package main"}},
		}},
		Tickets: []DesignTicket{{Title: "Do it", Repo: "app", Description: strings.Repeat("d", 8000), Done: []string{"done"}}},
	}
	got := strings.Join(in.Problems([]string{"app"}), "; ")
	if got != "summary is 501 characters; at most 500; option 0's approach is 912 characters; at most 500" {
		t.Errorf("problems = %q", got)
	}
	in.Summary, in.Options[0].Approach = strings.Repeat("s", 500), strings.Repeat("a", 500)
	if got := in.Problems([]string{"app"}); len(got) != 0 {
		t.Errorf("at the limits: %q", got)
	}
	if n := strings.Count(string(DesignInputSchema), "at most 500 characters"); n != 2 {
		t.Errorf("the schema states the limit %d times, want 2 (summary and approach)", n)
	}
}

// A ticket may build on an earlier one (D144): dependsOn is its number from 1, so a ticket can
// depend on any ticket before it, and on none after.
func TestDesignTicketDependencies(t *testing.T) {
	base := func(tickets []DesignTicket) DesignInput {
		return DesignInput{
			Summary: "Move the greeting into greeter.", Recommended: 0,
			Options: []DesignOption{{Title: "One way", Approach: "Extract a helper.",
				Evidence: []DesignEvidence{{Repo: "app", Path: "main.go", Line: 1, Quote: "package main"}}}},
			Tickets: tickets,
		}
	}
	at := func(n int, repo string) DesignTicket {
		return DesignTicket{Title: "Task", Repo: repo, Description: "Change it", Done: []string{"it works"}, DependsOn: n}
	}
	repos := []string{"app", "api"}
	// A ticket can depend on any earlier one: the second on the first.
	in := base([]DesignTicket{at(0, "app"), at(1, "api")})
	if got := in.Problems(repos); len(got) != 0 {
		t.Errorf("second depends on the first: %q", got)
	}
	// The first can't depend on anything.
	in = base([]DesignTicket{at(1, "app"), at(0, "api")})
	if got := in.Problems(repos); len(got) != 1 || !strings.Contains(got[0], "dependsOn") {
		t.Errorf("first depends on a later ticket: %q", got)
	}
	// A ticket can't depend on a later one (that would be a circle).
	in = base([]DesignTicket{at(2, "app"), at(0, "api")})
	if got := in.Problems(repos); len(got) != 1 || !strings.Contains(got[0], "dependsOn") {
		t.Errorf("first depends on the second: %q", got)
	}
}
