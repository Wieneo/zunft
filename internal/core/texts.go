package core

import (
	"fmt"
	"unicode/utf8"
)

// TooLong reports a text an agent wrote for people that has more than max characters, naming
// its length so the agent knows how much to cut (D121): "summary is 1340 characters; at most
// 800". It counts characters, not bytes, so text outside ASCII isn't held to less.
func TooLong(what, text string, max int) (string, bool) {
	n := utf8.RuneCountInString(text)
	if n <= max {
		return "", false
	}
	return fmt.Sprintf("%s is %d characters; at most %d", what, n, max), true
}
