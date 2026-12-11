package relations

import (
	"context"
	"encoding/json"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/pelletier/go-toml/v2"

	"zunft/internal/db/dbq"
)

// Python is what a repository's Python packaging files say (D89): the packages it is, and the
// packages it requires with the file that requires each. A repository that requires another
// repository's package uses it as a library.
type Python struct {
	Packages []string        `json:"packages"`
	Requires []PyRequirement `json:"requires"`
}

type PyRequirement struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// PythonFile reports whether a path is a packaging file ParsePython reads: pyproject.toml,
// setup.cfg, setup.py and requirements files, outside virtualenvs, vendored and generated code.
func PythonFile(p string) bool {
	for _, dir := range strings.Split(path.Dir(p), "/") {
		switch dir {
		case "vendor", "node_modules", "site-packages", ".venv", "venv", ".tox", "third_party", "testdata":
			return false
		}
	}
	base := path.Base(p)
	switch base {
	case "pyproject.toml", "setup.cfg", "setup.py":
		return true
	}
	if !strings.HasSuffix(base, ".txt") && !strings.HasSuffix(base, ".in") {
		return false
	}
	return strings.HasPrefix(base, "requirements") || path.Base(path.Dir(p)) == "requirements"
}

// PyName normalises a package name as PyPI does (PEP 503): lower case, runs of -, _ and . as one -.
func PyName(name string) string {
	return strings.Trim(pySeparators.ReplaceAllString(strings.ToLower(strings.TrimSpace(name)), "-"), "-")
}

var (
	pySeparators = regexp.MustCompile(`[-_.]+`)
	// The name a requirement starts with (PEP 508), before extras, versions and markers.
	pyRequirement = regexp.MustCompile(`^\s*([A-Za-z0-9][A-Za-z0-9._-]*)`)
	pyEgg         = regexp.MustCompile(`#egg=([A-Za-z0-9][A-Za-z0-9._-]*)`)
	pyURL         = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*://`)
	setupName     = regexp.MustCompile(`\bname\s*=\s*['"]([A-Za-z0-9][A-Za-z0-9._-]*)['"]`)
	setupRequires = regexp.MustCompile(`(?s)\binstall_requires\s*=\s*\[(.*?)\]`)
	pyQuoted      = regexp.MustCompile(`['"]([^'"]+)['"]`)
)

// ParsePython reads a repository's packaging files, by path: the packages they declare and the
// packages they require. Unreadable files are skipped.
func ParsePython(files map[string][]byte) Python {
	out := Python{Packages: []string{}, Requires: []PyRequirement{}}
	seenPkg, seenReq := map[string]bool{}, map[string]bool{}
	pkg := func(name string) {
		if n := PyName(name); n != "" && !seenPkg[n] {
			seenPkg[n] = true
			out.Packages = append(out.Packages, n)
		}
	}
	req := func(spec, file string) {
		spec = strings.TrimSpace(spec)
		var name string
		switch m := pyEgg.FindStringSubmatch(spec); {
		case m != nil:
			name = m[1]
		case strings.HasPrefix(spec, "-") || strings.HasPrefix(spec, ".") || strings.HasPrefix(spec, "/") || pyURL.MatchString(spec):
			return // an option, a local path, or a URL without a name
		default:
			if m := pyRequirement.FindStringSubmatch(spec); m != nil {
				name = m[1]
			}
		}
		if n := PyName(name); n != "" && n != "python" && !seenReq[n+" "+file] {
			seenReq[n+" "+file] = true
			out.Requires = append(out.Requires, PyRequirement{Name: n, Path: file})
		}
	}
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	slices.Sort(paths)
	for _, p := range paths {
		data := files[p]
		switch path.Base(p) {
		case "pyproject.toml":
			parsePyproject(data, p, pkg, req)
		case "setup.cfg":
			parseSetupCfg(string(data), p, pkg, req)
		case "setup.py":
			if m := setupName.FindStringSubmatch(string(data)); m != nil {
				pkg(m[1])
			}
			if m := setupRequires.FindStringSubmatch(string(data)); m != nil {
				for _, q := range pyQuoted.FindAllStringSubmatch(m[1], -1) {
					req(q[1], p)
				}
			}
		default:
			for _, line := range strings.Split(string(data), "\n") {
				line, _, _ = strings.Cut(line, " #")
				if line = strings.TrimSpace(line); line == "" || strings.HasPrefix(line, "#") {
					continue
				}
				if rest, ok := strings.CutPrefix(line, "-e "); ok {
					line = rest
				}
				req(line, p)
			}
		}
	}
	// What a repository requires of itself isn't a link.
	out.Requires = slices.DeleteFunc(out.Requires, func(r PyRequirement) bool { return seenPkg[r.Name] })
	return out
}

func parsePyproject(data []byte, file string, pkg func(string), req func(string, string)) {
	var doc struct {
		Project struct {
			Name                 string              `toml:"name"`
			Dependencies         []string            `toml:"dependencies"`
			OptionalDependencies map[string][]string `toml:"optional-dependencies"`
		} `toml:"project"`
		DependencyGroups map[string][]any `toml:"dependency-groups"`
		Tool             struct {
			Poetry struct {
				Name            string         `toml:"name"`
				Dependencies    map[string]any `toml:"dependencies"`
				DevDependencies map[string]any `toml:"dev-dependencies"`
				Group           map[string]struct {
					Dependencies map[string]any `toml:"dependencies"`
				} `toml:"group"`
			} `toml:"poetry"`
		} `toml:"tool"`
	}
	if toml.Unmarshal(data, &doc) != nil {
		return
	}
	pkg(doc.Project.Name)
	pkg(doc.Tool.Poetry.Name)
	for _, d := range doc.Project.Dependencies {
		req(d, file)
	}
	for _, ds := range doc.Project.OptionalDependencies {
		for _, d := range ds {
			req(d, file)
		}
	}
	for _, ds := range doc.DependencyGroups {
		for _, d := range ds {
			if s, ok := d.(string); ok { // {include-group = …} entries name groups, not packages
				req(s, file)
			}
		}
	}
	poetry := []map[string]any{doc.Tool.Poetry.Dependencies, doc.Tool.Poetry.DevDependencies}
	for _, g := range doc.Tool.Poetry.Group {
		poetry = append(poetry, g.Dependencies)
	}
	for _, deps := range poetry {
		for name := range deps {
			req(name, file)
		}
	}
}

// parseSetupCfg reads [metadata] name and [options] install_requires, the two keys that matter,
// from a setup.cfg (INI, values continued on indented lines).
func parseSetupCfg(data, file string, pkg func(string), req func(string, string)) {
	section, key := "", ""
	for _, line := range strings.Split(data, "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, ";"):
			continue
		case strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]"):
			section, key = strings.Trim(trimmed, "[]"), ""
			continue
		case line[0] == ' ' || line[0] == '\t':
			if section == "options" && key == "install_requires" {
				req(trimmed, file)
			}
			continue
		}
		k, v, ok := strings.Cut(trimmed, "=")
		if !ok {
			continue
		}
		key, v = strings.TrimSpace(k), strings.TrimSpace(v)
		switch {
		case section == "metadata" && key == "name":
			pkg(v)
		case section == "options" && key == "install_requires" && v != "":
			req(v, file)
		}
	}
}

// RecordPython stores what a repository's packaging files say; without any, it's empty.
func (s *Service) RecordPython(ctx context.Context, repo uuid.UUID, files map[string][]byte) error {
	py := ParsePython(files)
	raw := []byte("{}")
	if len(py.Packages) > 0 || len(py.Requires) > 0 {
		var err error
		if raw, err = json.Marshal(py); err != nil {
			return err
		}
	}
	return s.q.SetRepoPython(ctx, dbq.SetRepoPythonParams{ID: repo, Python: raw})
}
