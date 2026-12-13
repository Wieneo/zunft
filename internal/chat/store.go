package chat

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"zunft/internal/core"
	"zunft/internal/db/dbq"
	"zunft/internal/runs"
)

// Retention is how long a harness's hidden rounds and unopened case suggestions are kept. A
// conversation picked up after that still works: the model then looks things up again.
const Retention = 30 * 24 * time.Hour

// Store keeps what the chat needs between calls: the rounds a harness's conversation doesn't
// hold, and the cases the model suggested.
type Store struct{ q *dbq.Queries }

func NewStore(pool *pgxpool.Pool) *Store { return &Store{q: dbq.New(pool)} }

// Prune deletes what is older than its retention at the given time: rounds and suggestions
// by when they were made, threads by their last question (D117).
func (s *Store) Prune(ctx context.Context, now time.Time) (int64, error) {
	n, err := s.q.DeleteChatRoundsBefore(ctx, now.Add(-Retention))
	if err != nil {
		return 0, err
	}
	m, err := s.q.DeleteCaseSuggestionsBefore(ctx, now.Add(-Retention))
	if err != nil {
		return n, err
	}
	k, err := s.q.DeleteChatThreadsBefore(ctx, now.Add(-ThreadRetention))
	return n + m + k, err
}

// SuggestedCase is a case the model suggested to a person: what the case would say. Nothing
// starts from it; the person opens the case themselves.
type SuggestedCase struct {
	ID          uuid.UUID `json:"id"`
	RepoID      uuid.UUID `json:"repoId"`
	Repo        string    `json:"repo" doc:"The repository's name"`
	Title       string    `json:"title"`
	Description string    `json:"description"`
	// URL opens Zunft with the case filled in, for the person to open or edit.
	URL string `json:"url,omitempty"`
}

// Suggest keeps a suggestion for the person.
func (s *Store) Suggest(ctx context.Context, u core.User, repo runs.Repo, title, description string) (SuggestedCase, error) {
	title = strings.Join(strings.Fields(title), " ")
	description = strings.TrimSpace(description)
	switch {
	case title == "" || len(title) > 200:
		return SuggestedCase{}, core.Invalid("Give the case a title of one line: what should change.")
	case description == "":
		return SuggestedCase{}, core.Invalid("Describe what should change and why, complete enough to work from without this conversation.")
	case len(description) > 20000:
		return SuggestedCase{}, core.Invalid("The description is too long; keep it under 20,000 characters.")
	}
	row, err := s.q.InsertCaseSuggestion(ctx, dbq.InsertCaseSuggestionParams{UserID: u.ID, RepoID: repo.ID, Title: title, Description: description})
	if err != nil {
		return SuggestedCase{}, err
	}
	return SuggestedCase{ID: row.ID, RepoID: repo.ID, Repo: repo.Name, Title: row.Title, Description: row.Description}, nil
}

// Suggestion returns a person's own suggestion.
func (s *Store) Suggestion(ctx context.Context, u core.User, id uuid.UUID) (SuggestedCase, error) {
	row, err := s.q.GetCaseSuggestion(ctx, dbq.GetCaseSuggestionParams{ID: id, UserID: u.ID})
	if errors.Is(err, pgx.ErrNoRows) {
		return SuggestedCase{}, core.ErrNotFound
	}
	if err != nil {
		return SuggestedCase{}, err
	}
	return SuggestedCase{ID: row.ID, RepoID: row.RepoID, Repo: row.RepoName, Title: row.Title, Description: row.Description}, nil
}

// A harness sends its whole conversation with every call, as it knows it: one answer of the
// model where Zunft made several model calls and ran tools in between. Without those rounds the
// model would have forgotten what it looked up by its next call, and would look it up again
// every time. So the answer carries a line that says what Zunft did, for the person, with a
// reference; the rounds are kept under it, and when the line comes back in a conversation, the
// answer is replaced by the rounds it stood for. The model then reads the same conversation it
// had, which also keeps its server's prompt cache valid.

// NewRef makes the reference for one answer's rounds.
func NewRef() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return "z" + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b))[:12]
}

// markerLine finds the line in an answer, with whatever follows it on the line's end.
var markerLine = regexp.MustCompile(`(?m)^> Zunft [^\n]*\(ref (z[a-z2-7]{12})\)[ \t]*\n?`)

// Marker is the line an answer carries for the tools Zunft ran for it: what they did, and the
// reference of the rounds. It ends its paragraph.
func Marker(uses []*ToolUse, ref string) string {
	var did []string
	for i, u := range uses {
		if i == 6 {
			did = append(did, "and more")
			break
		}
		d := u.Did
		if u.Case != nil && u.Case.URL != "" {
			d += " (open it: " + u.Case.URL + ")"
		} else if u.Failed {
			d = "tried " + u.Doing
		}
		did = append(did, d)
	}
	return "> Zunft " + strings.Join(did, "; ") + ". (ref " + ref + ")\n\n"
}

// SaveRounds keeps the messages one answer stood for.
func (s *Store) SaveRounds(ctx context.Context, user uuid.UUID, ref string, messages []json.RawMessage) error {
	raw, err := json.Marshal(messages)
	if err != nil {
		return err
	}
	return s.q.InsertChatRounds(ctx, dbq.InsertChatRoundsParams{Ref: ref, UserID: user, Messages: raw})
}

// Expand puts the rounds back into a conversation a harness sent: each answer that carries a
// reference becomes the messages it stood for. One whose rounds are gone (too old, or another
// person's) keeps its text without the line.
func (s *Store) Expand(ctx context.Context, user uuid.UUID, messages []json.RawMessage) ([]json.RawMessage, error) {
	type marked struct {
		at  int
		ref string
	}
	var found []marked
	var refs []string
	for i, m := range messages {
		// Cheap first: most messages carry no line.
		if !strings.Contains(string(m), "(ref z") {
			continue
		}
		var msg struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		}
		if json.Unmarshal(m, &msg) != nil || msg.Role != "assistant" {
			continue
		}
		if ref := markerRef(msg.Content); ref != "" {
			found = append(found, marked{i, ref})
			refs = append(refs, ref)
		}
	}
	if len(found) == 0 {
		return messages, nil
	}
	rows, err := s.q.ChatRounds(ctx, dbq.ChatRoundsParams{UserID: user, Refs: refs})
	if err != nil {
		return nil, err
	}
	kept := map[string][]json.RawMessage{}
	for _, r := range rows {
		var msgs []json.RawMessage
		if json.Unmarshal(r.Messages, &msgs) == nil && len(msgs) > 0 {
			kept[r.Ref] = msgs
		}
	}
	out := make([]json.RawMessage, 0, len(messages)+len(rows)*2)
	next := 0
	for i, m := range messages {
		if next < len(found) && found[next].at == i {
			if msgs, ok := kept[found[next].ref]; ok {
				out = append(out, msgs...)
			} else {
				out = append(out, withoutMarker(m))
			}
			next++
			continue
		}
		out = append(out, m)
	}
	return out, nil
}

// contentTexts calls f with each piece of text in a message's content, which is a string or a
// list of parts, and returns the content with what f made of them.
func contentTexts(content json.RawMessage, f func(string) string) json.RawMessage {
	var text string
	if json.Unmarshal(content, &text) == nil {
		b, _ := json.Marshal(f(text))
		return b
	}
	var parts []map[string]json.RawMessage
	if json.Unmarshal(content, &parts) != nil {
		return content
	}
	for _, p := range parts {
		var t string
		if json.Unmarshal(p["text"], &t) == nil {
			p["text"], _ = json.Marshal(f(t))
		}
	}
	b, _ := json.Marshal(parts)
	return b
}

func markerRef(content json.RawMessage) string {
	ref := ""
	contentTexts(content, func(t string) string {
		if m := markerLine.FindStringSubmatch(t); m != nil && ref == "" {
			ref = m[1]
		}
		return t
	})
	return ref
}

// withoutMarker returns an assistant message without Zunft's line.
func withoutMarker(m json.RawMessage) json.RawMessage {
	var msg map[string]json.RawMessage
	if json.Unmarshal(m, &msg) != nil {
		return m
	}
	msg["content"] = contentTexts(msg["content"], func(t string) string {
		return strings.TrimSpace(markerLine.ReplaceAllString(t, ""))
	})
	b, _ := json.Marshal(msg)
	return b
}
