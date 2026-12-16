// Package pulls is Zunft's side of pull requests on GitHub (step 5b): GitHub's webhooks, the
// pull requests they're about, and the reviews QA writes for them. The server stores each event
// whose signature checks out; the worker handles it.
package pulls

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zunft/internal/db/dbq"
)

// Queue starts the worker's job for a stored event, in the transaction that stores it.
type Queue interface {
	EnqueueGitHubEvent(ctx context.Context, tx pgx.Tx, id int64) error
}

// Receiver takes GitHub's webhooks (D36). It checks the signature with the webhook's secret,
// stores the events Zunft handles with a job for the worker in one transaction, and answers
// right away, as GitHub expects within ten seconds.
type Receiver struct {
	Pool   *pgxpool.Pool
	Secret string
	Queue  Queue
	Log    *slog.Logger
}

// Events is what Zunft handles; GitHub may send others, which are ignored.
var Events = map[string]bool{"pull_request": true, "pull_request_review": true, "check_run": true, "check_suite": true, "status": true}

// maxPayload is GitHub's own limit for a webhook's payload.
const maxPayload = 25 << 20

func (h *Receiver) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	if h.Secret == "" {
		http.Error(w, "webhooks aren't configured", http.StatusServiceUnavailable)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxPayload+1))
	if err != nil {
		http.Error(w, "can't read the body", http.StatusBadRequest)
		return
	}
	if len(body) > maxPayload {
		http.Error(w, "payload too large", http.StatusRequestEntityTooLarge)
		return
	}
	if !Signed(h.Secret, body, r.Header.Get("X-Hub-Signature-256")) {
		h.Log.Warn("github webhook: bad signature", "delivery", r.Header.Get("X-GitHub-Delivery"))
		http.Error(w, "bad signature", http.StatusUnauthorized)
		return
	}
	event, delivery := r.Header.Get("X-GitHub-Event"), strings.TrimSpace(r.Header.Get("X-GitHub-Delivery"))
	switch {
	case event == "ping":
		_, _ = w.Write([]byte("pong"))
		return
	case !Events[event]:
		w.WriteHeader(http.StatusAccepted)
		return
	case delivery == "" || len(delivery) > 100:
		http.Error(w, "no delivery ID", http.StatusBadRequest)
		return
	}
	var head struct {
		Action string `json:"action"`
		State  string `json:"state"`
	}
	if err := json.Unmarshal(body, &head); err != nil {
		http.Error(w, "not JSON", http.StatusBadRequest)
		return
	}
	// A commit status that turned pending says a check started, which Zunft doesn't act on, and
	// a busy CI sends many: they aren't stored.
	if event == "status" && head.State == "pending" {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	err = pgx.BeginFunc(r.Context(), h.Pool, func(tx pgx.Tx) error {
		id, err := dbq.New(tx).InsertGitHubEvent(r.Context(), dbq.InsertGitHubEventParams{
			Delivery: delivery, Event: event, Action: head.Action, Payload: body,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // delivered before
		}
		if err != nil {
			return err
		}
		return h.Queue.EnqueueGitHubEvent(r.Context(), tx, id)
	})
	if err != nil {
		h.Log.Error("github webhook: store", "delivery", delivery, "err", err)
		http.Error(w, "can't store the event", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

// Signed says whether a payload carries the webhook secret's signature, sha256=<hex HMAC>.
func Signed(secret string, body []byte, header string) bool {
	sig, ok := strings.CutPrefix(header, "sha256=")
	if !ok {
		return false
	}
	got, err := hex.DecodeString(sig)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return hmac.Equal(got, mac.Sum(nil))
}
