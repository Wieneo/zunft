// Package codeprint fingerprints the team's repositories so text that leaves the company can be checked
// for copied code or documents (egress.md, the code-fingerprint check). A fingerprint is the hash
// of every run of K words; a text that shares two consecutive runs with a repository repeats
// K+1 words of it in order, which a question written fresh for the outside doesn't.
package codeprint

import (
	"context"
	"encoding/binary"
	"errors"
	"hash/fnv"
	"path"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zunft/internal/db/dbq"
	"zunft/internal/repocache"
)

// K words make a shingle. Short enough to catch a copied line of code, long enough that ordinary
// technical prose doesn't repeat it by chance.
const K = 12

// MaxShingles bounds one repository's fingerprint (8 bytes each).
const MaxShingles = 4_000_000

const maxFile = 1 << 20

// words splits a text into lower-case words of letters, digits and underscores: the same code
// formatted differently, or quoted in a sentence, has the same words.
func words(text string) []string {
	return strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_'
	})
}

func shingle(ws []string) uint64 {
	h := fnv.New64a()
	for _, w := range ws {
		_, _ = h.Write([]byte(w))
		_, _ = h.Write([]byte{0})
	}
	return h.Sum64()
}

// Skipped are files that aren't ours or say nothing internal: licences, lock files, vendored and
// generated code, binaries.
func Skipped(p string) bool {
	base := strings.ToLower(path.Base(p))
	for _, prefix := range []string{"license", "licence", "copying", "notice", "authors"} {
		if strings.HasPrefix(base, prefix) {
			return true
		}
	}
	switch base {
	case "go.sum", "go.mod", "package-lock.json", "pnpm-lock.yaml", "yarn.lock", "cargo.lock", "poetry.lock", "uv.lock", "gemfile.lock", "composer.lock":
		return true
	}
	for _, suffix := range []string{".pb.go", "_gen.go", ".min.js", ".min.css", ".svg", ".png", ".jpg", ".jpeg", ".gif", ".ico", ".pdf", ".zip", ".gz", ".jar", ".woff", ".woff2", ".ttf"} {
		if strings.HasSuffix(base, suffix) {
			return true
		}
	}
	for _, dir := range []string{"vendor/", "node_modules/", "third_party/", ".git/"} {
		if strings.HasPrefix(p, dir) || strings.Contains(p, "/"+dir) {
			return true
		}
	}
	return false
}

// Build fingerprints a repository at a commit: the sorted, distinct shingles of its files.
func Build(ctx context.Context, dir, rev string) ([]uint64, error) {
	files, err := repocache.Files(ctx, dir, rev)
	if err != nil {
		return nil, err
	}
	seen := map[uint64]struct{}{}
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if f == "" || Skipped(f) {
			continue
		}
		b, err := repocache.ReadFile(ctx, dir, rev, f, maxFile+1)
		if err != nil || len(b) > maxFile || slices.Contains(b[:min(len(b), 8000)], 0) {
			continue // unreadable, too large, or binary
		}
		ws := words(string(b))
		for i := 0; i+K <= len(ws) && len(seen) < MaxShingles; i++ {
			seen[shingle(ws[i:i+K])] = struct{}{}
		}
	}
	out := make([]uint64, 0, len(seen))
	for h := range seen {
		out = append(out, h)
	}
	slices.Sort(out)
	return out, nil
}

func encode(hs []uint64) []byte {
	b := make([]byte, 8*len(hs))
	for i, h := range hs {
		binary.LittleEndian.PutUint64(b[8*i:], h)
	}
	return b
}

func decode(b []byte) []uint64 {
	hs := make([]uint64, len(b)/8)
	for i := range hs {
		hs[i] = binary.LittleEndian.Uint64(b[8*i:])
	}
	return hs
}

// Match is a passage a text shares with a repository.
type Match struct {
	Repo    string
	Passage string // the shared words, as they appear in the text's word list
}

// Overlap finds the first passage of at least K+1 words a text shares with one of the
// repositories, whose fingerprints are sorted.
func Overlap(prints map[string][]uint64, text string) (Match, bool) {
	ws := words(text)
	if len(ws) <= K {
		return Match{}, false
	}
	hs := make([]uint64, len(ws)-K+1)
	for i := range hs {
		hs[i] = shingle(ws[i : i+K])
	}
	repos := make([]string, 0, len(prints))
	for r := range prints {
		repos = append(repos, r)
	}
	slices.Sort(repos)
	for _, repo := range repos {
		set := prints[repo]
		has := func(h uint64) bool { _, ok := slices.BinarySearch(set, h); return ok }
		for i := 0; i+1 < len(hs); i++ {
			if !has(hs[i]) || !has(hs[i+1]) {
				continue
			}
			end := i + 1
			for end+1 < len(hs) && has(hs[end+1]) {
				end++
			}
			return Match{Repo: repo, Passage: strings.Join(ws[i:end+K], " ")}, true
		}
	}
	return Match{}, false
}

// Store keeps the fingerprints in Postgres: the worker builds them from the repo cache, the
// server checks text against them.
type Store struct {
	pool *pgxpool.Pool
	q    *dbq.Queries

	mu     sync.Mutex
	loaded map[uuid.UUID]loaded
	at     time.Time
}

type loaded struct {
	repo, commit string
	hashes       []uint64
}

func NewStore(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool, q: dbq.New(pool), loaded: map[uuid.UUID]loaded{}}
}

// Save replaces a repository's fingerprint.
func (s *Store) Save(ctx context.Context, repoID uuid.UUID, commit string, hashes []uint64) error {
	return s.q.SaveCodePrint(ctx, dbq.SaveCodePrintParams{RepoID: repoID, CommitSha: commit, Shingles: encode(hashes), Count: int32(len(hashes))})
}

// Commit returns the commit a repository's fingerprint was built from, "" if there's none.
func (s *Store) Commit(ctx context.Context, repoID uuid.UUID) (string, error) {
	c, err := s.q.CodePrintCommit(ctx, repoID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return c, err
}

// Overlap checks a text against every repository's fingerprint. The fingerprints are loaded
// once and reloaded when a repository's changes, checked at most every 30 seconds.
func (s *Store) Overlap(ctx context.Context, text string) (Match, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if time.Since(s.at) > 30*time.Second {
		heads, err := s.q.ListCodePrintCommits(ctx)
		if err != nil {
			return Match{}, false, err
		}
		next := map[uuid.UUID]loaded{}
		for _, h := range heads {
			if l, ok := s.loaded[h.RepoID]; ok && l.commit == h.CommitSha {
				l.repo = h.RepoName
				next[h.RepoID] = l
				continue
			}
			raw, err := s.q.GetCodePrint(ctx, h.RepoID)
			if err != nil {
				return Match{}, false, err
			}
			next[h.RepoID] = loaded{repo: h.RepoName, commit: h.CommitSha, hashes: decode(raw)}
		}
		s.loaded, s.at = next, time.Now()
	}
	prints := make(map[string][]uint64, len(s.loaded))
	for _, l := range s.loaded {
		prints[l.repo] = l.hashes
	}
	m, ok := Overlap(prints, text)
	return m, ok, nil
}
