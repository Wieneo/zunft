package indexer

import "testing"

func TestLocate(t *testing.T) {
	lines := []string{
		"apiVersion: apps/v1", // 1
		"kind: Deployment",
		"spec:",
		"  containers:",
		`    - image: "registry.example.com/payments/billing-api:1.4"`, // 5
		"      env:",
		"        - name: LEDGER_URL",
		"          value: http://ledger.payments.svc:8080", // 8
		"---",
		`    - image: "registry.example.com/payments/billing-api:1.4"`, // 10
	}
	for _, tc := range []struct {
		near  int
		quote string
		want  int
	}{
		{5, "registry.example.com/payments/billing-api", 5},
		{25, "registry.example.com/payments/billing-api", 10},      // the occurrence nearest the cited line
		{1, `image: registry.example.com/payments/billing-api`, 5}, // quote marks left out
		{8, "8: value:   http://LEDGER.payments.svc:8080", 8},      // a line number in front, spacing and case
		{3, "env:\n        - name: LEDGER_URL", 7},                 // several lines: the longest
		{1, "ghcr.io/example-org/other", 0},                        // not in the file
		{9, "---", 0},                                              // too short to stand for a reference
	} {
		if got := locate(lines, tc.near, tc.quote); got != tc.want {
			t.Errorf("locate(%d, %q) = %d, want %d", tc.near, tc.quote, got, tc.want)
		}
	}
}
