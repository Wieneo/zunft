package goproxy

import (
	"context"
	"os"
	"slices"
	"strings"

	"zunft/internal/gitx"
)

// GoSum reads every go.sum file of a repository at a branch, tag or commit and returns the
// module versions they list, as "path@version". A bare partial clone fetches only what it
// needs: the trees and the go.sum files. header goes with every request to the remote.
func GoSum(ctx context.Context, remote, header, ref string) ([]string, error) {
	dir, err := os.MkdirTemp("", "zunft-gosum-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	if _, err := gitx.Git(ctx, "", header, "clone", "--quiet", "--bare", "--filter=blob:none", remote, dir); err != nil {
		return nil, err
	}
	return GoSumIn(ctx, dir, header, ref)
}

// GoSumIn reads the go.sum files at a ref in a clone, e.g. the repo cache's.
func GoSumIn(ctx context.Context, dir, header, ref string) ([]string, error) {
	sha, err := gitx.Resolve(ctx, dir, header, ref)
	if err != nil {
		return nil, err
	}
	files, err := gitx.Git(ctx, dir, "", "ls-tree", "-r", "--name-only", sha)
	if err != nil {
		return nil, err
	}
	var out []string
	for f := range strings.SplitSeq(files, "\n") {
		if (f != "go.sum" && !strings.HasSuffix(f, "/go.sum")) || strings.Contains(f, "vendor/") || strings.Contains(f, "testdata/") {
			continue
		}
		content, err := gitx.Git(ctx, dir, header, "show", sha+":"+f)
		if err != nil {
			return nil, err
		}
		out = append(out, ParseGoSum(content)...)
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// ParseGoSum returns the module versions of a go.sum file as "path@version". A "/go.mod"
// line counts for its module version too: the go command fetches the .mod file for it.
func ParseGoSum(content string) []string {
	var out []string
	for line := range strings.SplitSeq(content, "\n") {
		f := strings.Fields(line)
		if len(f) != 3 {
			continue
		}
		out = append(out, f[0]+"@"+strings.TrimSuffix(f[1], "/go.mod"))
	}
	return out
}
