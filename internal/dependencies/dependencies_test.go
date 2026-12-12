package dependencies

import (
	"slices"
	"testing"

	"github.com/google/uuid"
)

func TestCleanPaths(t *testing.T) {
	got, err := cleanPaths([]string{" ./go.sum", "go.mod", "go.mod", "", "web/package.json"})
	if err != nil || !slices.Equal(got, []string{"go.mod", "go.sum", "web/package.json"}) {
		t.Errorf("%v %v", got, err)
	}
	for _, bad := range []string{"../x", "/etc/passwd", ".git/config", "a/.git/x", "..", "a\\b"} {
		if _, err := cleanPaths([]string{bad}); err == nil {
			t.Errorf("%q passed", bad)
		}
	}
	if _, err := cleanPaths(nil); err == nil {
		t.Error("no files passed")
	}
}

// The keys change with anything the result depends on: repository, command, files, image.
func TestDependencyKeys(t *testing.T) {
	repo := uuid.New()
	files := []DependencyFile{{Path: "go.mod", Content: "module a\n"}}
	c1, k1 := DependencyKeys(repo, "go mod download", files, "runner:1")
	c2, k2 := DependencyKeys(repo, "go mod download", files, "runner:2")
	if c1 != c2 || k1 == k2 {
		t.Error("the image changes the cache key only")
	}
	if c3, _ := DependencyKeys(repo, "go mod download", []DependencyFile{{Path: "go.mod", Content: "module b\n"}}, "runner:1"); c3 == c1 {
		t.Error("other contents, same key")
	}
	if c4, _ := DependencyKeys(uuid.New(), "go mod download", files, "runner:1"); c4 == c1 {
		t.Error("another repository, same key")
	}
	// Path and content can't run into each other.
	a, _ := DependencyKeys(repo, "x", []DependencyFile{{Path: "a", Content: "bc"}}, "")
	b, _ := DependencyKeys(repo, "x", []DependencyFile{{Path: "ab", Content: "c"}}, "")
	if a == b {
		t.Error("ambiguous")
	}
}
