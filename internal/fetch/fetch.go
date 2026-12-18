// Package fetch is the worker's side of dependency requests (D99): it tells a fetch sandbox
// what to run, keeps what the sandbox sends back, and hands it to the run that asked. Results
// stay on the worker that received them, named by what they hold, so an identical request later
// needs no fetch at all.
package fetch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"zunft/internal/core"
	"zunft/internal/dependencies"
	"zunft/internal/enum"
	"zunft/internal/runs"
)

// Store keeps fetch results on the worker's disk, by cache key, up to MaxBytes in all; the least
// recently used go first.
type Store struct {
	Dir      string
	MaxBytes int64
	mu       sync.Mutex
}

var keyPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

func (s *Store) path(key string) (string, error) {
	if !keyPattern.MatchString(key) {
		return "", fmt.Errorf("not a cache key: %q", key)
	}
	return filepath.Join(s.Dir, key+".tar.gz"), nil
}

// Has reports whether the store keeps a result.
func (s *Store) Has(key string) bool {
	p, err := s.path(key)
	if err != nil {
		return false
	}
	_, err = os.Stat(p)
	return err == nil
}

// ErrTooLarge: a result over the limit.
var ErrTooLarge = errors.New("the result is larger than allowed")

// Save keeps what r holds under key, at most limit bytes, and makes room by dropping the least
// recently used results.
func (s *Store) Save(key string, r io.Reader, limit int64) (int64, error) {
	p, err := s.path(key)
	if err != nil {
		return 0, err
	}
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return 0, err
	}
	f, err := os.CreateTemp(s.Dir, ".incoming-*")
	if err != nil {
		return 0, err
	}
	defer os.Remove(f.Name())
	n, err := io.Copy(f, io.LimitReader(r, limit+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return n, err
	}
	if n > limit {
		return n, ErrTooLarge
	}
	if err := os.Rename(f.Name(), p); err != nil {
		return n, err
	}
	s.evict(key)
	return n, nil
}

// Open opens a result, and marks it as used.
func (s *Store) Open(key string) (*os.File, int64, error) {
	p, err := s.path(key)
	if err != nil {
		return nil, 0, err
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, 0, err
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, 0, err
	}
	now := time.Now()
	_ = os.Chtimes(p, now, now)
	return f, fi.Size(), nil
}

// evict drops the least recently used results until the store fits, except keep.
func (s *Store) evict(keep string) {
	if s.MaxBytes <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := os.ReadDir(s.Dir)
	if err != nil {
		return
	}
	type result struct {
		path string
		size int64
		used time.Time
	}
	var all []result
	var total int64
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".tar.gz") {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		all = append(all, result{filepath.Join(s.Dir, e.Name()), fi.Size(), fi.ModTime()})
		total += fi.Size()
	}
	slices.SortFunc(all, func(a, b result) int { return a.used.Compare(b.used) })
	for _, r := range all {
		if total <= s.MaxBytes {
			return
		}
		if filepath.Base(r.path) == keep+".tar.gz" {
			continue
		}
		if os.Remove(r.path) == nil {
			total -= r.size
		}
	}
}

// Server serves fetch sandboxes and runs on the worker's internal port.
type Server struct {
	Runs         *runs.Service
	Dependencies *dependencies.Service
	Store        *Store
	// Holder names this worker; URL is its internal address as sandboxes reach it.
	Holder string
	URL    string
	// Env are NAME=value settings every fetch's command gets (ZUNFT_FETCH_ENV).
	Env []string
	// MaxBytes is the largest result; Timeout how long a command may run.
	MaxBytes int64
	Timeout  time.Duration
	Log      *slog.Logger
}

// Request is what the fetch sandbox is told (runner.FetchRequest on its side).
type Request struct {
	Command        string                        `json:"command"`
	Files          []dependencies.DependencyFile `json:"files"`
	Env            []string                      `json:"env"`
	TimeoutSeconds int                           `json:"timeoutSeconds"`
}

// Handler serves /fetch/v1/… to fetch sandboxes and /deps/v1/… to runs.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /fetch/v1/request", s.withFetch(func(w http.ResponseWriter, r *http.Request, d dependencies.DependencyRequest) {
		files, err := s.Dependencies.DependencyFiles(r.Context(), d.ID)
		if err != nil {
			s.Log.Error("fetch: the request's files", "request", d.ID, "err", err)
			http.Error(w, "Couldn't read the request.", http.StatusInternalServerError)
			return
		}
		writeJSON(w, Request{Command: d.Command, Files: files, Env: s.Env, TimeoutSeconds: int(s.Timeout.Seconds())})
	}))
	mux.HandleFunc("POST /fetch/v1/result", s.withFetch(s.receive))
	mux.HandleFunc("GET /deps/v1/{id}/result", s.download)
	return mux
}

// withFetch authenticates a fetch sandbox by its token.
func (s *Server) withFetch(h func(http.ResponseWriter, *http.Request, dependencies.DependencyRequest)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		d, err := s.Dependencies.FetchForToken(r.Context(), token)
		if err != nil {
			http.Error(w, "A token of a running fetch is required.", http.StatusUnauthorized)
			return
		}
		h(w, r, d)
	}
}

// receive takes the sandbox's result: "meta" ({exitCode, output}), then "result" (the archive).
func (s *Server) receive(w http.ResponseWriter, r *http.Request, d dependencies.DependencyRequest) {
	mr, err := r.MultipartReader()
	if err != nil {
		http.Error(w, "Expected a multipart form.", http.StatusBadRequest)
		return
	}
	var meta struct {
		ExitCode int    `json:"exitCode"`
		Output   string `json:"output"`
	}
	var size int64
	saved := false
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			http.Error(w, "Couldn't read the form: "+err.Error(), http.StatusBadRequest)
			return
		}
		switch part.FormName() {
		case "meta":
			if err := json.NewDecoder(io.LimitReader(part, 1<<20)).Decode(&meta); err != nil {
				http.Error(w, "The meta part must be JSON.", http.StatusBadRequest)
				return
			}
		case "result":
			size, err = s.Store.Save(d.CacheKey, part, s.MaxBytes)
			if errors.Is(err, ErrTooLarge) {
				_, _ = s.Dependencies.FailDependencies(r.Context(), d.ID, fmt.Sprintf("The command wrote more than %d MB; at most that much is allowed (ZUNFT_FETCH_MAX_MB).", s.MaxBytes>>20))
				http.Error(w, "The result is too large.", http.StatusRequestEntityTooLarge)
				return
			}
			if err != nil {
				s.Log.Error("fetch: keep the result", "request", d.ID, "err", err)
				http.Error(w, "Couldn't keep the result.", http.StatusInternalServerError)
				return
			}
			saved = true
		}
		part.Close()
	}
	if !saved {
		http.Error(w, "The result part is missing.", http.StatusBadRequest)
		return
	}
	if _, err := s.Dependencies.FinishDependencyFetch(context.WithoutCancel(r.Context()), d.ID, dependencies.FetchResult{
		Holder: s.Holder, HolderURL: s.URL, Bytes: size, ExitCode: meta.ExitCode, Output: meta.Output,
	}); err != nil {
		s.Log.Error("fetch: record the result", "request", d.ID, "err", err)
		http.Error(w, "Couldn't record the result.", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// download hands a run the result of one of its requests that went through without a person.
func (s *Server) download(w http.ResponseWriter, r *http.Request) {
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	run, err := s.Runs.ActiveRunForToken(r.Context(), token)
	if err != nil {
		http.Error(w, "A token of an active run is required.", http.StatusUnauthorized)
		return
	}
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	d, err := s.Dependencies.DependencyRequest(r.Context(), id)
	if errors.Is(err, core.ErrNotFound) || (err == nil && d.RunID != run.ID) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.Log.Error("fetch: download", "request", id, "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if d.Status != enum.DependencyReady || !d.Automatic {
		http.Error(w, "The request has no result to unpack.", http.StatusConflict)
		return
	}
	if d.Holder != s.Holder {
		http.Error(w, "Another worker keeps this result: "+d.HolderURL, http.StatusConflict)
		return
	}
	f, size, err := s.Store.Open(d.CacheKey)
	if err != nil {
		_, _ = s.Dependencies.FailDependencies(r.Context(), d.ID, "The worker no longer keeps the result; ask again.")
		http.Error(w, "The result is gone.", http.StatusGone)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Length", fmt.Sprint(size))
	_, _ = io.Copy(w, f)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
