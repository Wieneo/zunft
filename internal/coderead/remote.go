package coderead

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"zunft/internal/core"
)

// The clones are the worker's, and the chat runs in the server: the worker serves the three reads
// on its internal port, and the server asks it. Both know ZUNFT_SECRET_KEY, and the token is
// derived from it, so there's no secret more to configure.

// Token is the server's token for the worker's code reads. Empty without a key: then the worker
// refuses every read.
func Token(secretKey string) string {
	if secretKey == "" {
		return ""
	}
	m := hmac.New(sha256.New, []byte(secretKey))
	m.Write([]byte("zunft code reads"))
	return hex.EncodeToString(m.Sum(nil))
}

type request struct {
	Repo    uuid.UUID `json:"repo"`
	Path    string    `json:"path"`
	From    int       `json:"from"`
	To      int       `json:"to"`
	Pattern string    `json:"pattern"`
	Files   string    `json:"files"`
	Max     int       `json:"max"`
}

// Handler serves a reader's reads under /code/v1/, for the holder of the token.
func Handler(r Reader, token string, log *slog.Logger) http.Handler {
	mux := http.NewServeMux()
	serve := func(name string, read func(ctx context.Context, in request) (any, error)) {
		mux.HandleFunc("POST /code/v1/"+name, func(w http.ResponseWriter, req *http.Request) {
			got, _ := strings.CutPrefix(req.Header.Get("Authorization"), "Bearer ")
			if token == "" || subtle.ConstantTimeCompare([]byte(got), []byte(token)) != 1 {
				http.Error(w, "invalid or missing token", http.StatusUnauthorized)
				return
			}
			var in request
			if err := json.NewDecoder(io.LimitReader(req.Body, 1<<20)).Decode(&in); err != nil {
				http.Error(w, "the request isn't JSON", http.StatusBadRequest)
				return
			}
			out, err := read(req.Context(), in)
			w.Header().Set("Content-Type", "application/json")
			if err != nil {
				// What the asker can act on goes back as it is; the rest stays in the log.
				status, msg := http.StatusInternalServerError, "Reading the repository failed."
				if ve, ok := errors.AsType[*core.ValidationError](err); ok {
					status, msg = http.StatusUnprocessableEntity, ve.Msg
				} else if errors.Is(err, core.ErrNotFound) {
					status, msg = http.StatusNotFound, "No such repository."
				} else {
					log.Warn("code read", "read", name, "repo", in.Repo, "err", err)
				}
				w.WriteHeader(status)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
				return
			}
			_ = json.NewEncoder(w).Encode(out)
		})
	}
	serve("list", func(ctx context.Context, in request) (any, error) { return r.List(ctx, in.Repo, in.Path) })
	serve("read", func(ctx context.Context, in request) (any, error) {
		return r.Read(ctx, in.Repo, in.Path, in.From, in.To)
	})
	serve("search", func(ctx context.Context, in request) (any, error) {
		return r.Search(ctx, in.Repo, in.Pattern, in.Path, in.Files, in.Max)
	})
	return mux
}

// Remote reads through a worker's Handler.
type Remote struct {
	// Base is the worker's internal address.
	Base   string
	Token  string
	Client *http.Client
}

func (c *Remote) call(ctx context.Context, name string, in request, out any) error {
	if c.Token == "" {
		return core.Invalid("Zunft can't read code here: it needs ZUNFT_SECRET_KEY.")
	}
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.Base, "/")+"/code/v1/"+name, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.Token)
	client := c.Client
	if client == nil {
		client = http.DefaultClient
	}
	res, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("code read: %w", err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if err != nil {
		return fmt.Errorf("code read: %w", err)
	}
	if res.StatusCode == http.StatusOK {
		return json.Unmarshal(raw, out)
	}
	var e struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(raw, &e)
	switch res.StatusCode {
	case http.StatusUnprocessableEntity:
		return core.Invalid(e.Error)
	case http.StatusNotFound:
		return core.ErrNotFound
	}
	return fmt.Errorf("code read: %d: %s", res.StatusCode, strings.TrimSpace(string(raw[:min(len(raw), 200)])))
}

func (c *Remote) List(ctx context.Context, repo uuid.UUID, dir string) (out Listing, err error) {
	return out, c.call(ctx, "list", request{Repo: repo, Path: dir}, &out)
}

func (c *Remote) Read(ctx context.Context, repo uuid.UUID, file string, from, to int) (out File, err error) {
	return out, c.call(ctx, "read", request{Repo: repo, Path: file, From: from, To: to}, &out)
}

func (c *Remote) Search(ctx context.Context, repo uuid.UUID, pattern, dir, files string, max int) (out Matches, err error) {
	return out, c.call(ctx, "search", request{Repo: repo, Pattern: pattern, Path: dir, Files: files, Max: max}, &out)
}
