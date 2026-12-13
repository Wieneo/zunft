// Package modeljson reads the JSON models send as tool arguments, which is often almost right: a
// list as a string, a line as "12-19", a field under another name.
package modeljson

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
)

// Unquote returns the JSON inside a JSON string, or the input as it is.
func Unquote(b json.RawMessage) json.RawMessage {
	b = bytes.TrimSpace(b)
	if len(b) > 0 && b[0] == '"' {
		var s string
		if json.Unmarshal(b, &s) == nil {
			s = strings.TrimSpace(s)
			if strings.HasPrefix(s, "[") {
				return json.RawMessage(s)
			}
		}
	}
	return b
}

// String is the first of the values that is a non-empty string, else "".
func String(vals ...any) string {
	for _, v := range vals {
		if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}

// Line reads a line number from a number or a string such as "12" or "12-19".
func Line(v any) int {
	switch x := v.(type) {
	case float64:
		return int(x)
	case string:
		n := 0
		for _, r := range strings.TrimSpace(x) {
			if r < '0' || r > '9' {
				break
			}
			n = n*10 + int(r-'0')
		}
		return n
	}
	return 0
}

// LineNumber is a line in a file as a tool argument. Models send 12, "12" or "12-14"; it's the
// first number. A tool that takes one must say so in its schema too (integer or string), since
// the harness checks arguments against the schema before Zunft sees them.
type LineNumber int

func (n *LineNumber) UnmarshalJSON(b []byte) error {
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		return errors.New("expected a line number")
	}
	*n = LineNumber(Line(v))
	return nil
}

// Arguments reads an agent's answer that is a tool call written out instead of made: nothing but
// one JSON object, bare or in one code fence. The object is the tool's arguments, or wraps them
// the way models write calls: {"name": "submit_review", "arguments": {…}}. ok is false for
// anything else: prose around it, several objects, a call of another tool.
func Arguments(answer, tool string) (args map[string]any, ok bool) {
	s := strings.TrimSpace(answer)
	if strings.HasPrefix(s, "```") {
		first, rest, found := strings.Cut(s, "\n")
		if !found || strings.ContainsAny(strings.TrimPrefix(first, "```"), " {") || !strings.HasSuffix(rest, "```") {
			return nil, false
		}
		s = strings.TrimSpace(strings.TrimSuffix(rest, "```"))
	}
	obj, ok := object(s, true)
	if !ok {
		return nil, false
	}
	// A call written out: the name, and the arguments as an object or as a JSON string.
	if fn, isMap := obj["function"].(map[string]any); isMap && len(obj) <= 3 {
		obj = fn
	}
	name := String(obj["name"], obj["tool"], obj["function"])
	for _, key := range []string{"arguments", "input", "parameters", "args"} {
		inner, has := obj[key]
		if !has || name == "" {
			continue
		}
		if !strings.HasSuffix(name, tool) {
			return nil, false
		}
		switch v := inner.(type) {
		case map[string]any:
			obj = v
		case string:
			if obj, ok = object(v, true); !ok {
				return nil, false
			}
		default:
			return nil, false
		}
		break
	}
	return obj, len(obj) > 0
}

// FirstObject is the first JSON object in a text, such as the example in a reminder.
func FirstObject(text string) (map[string]any, bool) {
	i := strings.Index(text, "{")
	if i < 0 {
		return nil, false
	}
	return object(text[i:], false)
}

// object reads a JSON object from the start of s; with whole, s must hold nothing else.
func object(s string, whole bool) (map[string]any, bool) {
	dec := json.NewDecoder(strings.NewReader(s))
	var obj map[string]any
	if err := dec.Decode(&obj); err != nil || obj == nil {
		return nil, false
	}
	if whole {
		if _, err := dec.Token(); err != io.EOF {
			return nil, false
		}
	}
	return obj, true
}
