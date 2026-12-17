package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"zunft/internal/gitx"
)

// change is what the runner uploads after an Engineer run.
type change struct {
	Branch  string `json:"branch"`
	BaseSHA string `json:"baseSha"`
	HeadSHA string `json:"headSha"`
	// Elsewhere names the related repositories the agent changed. Those changes stay behind: a
	// task changes one repository (D112).
	Elsewhere []string `json:"elsewhere,omitempty"`
}

// upload packs the agent's work as a change set: it commits what the agent left uncommitted,
// bundles the new commits and sends them to Zunft, with the names of the related repositories
// the agent changed, which aren't part of it.
func (r *runner) upload(ctx context.Context, dir, repo string, b Briefing) error {
	c, bundle, err := r.pack(ctx, dir, repo, b)
	if err != nil {
		return fmt.Errorf("pack the change: %w", err)
	}
	c.Elsewhere = r.changedNeighbours(ctx, dir, b)
	return r.send(c, bundle)
}

func (r *runner) pack(ctx context.Context, dir, repo string, b Briefing) (change, string, error) {
	c := change{Branch: b.Branch}
	// A conflict fix's rebase must have run to the end: one still in progress means the worktree
	// holds resolved files as it was left, and the change would be packed from conflict markers.
	for _, d := range []string{".git/rebase-merge", ".git/rebase-apply"} {
		if _, err := os.Stat(filepath.Join(repo, d)); err == nil {
			return c, "", errors.New("the rebase is still in progress; resolve the conflicts and git rebase --continue before you submit")
		}
	}
	status, err := gitx.Git(ctx, repo, "", "status", "--porcelain")
	if err != nil {
		return c, "", err
	}
	if status != "" {
		if _, err := gitx.Git(ctx, repo, "", "add", "-A"); err != nil {
			return c, "", err
		}
		msg := b.Title + "\n\nCommitted by Zunft's runner: the agent left these changes uncommitted."
		if _, err := gitx.Git(ctx, repo, "", "commit", "--quiet", "--no-verify", "-m", msg); err != nil {
			return c, "", err
		}
		r.note("Committed the changes the agent left uncommitted.")
	}
	// Whatever branch the agent ended on, its commits go on the run's branch.
	if cur, _ := gitx.Git(ctx, repo, "", "symbolic-ref", "--quiet", "--short", "HEAD"); cur != b.Branch {
		if _, err := gitx.Git(ctx, repo, "", "branch", "-f", b.Branch, "HEAD"); err != nil {
			return c, "", err
		}
	}
	if c.BaseSHA, err = gitx.Git(ctx, repo, "", "rev-parse", "zunft-base"); err != nil {
		return c, "", err
	}
	if c.HeadSHA, err = gitx.Git(ctx, repo, "", "rev-parse", b.Branch); err != nil {
		return c, "", err
	}
	count, err := gitx.Git(ctx, repo, "", "rev-list", "--count", "zunft-base.."+b.Branch)
	if err != nil {
		return c, "", err
	}
	if count == "0" {
		r.note("The agent made no commits in " + b.Repo + ".")
		return c, "", nil
	}

	bundle := filepath.Join(dir, "change.bundle")
	if _, err := gitx.Git(ctx, repo, "", "bundle", "create", "--quiet", bundle, "zunft-base.."+b.Branch); err != nil {
		return c, "", err
	}
	fi, err := os.Stat(bundle)
	if err != nil {
		return c, "", err
	}
	commits := "commits"
	if count == "1" {
		commits = "commit"
	}
	r.note(fmt.Sprintf("Packed %s %s on %s as a git bundle of %d KB.", count, commits, b.Branch, (fi.Size()+1023)/1024))
	return c, bundle, nil
}

// send uploads the change set: the metadata, and the bundle if there is one.
func (r *runner) send(c change, bundle string) error {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	meta, _ := json.Marshal(c)
	if err := mw.WriteField("meta", string(meta)); err != nil {
		return err
	}
	attach := func(field, file string) error {
		f, err := os.Open(file)
		if err != nil {
			return err
		}
		defer f.Close()
		part, err := mw.CreateFormFile(field, filepath.Base(file))
		if err != nil {
			return err
		}
		_, err = io.Copy(part, f)
		return err
	}
	if bundle != "" {
		if err := attach("bundle", bundle); err != nil {
			return err
		}
	}
	if err := mw.Close(); err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, r.env.URL+"/run/v1/change-set", &body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+r.env.Token)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	client := &http.Client{Timeout: 5 * time.Minute}
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(res.Body, 1000))
		return fmt.Errorf("upload the change set: %s: %s", res.Status, strings.TrimSpace(string(msg)))
	}
	if bundle == "" {
		r.note("Uploaded the result without a change.")
	} else {
		r.note("Uploaded the change set; Zunft checks it now.")
	}
	return nil
}
