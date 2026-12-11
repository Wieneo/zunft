package relations_test

import (
	"slices"
	"testing"

	"zunft/internal/relations"
)

func TestParsePython(t *testing.T) {
	got := relations.ParsePython(map[string][]byte{
		"pyproject.toml": []byte(`
[project]
name = "Acme_HTTP"
dependencies = ["requests>=2.31", "acme-auth[jwt]>=1.0; python_version > '3.9'"]

[project.optional-dependencies]
metrics = ["Acme.Metrics~=0.4"]

[dependency-groups]
dev = ["pytest", {include-group = "lint"}]
`),
		"tools/cli/pyproject.toml": []byte(`
[tool.poetry]
name = "acme-cli"

[tool.poetry.dependencies]
python = "^3.11"
acme-http = { path = "../.." }
click = "^8"

[tool.poetry.group.test.dependencies]
acme-fixtures = "*"
`),
		"requirements.txt": []byte(`
# pinned
acme_billing==3.2.0  # the client
-r requirements-dev.txt
-e git+https://gitlab.example.com/payments/ledger-client.git@v1#egg=ledger_client
git+https://gitlab.example.com/payments/unnamed.git@v2
./local/package
`),
		"setup.cfg": []byte(`
[metadata]
name = acme-legacy

[options]
install_requires =
    acme-auth>=1
    six
`),
		"setup.py": []byte(`setup(name="acme-old", install_requires=["acme-billing", 'pyyaml>=6'])`),
	})
	wantPkgs := []string{"acme-http", "acme-legacy", "acme-old", "acme-cli"}
	if !slices.Equal(got.Packages, wantPkgs) {
		t.Errorf("packages = %v, want %v", got.Packages, wantPkgs)
	}
	var reqs []string
	for _, r := range got.Requires {
		reqs = append(reqs, r.Name+" "+r.Path)
	}
	want := []string{
		"requests pyproject.toml", "acme-auth pyproject.toml", "acme-metrics pyproject.toml", "pytest pyproject.toml",
		"acme-billing requirements.txt", "ledger-client requirements.txt",
		"acme-auth setup.cfg", "six setup.cfg",
		"acme-billing setup.py", "pyyaml setup.py",
		"click tools/cli/pyproject.toml", "acme-fixtures tools/cli/pyproject.toml",
	}
	slices.Sort(reqs)
	slices.Sort(want)
	if !slices.Equal(reqs, want) {
		t.Errorf("requires:\n%v\nwant\n%v", reqs, want)
	}
}

func TestPythonFile(t *testing.T) {
	for p, want := range map[string]bool{
		"pyproject.toml": true, "services/api/pyproject.toml": true, "requirements-dev.txt": true,
		"requirements/base.in": true, "setup.cfg": true, "README.txt": false, ".venv/lib/x/setup.py": false,
		"vendor/pkg/pyproject.toml": false, "docs/notes.txt": false,
	} {
		if got := relations.PythonFile(p); got != want {
			t.Errorf("PythonFile(%q) = %v, want %v", p, got, want)
		}
	}
}
