package pulls_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zunft/internal/agents"
	"zunft/internal/core"
	"zunft/internal/enum"
	"zunft/internal/githubapp"
	"zunft/internal/githubapp/githubtest"
	"zunft/internal/organizer"
	"zunft/internal/outbox"
	"zunft/internal/pulls"
	"zunft/internal/qa"
	"zunft/internal/repocache"
	"zunft/internal/runs"
	"zunft/internal/runs/runstest"
	"zunft/internal/testdb"
)

// queue records what would start in the background.
type queue struct {
	runstest.NoQueue
	mu      sync.Mutex
	events  []int64
	reviews []uuid.UUID
	outbox  []uuid.UUID
	checks  []string // pull request ID and commit
}

func (q *queue) EnqueuePullChecks(_ context.Context, id uuid.UUID, sha string) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.checks = append(q.checks, id.String()+" "+sha)
	return nil
}

func (q *queue) EnqueueReviewStart(_ context.Context, _ pgx.Tx, id, _ uuid.UUID, _ time.Time) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.reviews = append(q.reviews, id)
	return nil
}
func (q *queue) EnqueueOutbox(_ context.Context, _ pgx.Tx, id uuid.UUID) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.outbox = append(q.outbox, id)
	return nil
}
func (q *queue) EnqueueGitHubEvent(_ context.Context, _ pgx.Tx, id int64) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.events = append(q.events, id)
	return nil
}

// handled hands every stored event to the worker's handler, as its jobs would.
func (q *queue) handled(t *testing.T, svc *pulls.Service) {
	t.Helper()
	q.mu.Lock()
	ids := q.events
	q.events = nil
	q.mu.Unlock()
	for _, id := range ids {
		if err := svc.Handle(t.Context(), id); err != nil {
			t.Fatal(err)
		}
	}
}

const secret = "webhook-secret"

type env struct {
	gh     *githubtest.Server
	q      *queue
	svc    *pulls.Service
	runs   agents.Set
	outbox *outbox.Service
	user   core.User
	repo   runs.Repo
	pool   *pgxpool.Pool
	app    *githubapp.App
	cache  *repocache.Cache
}

func setup(t *testing.T) *env { return setupWith(t, nil) }

// setupWith is setup with the run configuration changed first.
func setupWith(t *testing.T, change func(*agents.Config)) *env {
	pool := testdb.New(t)
	q := &queue{}
	gh, err := githubtest.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ghSrv := httptest.NewServer(http.StripPrefix("/gh", gh))
	t.Cleanup(ghSrv.Close)
	gh.BaseURL = ghSrv.URL + "/gh"
	hook := httptest.NewServer(&pulls.Receiver{Pool: pool, Secret: secret, Queue: q, Log: slog.Default()})
	t.Cleanup(hook.Close)
	gh.Webhook, gh.Secret = hook.URL, secret
	if _, err := gh.AddRepo("example-org", "payments-api", map[string]string{
		"amount.go": "package main\n\nfunc Format(c int64) string {\n\treturn \"\"\n}\n",
	}); err != nil {
		t.Fatal(err)
	}
	app, err := githubapp.New(githubapp.Config{AppID: gh.AppID, Key: gh.KeyPEM(), Server: gh.BaseURL})
	if err != nil {
		t.Fatal(err)
	}
	c := core.New(pool, slog.Default())
	u, _ := c.LoginOIDC(t.Context(), core.OIDCIdentity{Subject: "lena", DisplayName: "Lena Hoffmann"})
	cfg := agents.Config{Runs: runs.Config{TokenBudget: 1000, AllowLocalRepos: true}, QA: qa.Config{Timeout: time.Hour, MaxParts: 10, Parallel: 3, SplitTokenBudget: 10_000_000}}
	if change != nil {
		change(&cfg)
	}
	svc := agents.New(pool, cfg, q, slog.Default())
	repo, err := svc.Runs.AddRepo(t.Context(), u, runs.RepoInput{Name: "example-org/payments-api", Remote: gh.CloneURL("example-org", "payments-api")})
	if err != nil {
		t.Fatal(err)
	}
	ob := outbox.New(pool, svc, q, &outbox.GitPusher{Cache: repocache.New(t.TempDir(), nil, time.Minute), GitHub: app}, slog.Default())
	ob.WithGitHub(app, "https://zunft.example.com", true)
	cache := repocache.New(t.TempDir(), nil, time.Minute)
	return &env{gh: gh, q: q, svc: pulls.New(pool, svc, slog.Default()).WithGitHub(app, q, ob).WithCache(cache), runs: svc, outbox: ob, user: u, repo: repo, pool: pool, app: app, cache: cache}
}

// A person's pull request is reviewed when it's opened, or once a draft is ready; new pushes
// aren't reviewed on their own (decided 2026-12-11). The review waits in the Inbox, an engineer
// edits it, and after the ack the App posts it as a review that only comments.
func TestReviewPullRequest(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	if _, err := e.gh.Commit("example-org", "payments-api", "lena/rounding", "refs/heads/main", map[string]string{
		"amount.go": "package main\n\nfunc Format(c int64) string {\n\treturn fmt.Sprint(c / 100)\n}\n",
	}, "Format euros"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.gh.OpenPull("example-org", "payments-api", "lena/rounding", "main", "Format euros", "Shows amounts in euros.", "lena", true); err != nil {
		t.Fatal(err)
	}
	e.q.handled(t, e.svc)
	if len(e.q.reviews) != 0 {
		t.Fatalf("a draft was reviewed: %v", e.q.reviews)
	}
	if err := e.gh.SetPull("example-org", "payments-api", 1, "ready_for_review"); err != nil {
		t.Fatal(err)
	}
	e.q.handled(t, e.svc)
	if len(e.q.reviews) != 1 {
		t.Fatalf("review starts after ready_for_review: %v", e.q.reviews)
	}
	rrID := e.q.reviews[0]
	rr, err := e.runs.QA.ReviewRequest(ctx, rrID)
	head := e.gh.Pull("example-org", "payments-api", 1).HeadSHA
	if err != nil || rr.Title != "Format euros" || rr.Base != "main" || rr.Head != head || rr.Description != "Shows amounts in euros." {
		t.Fatalf("review request: %+v, %v", rr, err)
	}

	// A new push is reviewed too, with the same review request at the new head (D146).
	if _, err := e.gh.Commit("example-org", "payments-api", "lena/rounding", "", map[string]string{"README.md": "x\n"}, "Readme"); err != nil {
		t.Fatal(err)
	}
	e.q.handled(t, e.svc)
	if len(e.q.reviews) != 2 || e.q.reviews[1] != rrID {
		t.Fatalf("after a push: %v", e.q.reviews)
	}
	// Reopening asks for a review again, of the same review request at the new head.
	if err := e.gh.SetPull("example-org", "payments-api", 1, "closed"); err != nil {
		t.Fatal(err)
	}
	if err := e.gh.SetPull("example-org", "payments-api", 1, "reopened"); err != nil {
		t.Fatal(err)
	}
	e.q.handled(t, e.svc)
	newHead := e.gh.Pull("example-org", "payments-api", 1).HeadSHA
	if len(e.q.reviews) != 3 || e.q.reviews[2] != rrID {
		t.Fatalf("reopened: %v", e.q.reviews)
	}
	if rr, _ = e.runs.QA.ReviewRequest(ctx, rrID); rr.Head != newHead {
		t.Fatalf("head after reopening: %s, want %s", rr.Head, newHead)
	}

	// QA reviews it: one comment on a changed line, one elsewhere.
	if err := e.runs.QA.StartReview(ctx, rrID, uuid.Nil, time.Now().Add(-time.Minute), nil); err != nil {
		t.Fatal(err)
	}
	rr, _ = e.runs.QA.ReviewRequest(ctx, rrID)
	run, _, err := e.runs.Runs.Start(ctx, rr.LatestRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.runs.QA.SubmitReview(ctx, run, qa.ReviewInput{
		Verdict: "request_changes", Summary: "Formats euros but drops the cents.",
		Comments: []qa.Comment{
			{Path: "amount.go", Line: 4, Severity: "major", Body: "The cents are lost: use %d.%02d."},
			{Path: "service.go", Line: 1, Severity: "nit", Body: "Name the package after the service."},
		},
		MissingTests: []string{"Format(1050) shows 10.50"},
	}); err != nil {
		t.Fatal(err)
	}
	it, err := e.outbox.ProposeReview(ctx, rrID)
	if err != nil || it == nil || it.Kind != enum.OutboxPostReview || it.Status != enum.OutboxPending || it.Subject != "Format euros" {
		t.Fatalf("proposed: %+v, %v", it, err)
	}

	// The engineer softens the summary before posting it.
	if _, err := e.outbox.EditReview(ctx, e.user, it.ID, qa.ReviewInput{Verdict: "comment", Summary: " "}); err == nil {
		t.Error("an empty summary must be refused")
	}
	rv, err := e.outbox.Review(ctx, it.ID)
	if err != nil {
		t.Fatal(err)
	}
	in := qa.ReviewInput{Verdict: "comment", Summary: "Formats euros; the cents need a look.", Comments: rv.Comments, MissingTests: rv.MissingTests}
	if rv, err = e.outbox.EditReview(ctx, e.user, it.ID, in); err != nil || rv.EditedAt == nil {
		t.Fatalf("edit: %+v, %v", rv, err)
	}
	if _, err := e.outbox.Ack(ctx, e.user, it.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.outbox.EditReview(ctx, e.user, it.ID, in); err == nil {
		t.Error("an acked review must not change any more")
	}
	if err := e.outbox.Execute(ctx, it.ID, true); err != nil {
		t.Fatal(err)
	}
	done, _ := e.outbox.Get(ctx, it.ID)
	if done.Status != enum.OutboxDone || !strings.Contains(done.Result, "Posted QA's review on pull request #1") {
		t.Fatalf("after posting: %+v", done)
	}
	p := e.gh.Pull("example-org", "payments-api", 1)
	if len(p.Reviews) != 1 {
		t.Fatalf("reviews on GitHub: %+v", p.Reviews)
	}
	got := p.Reviews[0]
	if got.User != githubtest.Bot || got.State != "COMMENTED" || got.CommitID != newHead {
		t.Errorf("review: %+v", got)
	}
	if len(got.Comments) != 1 || got.Comments[0].Line != 4 || !strings.Contains(got.Comments[0].Body, "major") {
		t.Errorf("inline comments: %+v", got.Comments)
	}
	for _, want := range []string{"### 💬 Zunft's QA review: comments", "<sub>Of `" + newHead[:8] + "`.</sub>", "the cents need a look", "Format(1050) shows 10.50", "/blob/" + newHead + "/service.go#L1) **nit:** Name the package", "Zunft reviews new commits on its own and rewrites this review; a new comment says so when it has something to act on.", "Lena Hoffmann approved posting it", "https://zunft.example.com/work/reviews/" + rrID.String()} {
		if !strings.Contains(got.Body, want) {
			t.Errorf("the review's text lacks %q:\n%s", want, got.Body)
		}
	}
}

// A pull request that ends — merged, or closed without merging — retires the pending post of its
// review: the item is withdrawn, with the pull request in the reason (D131).
func TestReviewWithdrawnWhenPullRequestEnds(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	if _, err := e.gh.Commit("example-org", "payments-api", "lena/rounding", "refs/heads/main", map[string]string{
		"amount.go": "package main\n\nfunc Format(c int64) string {\n\treturn fmt.Sprint(c / 100)\n}\n",
	}, "Format euros"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.gh.Commit("example-org", "payments-api", "lena/cents", "refs/heads/main", map[string]string{
		"cent.go": "package main\n\nfunc Cents(c int64) int64 {\n\treturn c % 100\n}\n",
	}, "Show cents"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.gh.OpenPull("example-org", "payments-api", "lena/rounding", "main", "Format euros", "Shows amounts in euros.", "lena", false); err != nil {
		t.Fatal(err)
	}
	if _, err := e.gh.OpenPull("example-org", "payments-api", "lena/cents", "main", "Show cents", "Shows the cents.", "lena", false); err != nil {
		t.Fatal(err)
	}
	e.q.handled(t, e.svc)
	if len(e.q.reviews) != 2 {
		t.Fatalf("reviews start: %v", e.q.reviews)
	}
	// review reviews the pull request and returns its pending post.
	review := func(rrID uuid.UUID, verdict, summary string) *outbox.Item {
		t.Helper()
		if err := e.runs.QA.StartReview(ctx, rrID, uuid.Nil, time.Now().Add(-time.Minute), nil); err != nil {
			t.Fatal(err)
		}
		rr, err := e.runs.QA.ReviewRequest(ctx, rrID)
		if err != nil {
			t.Fatal(err)
		}
		run, _, err := e.runs.Runs.Start(ctx, rr.LatestRun.ID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.runs.QA.SubmitReview(ctx, run, qa.ReviewInput{Verdict: verdict, Summary: summary}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.runs.Runs.Finish(ctx, run.ID, enum.RunSucceeded, ""); err != nil {
			t.Fatal(err)
		}
		it, err := e.outbox.ProposeReview(ctx, rrID)
		if err != nil || it == nil || it.Status != enum.OutboxPending {
			t.Fatalf("proposed: %+v, %v", it, err)
		}
		return it
	}

	// Merged: the pending post is withdrawn, naming the pull request.
	merged := review(e.q.reviews[0], "request_changes", "Formats euros but drops the cents.")
	if err := e.gh.SetPull("example-org", "payments-api", 1, "merged"); err != nil {
		t.Fatal(err)
	}
	e.q.handled(t, e.svc)
	got, err := e.outbox.Get(ctx, merged.ID)
	if err != nil || got.Status != enum.OutboxWithdrawn || got.FinishedAt == nil || !strings.Contains(got.Reason, "pull request #1 merged") {
		t.Fatalf("merged: %+v, %v", got, err)
	}

	// Closed without merging: the pending post is withdrawn too, naming the pull request.
	closed := review(e.q.reviews[1], "comment", "Fine.")
	if err := e.gh.SetPull("example-org", "payments-api", 2, "closed"); err != nil {
		t.Fatal(err)
	}
	e.q.handled(t, e.svc)
	got, err = e.outbox.Get(ctx, closed.ID)
	if err != nil || got.Status != enum.OutboxWithdrawn || !strings.Contains(got.Reason, "pull request #2 closed without merging") {
		t.Fatalf("closed: %+v, %v", got, err)
	}
}

// A pull request on GitHub gets the OpenCodeReview pass too: it runs beside QA's part, the
// synthesis merges both into one review, and the review posted after the ack carries both
// reviews' comments.
func TestReviewPullRequestWithOpenCodeReview(t *testing.T) {
	e := setupWith(t, func(c *agents.Config) { c.QA.OpenCodeReview = true })
	ctx := t.Context()
	if _, err := e.gh.Commit("example-org", "payments-api", "lena/rounding", "refs/heads/main", map[string]string{
		"amount.go": "package main\n\nfunc Format(c int64) string {\n\treturn fmt.Sprint(c / 100)\n}\n",
	}, "Format euros"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.gh.OpenPull("example-org", "payments-api", "lena/rounding", "main", "Format euros", "Shows amounts in euros.", "lena", false); err != nil {
		t.Fatal(err)
	}
	e.q.handled(t, e.svc)
	if len(e.q.reviews) != 1 {
		t.Fatalf("review starts for the pull request: %v", e.q.reviews)
	}
	rrID := e.q.reviews[0]

	// The worker plans PRs like any review: with the pass on, a small change is a case of one
	// part, the pass's, and a synthesis (D132).
	plan := organizer.Plan{
		Files:  []organizer.ChangedFile{{Path: "amount.go", Added: 1, Deleted: 2, Bytes: 120}},
		Tokens: 30,
		Parts:  []organizer.PlanPart{{Title: "the change", Files: []string{"amount.go"}, Tokens: 30}},
	}
	if err := e.runs.QA.StartReview(ctx, rrID, uuid.Nil, time.Now().Add(-time.Minute), &plan); err != nil {
		t.Fatal(err)
	}
	rr, err := e.runs.QA.ReviewRequest(ctx, rrID)
	if err != nil || rr.Split == nil || len(rr.Split.Parts) != 3 {
		t.Fatalf("a PR review with the pass is a part, the pass and a synthesis: %+v, %v", rr, err)
	}
	tasks := rr.Split.Parts
	if tasks[0].Kind != enum.PartKindPart || tasks[1].Kind != enum.PartKindOCR || tasks[2].Kind != enum.PartKindSynthesis {
		t.Fatalf("task kinds: %v", []enum.PartKind{tasks[0].Kind, tasks[1].Kind, tasks[2].Kind})
	}
	if got := []string{string(tasks[0].Status), string(tasks[1].Status), string(tasks[2].Status)}; strings.Join(got, " ") != "running running pending" {
		t.Fatalf("the pass runs beside QA's part: %s", strings.Join(got, " "))
	}
	// The pass and the synthesis aren't counted among QA's parts.
	var labels []string
	for _, p := range tasks {
		l, err := e.runs.QA.PartLabel(ctx, p.ID)
		if err != nil {
			t.Fatal(err)
		}
		labels = append(labels, l)
	}
	if got := strings.Join(labels, " | "); got != "Part 1 of 1, the change | OpenCodeReview pass | Synthesis of 1 part" {
		t.Fatalf("labels: %s", got)
	}

	// Play a task's run: submit, finish, and move the split on.
	play := func(id uuid.UUID, in *qa.ReviewInput) {
		t.Helper()
		run, _, err := e.runs.Runs.Start(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.runs.QA.SubmitReview(ctx, run, *in); err != nil {
			t.Fatal(err)
		}
		if _, err := e.runs.Runs.Finish(ctx, run.ID, enum.RunSucceeded, ""); err != nil {
			t.Fatal(err)
		}
		split, err := e.runs.QA.SplitOfPart(ctx, *run.PartID)
		if err != nil {
			t.Fatal(err)
		}
		if err := e.runs.QA.AdvanceSplit(ctx, split); err != nil {
			t.Fatal(err)
		}
	}

	// The pass's briefing tells what ocr review does natively.
	ocrRun, err := e.runs.Runs.Run(ctx, *tasks[1].RunID)
	if err != nil {
		t.Fatal(err)
	}
	b, err := e.runs.Runs.Briefing(ctx, ocrRun)
	if err != nil || !strings.Contains(b.Prompt, "OpenCodeReview") || !strings.Contains(b.Prompt, "ocr review") {
		t.Fatalf("OCR briefing: %v\n%s", err, b.Prompt)
	}

	play(*tasks[0].RunID, &qa.ReviewInput{Verdict: "comment", Summary: "QA: the cents are lost.", Comments: []qa.Comment{
		{Path: "amount.go", Line: 3, Severity: "major", Body: "Use %d.%02d."},
	}})
	rr, _ = e.runs.QA.ReviewRequest(ctx, rrID)
	play(*tasks[1].RunID, &qa.ReviewInput{Verdict: "comment", Summary: "OCR: the division could overflow.", Comments: []qa.Comment{
		{Path: "amount.go", Line: 4, Severity: "blocker", Body: "Check the division for overflow."},
	}})
	rr, _ = e.runs.QA.ReviewRequest(ctx, rrID)

	// The synthesis folds both reviews into one.
	syn := rr.Split.Parts[2]
	synRun, err := e.runs.Runs.Run(ctx, *syn.RunID)
	if err != nil {
		t.Fatal(err)
	}
	b, err = e.runs.Runs.Briefing(ctx, synRun)
	if err != nil || !strings.Contains(b.Prompt, "The OpenCodeReview pass: comment") || !strings.Contains(b.Prompt, "OCR: the division could overflow.") {
		t.Fatalf("synthesis briefing without both reviews: %v\n%s", err, b.Prompt)
	}
	play(*syn.RunID, &qa.ReviewInput{Verdict: "request_changes", Summary: "Both findings stand.", Comments: []qa.Comment{
		{Path: "amount.go", Line: 3, Severity: "major", Body: "Use %d.%02d."},
		{Path: "amount.go", Line: 4, Severity: "blocker", Body: "Check the division for overflow."},
	}})

	// The merged review is proposed for the pull request and posted after one ack.
	it, err := e.outbox.ProposeReview(ctx, rrID)
	if err != nil || it == nil || it.Kind != enum.OutboxPostReview {
		t.Fatalf("proposed: %+v, %v", it, err)
	}
	if _, err := e.outbox.Ack(ctx, e.user, it.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.outbox.Execute(ctx, it.ID, true); err != nil {
		t.Fatal(err)
	}
	p := e.gh.Pull("example-org", "payments-api", 1)
	if len(p.Reviews) != 1 || len(p.Reviews[0].Comments) != 2 {
		t.Fatalf("the posted review must carry QA's and the pass's comments: %+v", p.Reviews)
	}
	lines := map[int]string{}
	for _, c := range p.Reviews[0].Comments {
		lines[c.Line] = c.Body
	}
	if !strings.Contains(lines[3], "major") || !strings.Contains(lines[4], "blocker") {
		t.Fatalf("inline comments: %+v", lines)
	}
	if body := p.Reviews[0].Body; !strings.Contains(body, "### 🛠️ Zunft's QA review: changes suggested") || !strings.Contains(body, "OpenCodeReview pass") {
		t.Fatalf("the posted review's body: %s", body)
	}
}

// Webhooks without the secret's signature are refused; a redelivery is stored once.
func TestReceiverChecksSignature(t *testing.T) {
	pool := testdb.New(t)
	q := &queue{}
	h := &pulls.Receiver{Pool: pool, Secret: secret, Queue: q, Log: slog.Default()}
	body := []byte(`{"action":"opened"}`)
	send := func(sig, delivery, event string) int {
		req := httptest.NewRequest(http.MethodPost, "/webhooks/github", bytes.NewReader(body))
		req.Header.Set("X-Hub-Signature-256", sig)
		req.Header.Set("X-GitHub-Delivery", delivery)
		req.Header.Set("X-GitHub-Event", event)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	good := sign(body)
	if code := send("sha256=00", "d1", "pull_request"); code != http.StatusUnauthorized {
		t.Errorf("bad signature: %d", code)
	}
	if code := send(good, "d1", "pull_request"); code != http.StatusAccepted {
		t.Errorf("good signature: %d", code)
	}
	if code := send(good, "d1", "pull_request"); code != http.StatusAccepted || len(q.events) != 1 {
		t.Errorf("redelivery: %d, %d events", code, len(q.events))
	}
	if code := send(good, "d2", "issues"); code != http.StatusAccepted || len(q.events) != 1 {
		t.Errorf("an event Zunft doesn't handle: %d, %d events", code, len(q.events))
	}
	h.Secret = ""
	if code := send(good, "d3", "pull_request"); code != http.StatusServiceUnavailable {
		t.Errorf("without a secret: %d", code)
	}
}

func sign(body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}
