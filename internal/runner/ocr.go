package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"
)

// harnessOCR: a run whose harness is ocr runs open-code-review natively (D134). There is no
// agent: the ocr CLI drives its own review, calls Zunft's model proxy itself, and the runner
// hands its findings to Zunft. Its bounded rounds mean it can't end "without submitting".
const harnessOCR = "ocr"

// ocrConfigDir is where open-code-review reads its configuration from, relative to a home
// directory the runner owns. The provider points at Zunft's model proxy; the API key is the
// run's token, in a file only this run can read.
const ocrConfigDir = ".opencodereview"

// The open-code-review review rules and background ship in the run image (config/ocr), the same
// organisation knowledge pske-ci-tools' aireview uses; ZUNFT_RUN_OCR_RULE and
// ZUNFT_RUN_OCR_BACKGROUND override their paths.
const (
	defaultOCRRuleFile       = "/etc/zunft-ocr/rule.json"
	defaultOCRBackgroundFile = "/etc/zunft-ocr/background.md"
)

// ocrReview runs open-code-review over base..head and submits its findings as the run's review.
// ocr's configuration (its config.json and the run token) is written under dir/home, which is
// also $HOME for the ocr process, so the sandbox's own home stays untouched.
func (r *runner) ocrReview(ctx context.Context, dir, repo string, b Briefing) error {
	r.note(fmt.Sprintf("Running open-code-review over %s...%s.", b.Base, b.Head))
	homeDir := filepath.Join(dir, "home")
	if err := os.MkdirAll(filepath.Join(homeDir, ocrConfigDir), 0o700); err != nil {
		return err
	}
	tokenFile := filepath.Join(homeDir, ocrConfigDir, "api.key")
	if err := os.WriteFile(tokenFile, []byte(r.env.Token), 0o600); err != nil {
		return err
	}
	cfg := map[string]any{
		"provider": "zunft",
		"custom_providers": map[string]any{"zunft": map[string]any{
			"url": r.env.URL + "/llm/v1", "protocol": "openai",
			"api_key_cmd": "cat " + tokenFile, "model": b.Model,
		}},
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(homeDir, ocrConfigDir, "config.json"), data, 0o600); err != nil {
		return err
	}

	args := []string{"review", "--from", "zunft-base", "--to", "HEAD",
		"--color", "never", "--format", "json"}
	outFile := filepath.Join(dir, "ocr.json")
	args = append(args, "--output", outFile)
	if background := ocrBackground(b, envOr(defaultOCRBackgroundFile, "ZUNFT_RUN_OCR_BACKGROUND")); background != "" {
		bgFile := filepath.Join(dir, "background.md")
		if err := os.WriteFile(bgFile, []byte(background), 0o600); err != nil {
			return err
		}
		args = append(args, "--background-file", bgFile)
	}
	if rule := envOr(defaultOCRRuleFile, "ZUNFT_RUN_OCR_RULE"); fileExists(rule) {
		args = append(args, "--rule", rule)
	}

	cmd := exec.CommandContext(ctx, r.env.OCR, args...)
	cmd.Dir = repo
	cmd.Env = append(os.Environ(), "HOME="+homeDir)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	r.note("ocr: " + cmd.String())
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("open-code-review: %w", err)
	}
	buf, err := os.ReadFile(outFile)
	if err != nil {
		return fmt.Errorf("open-code-review: reading its output: %w", err)
	}
	res, err := parseOCR(buf)
	if err != nil {
		return err
	}
	r.note(fmt.Sprintf("open-code-review used %s; %d findings.", res.Model, len(res.Findings)))
	if len(res.Unreviewed) > 0 {
		r.note("open-code-review could not review: " + strings.Join(res.Unreviewed, ", "))
	}
	return r.post("/run/v1/submit-review", ocrReviewInput(res))
}

// envOr returns os.Getenv(name), or fallback when it is empty.
func envOr(fallback, name string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// maxBackgroundRunes is what ocr recommends for the whole background; more and it warns that
// review quality may suffer.
const maxBackgroundRunes = 2000

// ocrBackground composes the review's background: the organisation facts (from the image, unless
// ZUNFT_RUN_OCR_BACKGROUND overrides it), then the pull request's title and description, cut so
// the whole fits in maxBackgroundRunes. HTML comments (the pull request template) are dropped.
func ocrBackground(b Briefing, facts string) string {
	var out strings.Builder
	out.WriteString(strings.TrimSpace(facts))
	if t := strings.TrimSpace(b.Title); t != "" {
		fmt.Fprintf(&out, "\n\nThe pull request is titled: %s", t)
	}
	body := strings.TrimSpace(b.Description)
	if body == "" {
		return out.String()
	}
	const intro = "\n\nThe author describes it as:\n"
	room := maxBackgroundRunes - utf8.RuneCountInString(out.String()) - utf8.RuneCountInString(intro)
	if room <= 1 {
		return out.String()
	}
	if runes := []rune(body); len(runes) > room {
		body = string(runes[:room-1]) + "…"
	}
	out.WriteString(intro + body)
	return out.String()
}

// ocrResult is what one ocr review produced, read from its --format json.
type ocrResult struct {
	Findings   []ocrFinding
	Unreviewed []string
	Model      string
	Tokens     int
}

// ocrFinding is one finding as ocr writes it. open-code-review keeps every Go type under
// internal/, so its JSON is the contract, mirrored here.
type ocrFinding struct {
	Path      string `json:"path"`
	Content   string `json:"content"`
	StartLine int    `json:"start_line"`
	Severity  string `json:"severity"`
}

// ocrOutput is the part of ocr's JSON output this package reads.
type ocrOutput struct {
	Status   string       `json:"status"`
	Message  string       `json:"message"`
	Comments []ocrFinding `json:"comments"`
	LLM      struct {
		Model string `json:"model"`
	} `json:"llm"`
	Manifest struct {
		Coverage struct {
			Failed []struct {
				Path string `json:"path"`
			} `json:"failed"`
		} `json:"coverage"`
	} `json:"manifest"`
}

// parseOCR reads ocr's JSON output. Status complete means every file was reviewed; partial means
// some file groups ran out of time or failed, and their files are named; skipped means nothing
// was selected for review. Anything else failed the review (the run is retried).
func parseOCR(b []byte) (*ocrResult, error) {
	var out ocrOutput
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("open-code-review: reading its output: %w", err)
	}
	var unreviewed []string
	for _, f := range out.Manifest.Coverage.Failed {
		unreviewed = append(unreviewed, f.Path)
	}
	switch out.Status {
	case "complete", "skipped":
	case "partial":
		if len(unreviewed) == 0 {
			return nil, fmt.Errorf("open-code-review: status %q without a record of which files were skipped", out.Status)
		}
	default:
		return nil, fmt.Errorf("open-code-review: status %q: %s", out.Status, strings.TrimSpace(out.Message))
	}
	res := &ocrResult{Findings: out.Comments, Unreviewed: unreviewed, Model: out.LLM.Model}
	slices.SortStableFunc(res.Findings, func(a, b ocrFinding) int { return ocrSeverity(a.Severity) - ocrSeverity(b.Severity) })
	if len(res.Findings) > 15 {
		res.Findings = res.Findings[:15]
	}
	return res, nil
}

// ocrSeverity ranks ocr's severities, most serious first; unknown ones last.
func ocrSeverity(s string) int {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "critical":
		return 0
	case "high":
		return 1
	case "medium":
		return 2
	case "low":
		return 3
	}
	return 4
}

// zunftSeverity maps ocr's severities to the review's.
func zunftSeverity(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "critical":
		return "blocker"
	case "high":
		return "major"
	case "medium":
		return "minor"
	}
	return "nit"
}

// ocrReviewInput turns the pass's findings into the run's review. The verdict never decides the
// review: it contributes comments only, and Zunft merges them into QA's review (D134).
func ocrReviewInput(res *ocrResult) map[string]any {
	comments := []map[string]any{}
	for _, f := range res.Findings {
		line := f.StartLine
		if line < 1 {
			line = 1
		}
		comments = append(comments, map[string]any{
			"path": f.Path, "line": line, "severity": zunftSeverity(f.Severity),
			"body": truncate(f.Content, 400),
		})
	}
	verdict := "comment"
	if len(comments) == 0 {
		verdict = "approve"
		comments = []map[string]any{}
	}
	summary := fmt.Sprintf("OpenCodeReview pass: %d finding(s).", len(comments))
	if len(res.Unreviewed) > 0 {
		summary += fmt.Sprintf(" %d file(s) could not be reviewed: %s.", len(res.Unreviewed), strings.Join(res.Unreviewed, ", "))
	}
	if len(summary) > 4000 {
		summary = truncate(summary, 4000)
	}
	return map[string]any{
		"verdict": verdict, "summary": summary, "comments": comments, "missingTests": []string{},
	}
}

// truncate shortens s to at most n runes, ending with "…" when it cut.
func truncate(s string, n int) string {
	if n <= 1 || utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n-1]) + "…"
}
