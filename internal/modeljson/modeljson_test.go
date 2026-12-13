package modeljson

import (
	"reflect"
	"testing"
)

// An answer that is a tool call written out is read as that call; anything else isn't.
func TestArguments(t *testing.T) {
	want := map[string]any{"verdict": "approve", "summary": "Renames hello to greet."}
	for name, answer := range map[string]string{
		"bare":          `{"verdict": "approve", "summary": "Renames hello to greet."}`,
		"fenced":        "```json\n{\"verdict\": \"approve\", \"summary\": \"Renames hello to greet.\"}\n```",
		"plain fence":   "```\n{\"verdict\": \"approve\", \"summary\": \"Renames hello to greet.\"}\n```\n",
		"as a call":     `{"name": "mcp__zunft__submit_review", "arguments": {"verdict": "approve", "summary": "Renames hello to greet."}}`,
		"string inside": `{"tool": "submit_review", "input": "{\"verdict\": \"approve\", \"summary\": \"Renames hello to greet.\"}"}`,
		"function":      `{"type": "function", "function": {"name": "submit_review", "arguments": {"verdict": "approve", "summary": "Renames hello to greet."}}}`,
	} {
		if got, ok := Arguments(answer, "submit_review"); !ok || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %v, %v", name, got, ok)
		}
	}
	for name, answer := range map[string]string{
		"prose":           "Done.",
		"prose around it": `Here is my review: {"verdict": "approve", "summary": "Fine."}`,
		"two objects":     `{"verdict": "approve"} {"summary": "Fine."}`,
		"another tool":    `{"name": "search_memory", "arguments": {"query": "greeting"}}`,
		"a list":          `[{"verdict": "approve"}]`,
		"empty":           `{}`,
		"open fence":      "```json\n{\"verdict\": \"approve\"}",
		"nothing":         "",
	} {
		if got, ok := Arguments(answer, "submit_review"); ok {
			t.Errorf("%s: taken as arguments: %v", name, got)
		}
	}
}

func TestFirstObject(t *testing.T) {
	got, ok := FirstObject(`Call the tool now. Its arguments look like this: {"verdict": "comment", "comments": [{"line": 12}]}. comments is a list.`)
	if !ok || got["verdict"] != "comment" || len(got["comments"].([]any)) != 1 {
		t.Errorf("FirstObject = %v, %v", got, ok)
	}
	if _, ok := FirstObject("no object here"); ok {
		t.Error("an object where there is none")
	}
}
