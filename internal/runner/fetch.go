package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"mime/multipart"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// `zunft fetch` runs in a fetch sandbox (D99): a sandbox that reaches the internet but holds
// none of the repository's code. It writes the dependency files a run asked for into an empty
// checkout, runs the command the run asked for, and sends the worker everything the command
// wrote under the home directory.

// FetchEnv is the fetch sandbox's configuration, from environment variables the sandbox sets.
type FetchEnv struct {
	Token string // ZUNFT_FETCH_TOKEN
	URL   string // ZUNFT_FETCH_URL: the worker's internal address
}

func FetchEnvFromOS() FetchEnv {
	return FetchEnv{Token: os.Getenv("ZUNFT_FETCH_TOKEN"), URL: strings.TrimRight(os.Getenv("ZUNFT_FETCH_URL"), "/")}
}

// FetchRequest is what the worker tells the fetch sandbox (fetch.Request on the worker's side).
type FetchRequest struct {
	Command string `json:"command"`
	Files   []struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	} `json:"files"`
	// Env are NAME=value settings for the command (ZUNFT_FETCH_ENV), e.g. HTTPS_PROXY. Whatever
	// the command runs can read them, install scripts of the packages it fetches too.
	Env            []string `json:"env"`
	TimeoutSeconds int      `json:"timeoutSeconds"`
}

// The most of the command's output that goes back.
const fetchOutputLimit = 64 << 10

// Fetch does one fetch.
func Fetch(ctx context.Context, env FetchEnv, log *slog.Logger) error {
	if env.Token == "" || env.URL == "" {
		return errors.New("ZUNFT_FETCH_TOKEN and ZUNFT_FETCH_URL are required")
	}
	client := &http.Client{Timeout: 30 * time.Second}
	var req FetchRequest
	if err := getJSON(ctx, client, env.URL+"/fetch/v1/request", env.Token, &req); err != nil {
		return fmt.Errorf("the request: %w", err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	// The same paths as in a run, so what refers to them (a virtualenv's scripts) still works there.
	repo := filepath.Join(home, "work", "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		return err
	}
	for _, f := range req.Files {
		p := path.Clean(f.Path)
		if path.IsAbs(p) || p == ".." || strings.HasPrefix(p, "../") {
			return fmt.Errorf("refused the file %q", f.Path)
		}
		target := filepath.Join(repo, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(target, []byte(f.Content), 0o644); err != nil {
			return err
		}
	}
	// The sandbox's own token isn't the command's: what it runs has no business with Zunft.
	var cmdEnv []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "ZUNFT_") {
			cmdEnv = append(cmdEnv, kv)
		}
	}
	cmdEnv = append(append(cmdEnv, req.Env...), "GIT_TERMINAL_PROMPT=0")
	before, err := snapshot(home)
	if err != nil {
		return err
	}

	timeout := time.Duration(req.TimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = 30 * time.Minute
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, "bash", "-c", req.Command)
	cmd.Dir, cmd.Env = repo, cmdEnv
	cmd.WaitDelay = 10 * time.Second
	out := &tailBuffer{limit: fetchOutputLimit}
	cmd.Stdout, cmd.Stderr = out, out
	log.Info("fetch: running the command", "command", req.Command)
	exit := 0
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		switch {
		case cctx.Err() != nil:
			exit = -1
			fmt.Fprintf(out, "\n[Zunft: the command was stopped after %s.]\n", timeout)
		case errors.As(err, &ee):
			exit = ee.ExitCode()
		default:
			exit = -1
			fmt.Fprintf(out, "\n[Zunft: the command couldn't run: %v]\n", err)
		}
	}
	log.Info("fetch: the command ended", "exit", exit)
	return sendResult(ctx, env, home, repo, before, exit, out.String())
}

// sendResult uploads the command's exit code and output, and what it wrote, as it's packed.
func sendResult(ctx context.Context, env FetchEnv, home, repo string, before map[string]fileState, exit int, output string) error {
	work := filepath.Dir(repo)
	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	go func() {
		err := func() error {
			meta, _ := json.Marshal(map[string]any{"exitCode": exit, "output": output})
			if err := mw.WriteField("meta", string(meta)); err != nil {
				return err
			}
			part, err := mw.CreateFormFile("result", "result.tar.gz")
			if err != nil {
				return err
			}
			if _, err := writeChanges(part, home, repo, withRunDir(before, home, work, repo)); err != nil {
				return err
			}
			return mw.Close()
		}()
		pw.CloseWithError(err)
	}()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, env.URL+"/fetch/v1/result", pr)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+env.Token)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("send the result: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(res.Body, 500))
		return fmt.Errorf("send the result: %s: %s", res.Status, strings.TrimSpace(string(msg)))
	}
	return nil
}

// withRunDir marks everything under the run's directory except the checkout as unchanged, so it
// stays behind: in a run, that directory holds Zunft's own files.
func withRunDir(before map[string]fileState, home, work, repo string) map[string]fileState {
	out := maps.Clone(before)
	_ = filepath.WalkDir(work, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if p == repo {
			return filepath.SkipDir
		}
		if info, err := os.Lstat(p); err == nil {
			rel, _ := filepath.Rel(home, p)
			out[rel] = fileState{size: info.Size(), mod: info.ModTime(), mode: info.Mode()}
		}
		return nil
	})
	return out
}

func getJSON(ctx context.Context, client *http.Client, url, token string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(res.Body, 500))
		return fmt.Errorf("%s: %s", res.Status, strings.TrimSpace(string(msg)))
	}
	return json.NewDecoder(res.Body).Decode(out)
}

// tailBuffer keeps the last limit bytes written to it.
type tailBuffer struct {
	limit int
	buf   bytes.Buffer
	cut   bool
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.buf.Write(p)
	if over := t.buf.Len() - t.limit; over > 0 {
		t.buf.Next(over)
		t.cut = true
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	if t.cut {
		return "…" + t.buf.String()
	}
	return t.buf.String()
}
