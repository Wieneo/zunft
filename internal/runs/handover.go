package runs

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"zunft/internal/db/dbq"
	"zunft/internal/enum"
)

// Handover is what a run that ended without its work being ready was doing and got stuck on
// (D142). The worker writes it when the run ends, from the run's own record and its transcript;
// the run that continues or retries the work is told it, so it doesn't have to find out from
// scratch what the last one tried. A run that handed in its work has nothing to say here: its
// result already carries it.
//
// The digest is facts, not the model's word, except for one short paragraph the worker may ask
// a model for when the run just ended failed or timed out: what it was stuck on.

// Handover returns a run's handover text; "" when Zunft wrote none.
func (s *Service) Handover(ctx context.Context, id uuid.UUID) (string, error) {
	return s.q.GetRunHandover(ctx, id)
}

// SetHandover stores a run's handover text. Empty: it's left alone (nothing to say).
func (s *Service) SetHandover(ctx context.Context, id uuid.UUID, text string) error {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	return s.q.SetRunHandover(ctx, dbq.SetRunHandoverParams{ID: id, Handover: strings.TrimSpace(text)})
}

// HandoverDigest writes what the run was doing and got stuck on, from its own record: how it
// ended, what it used of its budget, its notes, its tool calls. Fact-based; the run's last
// answer is quoted at most 300 characters.
func (s *Service) HandoverDigest(ctx context.Context, run Run) (string, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "The run ended %s.", strings.ReplaceAll(string(run.Status), "_", " "))
	if reason := reasonWords(run.Reason); reason != "" {
		fmt.Fprintf(&b, " It started because %s.", reason)
	}
	if e := trim(run.Error, 300); e != "" {
		fmt.Fprintf(&b, "\nWhat it said: %s", e)
	}
	if run.TokenBudget > 0 {
		fmt.Fprintf(&b, "\nIt used %d of its %d token budget.", run.TokensUsed, run.TokenBudget)
	}
	if run.StartedAt != nil {
		end := time.Now()
		if run.FinishedAt != nil && run.FinishedAt.After(*run.StartedAt) {
			end = *run.FinishedAt
		}
		if d := end.Sub(*run.StartedAt); d > time.Minute {
			fmt.Fprintf(&b, " It worked for about %s.", d.Round(time.Minute))
		}
	}
	events, err := s.Events(ctx, run.ID, 0, 1000)
	if err != nil {
		return "", err
	}
	var notes []string
	var calls []toolCall
	var last []string // the run's last answers and failures, newest first
	for _, e := range events {
		switch e.Kind {
		case "note":
			var n struct {
				Text string `json:"text"`
			}
			_ = json.Unmarshal(e.Data, &n)
			if n.Text != "" {
				notes = append(notes, n.Text)
			}
		case "tool":
			var t toolCall
			_ = json.Unmarshal(e.Data, &t)
			if t.Name != "" {
				calls = append(calls, t)
			}
		case "output":
			var o struct {
				Message json.RawMessage `json:"message"`
			}
			if json.Unmarshal(e.Data, &o) == nil {
				if c := messageContent(o.Message); c != "" {
					last = append(last, trim(c, 300))
				}
			}
		}
	}
	if len(notes) > 0 {
		b.WriteString("\nIts notes:")
		for _, n := range notes[len(notes)-6:] {
			b.WriteString("\n- " + trim(n, 300))
		}
	}
	if len(calls) > 0 {
		fmt.Fprintf(&b, "\nIt called Zunft's tools %d times", len(calls))
		failed := 0
		for _, c := range calls {
			if c.Failed {
				failed++
			}
		}
		if failed > 0 {
			fmt.Fprintf(&b, ", and %d calls failed:", failed)
			i := 0
			for _, c := range calls {
				if !c.Failed {
					continue
				}
				b.WriteString(fmt.Sprintf("\n- %s: %s", c.Name, trim(c.Result, 160)))
				i++
				if i == 8 {
					break
				}
			}
		} else {
			b.WriteString(".")
		}
	}
	if len(last) > 0 {
		b.WriteString("\nIts last answer ended: " + strings.TrimSpace(last[0]))
	}
	out := strings.TrimSpace(b.String())
	if len(out) > 4000 {
		out = out[:4000] + "…"
	}
	return out, nil
}

type toolCall struct {
	Name   string `json:"name"`
	Result string `json:"result"`
	Failed bool   `json:"failed"`
}

// messageContent is a model message's text, when it's plain text. The run's transcript stores
// the messages as the model proxy saw them (OpenCode's may be parts; those are left out).
func messageContent(raw json.RawMessage) string {
	var m struct {
		Content any `json:"content"`
	}
	if json.Unmarshal(raw, &m) != nil {
		return ""
	}
	switch c := m.Content.(type) {
	case string:
		return c
	}
	return ""
}

func trim(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func reasonWords(r enum.RunReason) string {
	if r == "" || r == enum.RunStart {
		return ""
	}
	return strings.ReplaceAll(string(r), "_", " ")
}
