package auth

import (
	"slices"
	"testing"
)

// Identity providers differ in how they send a list: as a list, or as one string.
func TestStringListClaim(t *testing.T) {
	claims := map[string]any{
		"groups": []any{"platform", 7, "payments"},
		"single": "platform",
		"number": 3,
	}
	for key, want := range map[string][]string{
		"groups": {"platform", "payments"}, "single": {"platform"}, "number": nil, "absent": nil,
	} {
		if got := stringListClaim(claims, key); !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", key, got, want)
		}
	}
	if got := stringClaim(claims, "number"); got != "" {
		t.Errorf("a claim that isn't a string reads as %q", got)
	}
	if got := firstNonEmpty("", "Lena", "lena"); got != "Lena" {
		t.Errorf("firstNonEmpty = %q", got)
	}
}
