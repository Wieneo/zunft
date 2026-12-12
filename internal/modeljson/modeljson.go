// Package modeljson reads the JSON models send as tool arguments, which is often almost right: a
// list as a string, a line as "12-19", a field under another name.
package modeljson

import (
	"bytes"
	"encoding/json"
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
