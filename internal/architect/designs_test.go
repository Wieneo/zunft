package architect

import (
	"encoding/json"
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
