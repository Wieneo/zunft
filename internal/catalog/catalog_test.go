package catalog_test

import (
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"

	"zunft/internal/catalog"
	"zunft/internal/core"
	"zunft/internal/db/dbq"
	"zunft/internal/testdb"
)

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.email=t@example.com", "-c", "user.name=T"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func repo(t *testing.T, files map[string]string) (string, string) {
	dir := t.TempDir()
	git(t, dir, "init", "-q", "-b", "main")
	for name, content := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-q", "-m", "files")
	return dir, git(t, dir, "rev-parse", "HEAD")
}

var deployRepo = map[string]string{
	"apps/billing.yaml": `apiVersion: apps/v1
kind: Deployment
metadata:
  name: billing-api
  namespace: payments
  labels: { app.kubernetes.io/name: billing-api }
spec:
  template:
    spec:
      containers:
        - name: api
          image: ghcr.io/example-org/billing-api:1.4.2
          env:
            - { name: LEDGER_URL, value: "http://ledger-api.payments.svc:8080" }
            - { name: DOCS, value: "https://example.com/docs" }
---
apiVersion: v1
kind: Service
metadata: { name: billing-api }
`,
	"apps/ledger.yaml": `apiVersion: batch/v1
kind: CronJob
metadata: { name: ledger-api, namespace: payments }
spec:
  jobTemplate:
    spec:
      template:
        spec:
          containers: [{ name: job, image: "ghcr.io/example-org/ledger-api@sha256:abc" }]
`,
	"charts/reports/Chart.yaml":                "apiVersion: v2\nname: reports\nversion: 0.1.0\n",
	"charts/reports/values.yaml":               "image:\n  repository: ghcr.io/example-org/reports\n",
	"charts/reports/templates/deployment.yaml": "kind: Deployment\nmetadata:\n  name: {{ .Release.Name }}\n",
	"charts/common/Chart.yaml":                 "apiVersion: v2\nname: common\ntype: library\n",
	"vendor/x/deploy.yaml":                     "kind: Deployment\nmetadata: { name: vendored }\n",
	".github/CODEOWNERS":                       "* @example-org/payments\n/docs/ @example-org/writers\n",
	"monitoring/rules.yaml": `apiVersion: monitoring.coreos.com/v1
kind: PrometheusRule
metadata: { name: payments }
spec:
  groups:
    - name: billing
      rules:
        - alert: BillingErrors
          expr: sum(rate(http_requests_total{job="billing-api",code=~"5.."}[5m])) > 1
        - record: not-an-alert
          expr: up{job="ledger-api"}
`,
}

func TestApply(t *testing.T) {
	pool := testdb.New(t)
	c := core.New(pool, slog.Default())
	lena, _ := c.LoginOIDC(t.Context(), core.OIDCIdentity{Subject: "lena", DisplayName: "Lena"})
	r, err := dbq.New(pool).InsertRepo(t.Context(), dbq.InsertRepoParams{Name: "example-org/deploy", Remote: "https://example.com/deploy.git", DefaultBranch: "main"})
	if err != nil {
		t.Fatal(err)
	}
	cat := catalog.New(pool)
	found := []catalog.Found{
		{Service: "billing-api", Kind: "workload", Value: "payments/Deployment/billing-api", Rule: "k8s-workload"},
		{Service: "billing-api", Kind: "depends_on", Value: "ledger-api", Guess: true, Rule: "env-url"},
		{Service: "billing-api", Kind: "repo", Value: "example-org/billing", Guess: true, Rule: "image-name"},
		{Service: "tools", Kind: "repo", Value: "example-org/deploy", Guess: true, Rule: "repo-name"},
	}
	if added, removed, err := cat.Apply(t.Context(), r.ID, "aaa", found); err != nil || added != 4 || removed != 0 {
		t.Fatalf("first pass: %d added, %d removed, %v", added, removed, err)
	}
	unconfirmed, _ := cat.Unconfirmed(t.Context())
	if len(unconfirmed) != 3 {
		t.Fatalf("guesses wait: %+v", unconfirmed)
	}
	byValue := map[string]uuid.UUID{}
	for _, f := range unconfirmed {
		byValue[f.Value] = f.ID
	}
	// An engineer confirms one guess, rejects another and adds a fact of their own.
	if _, err := cat.Decide(t.Context(), lena, byValue["ledger-api"], true); err != nil {
		t.Fatal(err)
	}
	if _, err := cat.Decide(t.Context(), lena, byValue["example-org/billing"], false); err != nil {
		t.Fatal(err)
	}
	if _, err := cat.AddFact(t.Context(), lena, "billing-api", "owner", "@example-org/payments"); err != nil {
		t.Fatal(err)
	}

	// The next pass sees the same, except the guess about tools.
	if added, removed, err := cat.Apply(t.Context(), r.ID, "bbb", found[:3]); err != nil || added != 0 || removed != 1 {
		t.Fatalf("second pass: %d added, %d removed, %v", added, removed, err)
	}
	s, err := cat.Get(t.Context(), "billing-api")
	if err != nil {
		t.Fatal(err)
	}
	facts := map[string]string{}
	for _, f := range s.Facts {
		facts[f.Kind+" "+f.Value] = f.Status + "/" + f.Origin
	}
	want := map[string]string{
		"workload payments/Deployment/billing-api": "active/rule",
		"depends_on ledger-api":                    "active/guess", // confirmed stays confirmed
		"owner @example-org/payments":              "active/human",
	}
	if len(facts) != len(want) {
		t.Errorf("facts = %v (the rejected guess stays out)", facts)
	}
	for k, v := range want {
		if facts[k] != v {
			t.Errorf("%s: %s, want %s", k, facts[k], v)
		}
	}
	if _, err := cat.Get(t.Context(), "tools"); err == nil {
		t.Error("a service nothing points to any more goes away")
	}
	// The rejected guess isn't proposed again.
	if unconfirmed, _ := cat.Unconfirmed(t.Context()); len(unconfirmed) != 0 {
		t.Errorf("unconfirmed after the second pass: %+v", unconfirmed)
	}
}

// Facts the Indexer reported count at once; an engineer can reject one, and it stays rejected
// when the next summary reports it again (D81).
func TestAgentFacts(t *testing.T) {
	pool := testdb.New(t)
	c := core.New(pool, slog.Default())
	lena, _ := c.LoginOIDC(t.Context(), core.OIDCIdentity{Subject: "lena", DisplayName: "Lena"})
	r, err := dbq.New(pool).InsertRepo(t.Context(), dbq.InsertRepoParams{Name: "payments-deploy", Remote: "https://example.com/deploy.git", DefaultBranch: "main"})
	if err != nil {
		t.Fatal(err)
	}
	cat := catalog.New(pool)
	found := []catalog.Found{
		{Service: "billing-api", Kind: "workload", Value: "payments/Deployment/billing-api", Agent: true, Rule: "indexer"},
		{Service: "billing-api", Kind: "depends_on", Value: "ledger-api", Agent: true, Rule: "indexer"},
	}
	if _, _, err := cat.Apply(t.Context(), r.ID, "aaa", found); err != nil {
		t.Fatal(err)
	}
	s, _ := cat.Get(t.Context(), "billing-api")
	var dep catalog.Fact
	for _, f := range s.Facts {
		if f.Origin != "agent" || f.Status != "active" {
			t.Errorf("an agent's fact counts at once: %+v", f)
		}
		if f.Kind == "depends_on" {
			dep = f
		}
	}
	if _, err := cat.Decide(t.Context(), lena, dep.ID, false); err != nil {
		t.Fatalf("reject: %v", err)
	}
	if _, err := cat.Decide(t.Context(), lena, dep.ID, true); err == nil {
		t.Error("a rejected agent fact doesn't wait for a decision")
	}
	if _, _, err := cat.Apply(t.Context(), r.ID, "bbb", found); err != nil {
		t.Fatal(err)
	}
	s, _ = cat.Get(t.Context(), "billing-api")
	for _, f := range s.Facts {
		if f.Kind == "depends_on" && f.Status != "rejected" {
			t.Errorf("reported again, it stays rejected: %+v", f)
		}
	}
}
