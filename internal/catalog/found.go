// Package catalog is the service catalog (context-layer.md): the team's services and how each shows up
// elsewhere. The Indexer reports, for each repository, the services it sees there (D81); every
// fact records where it came from. An engineer's own facts and rejections are never overwritten.
package catalog

import (
	"regexp"
	"strings"
)

// Found is one fact about a service that the Indexer reported for a repository (D81), checked
// against the repository by Zunft: the file that shows it is in Path.
type Found struct {
	Service string
	Kind    string // repo, workload, image, chart, owner, depends_on, alert_rule
	Value   string
	// Agent: reported by an agent, used at once (origin agent); Guess: waits for an engineer.
	Agent bool
	Guess bool
	Path  string
	Rule  string // what linked it: indexer, or same-image
}

var nonName = regexp.MustCompile(`[^a-z0-9-]+`)

// Name turns a name into a service name: lower case, letters, digits and dashes.
func Name(s string) string {
	n := strings.Trim(nonName.ReplaceAllString(strings.ToLower(strings.TrimSpace(s)), "-"), "-")
	if len(n) > 63 {
		n = strings.TrimRight(n[:63], "-")
	}
	return n
}

// ImageName drops an image's tag and digest: ghcr.io/x/billing-api:1.2 is ghcr.io/x/billing-api.
func ImageName(ref string) string {
	ref, _, _ = strings.Cut(strings.TrimSpace(ref), "@")
	if i := strings.LastIndex(ref, ":"); i > strings.LastIndex(ref, "/") {
		ref = ref[:i]
	}
	return ref
}

// Workload brings a workload into the catalog's form, namespace/Kind/name, with - for a namespace
// the repository doesn't show; "" if it isn't one.
func Workload(w string) string {
	parts := strings.Split(strings.Trim(strings.TrimSpace(w), "/"), "/")
	for _, p := range parts {
		if strings.TrimSpace(p) == "" {
			return ""
		}
	}
	switch len(parts) {
	case 3:
		return strings.Join(parts, "/")
	case 2:
		return "-/" + strings.Join(parts, "/")
	}
	return ""
}
