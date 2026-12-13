package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zunft/internal/core"
	"zunft/internal/db/dbq"
	"zunft/internal/llm"
)

// ThreadRetention is how long a thread is kept after its last question (D117), like the agents'
// transcripts (D25).
const ThreadRetention = 90 * 24 * time.Hour

// While a turn is answered, its server marks it alive every beat, with the answer so far. One
// that hasn't been marked for a while broke off with its server (a restart, a crash): it isn't
// waited for any more, and what was kept of it stays.
const (
	beat      = 5 * time.Second
	beatsLost = 30 * time.Second
)

func brokenOff(seen time.Time) bool { return time.Since(seen) > beatsLost }

// maxThinking is the most of a turn's thinking that is kept, in bytes.
const maxThinking = 64 << 10

const maxQuestion = 20000

// ChatInstructions are the system prompt of the chat in the UI.
const ChatInstructions = `You are the chat of Zunft, this company's AI hub. People here ask you about the company's code, services, decisions and ways of working, and anything else.

Your tools read what the company knows: the team's memory, every repository with its summary and its code, the services, and Jira where it's connected. They only read.
- For a question about the company, look it up before you answer. Don't answer such a question from memory.
- The repositories are listed below. For a question about one of them, read its summary first, then the files that matter.
- For a question across repositories ("which of our services use X", "what do we use for Y"), search the code of all repositories at once: ` + Prefix + `search_code without a repository, limited to the files that tell, such as go.mod, package.json, pyproject.toml, Dockerfile or *.proto.
- When a lookup finds nothing, try another way before you answer: other words, the list of repositories, a summary, a search of all repositories. Answer with what you found, and say what you couldn't find.
- Never ask the person to look something up, or to give you words to search for: you have the tools. Ask only when the question itself is unclear.
- Say what the answer rests on: the repository, the file and its lines, the Jira issue's key, or the team's memory.
- Don't make up files, functions or decisions.
- A question that has nothing to do with the company (explain a concept, write a text) you answer directly, without tools.
- When the person and you agree that something should be built or changed in one of the company's repositories, offer to suggest it as a case with ` + Prefix + `suggest_case. It only suggests: the person opens the case in Zunft themselves, and Zunft's agents plan and implement it then. Suggest once they agree, not before.

Answer briefly, in Markdown. Put code in fenced blocks.`

// Threads is the chat in the UI (D117): a person's conversations, each question answered by the
// model with Zunft's tools in reach, which only read. The person watches the answer come, with
// what Zunft looks up for it, and the answer says what it rests on.
type Threads struct {
	Store     *Store
	Engine    *Engine
	Knowledge *Knowledge
	// ContextWindow is the model's, in tokens: older turns leave the model's view when a
	// conversation outgrows half of it.
	ContextWindow int
	// ReasoningEffort goes to the model with every call, e.g. "low"; empty sends none, so the
	// model thinks as it does by default.
	ReasoningEffort string
	Log             *slog.Logger
}

// ThreadSummary is a thread in the list.
type ThreadSummary struct {
	ID        uuid.UUID `json:"id"`
	Title     string    `json:"title"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// Thread is a conversation with its turns.
type Thread struct {
	ThreadSummary
	CreatedAt time.Time `json:"createdAt"`
	Turns     []Turn    `json:"turns"`
}

// Turn is one question with its answer.
type Turn struct {
	ID       int64  `json:"id"`
	Question string `json:"question"`
	Answer   string `json:"answer"`
	Status   string `json:"status" enum:"running,done,stopped,failed"`
	Error    string `json:"error,omitempty"`
	// Lookups are Zunft's tools as they ran for the answer.
	Lookups []Lookup `json:"lookups"`
	// Thinking is what the model thought before and between its lookups, as far as its server
	// sends it; ThinkingMs how long it thought.
	Thinking   string `json:"thinking"`
	ThinkingMs int    `json:"thinkingMs"`
	// Basis says what the answer rests on: what Zunft looked up for it; nothing, though Zunft
	// looked; what it looked up earlier in the thread; the list of repositories Zunft gives the
	// model with every question; or the model alone, which nobody checked.
	Basis string `json:"basis" enum:"sources,nothing,earlier,list,model"`
	// Unchecked are the files and issues the answer names that Zunft never showed the model in
	// this thread.
	Unchecked []string  `json:"unchecked"`
	CreatedAt time.Time `json:"createdAt"`
}

// Lookup is one of Zunft's tools as it ran, for people.
type Lookup struct {
	ID string `json:"id"`
	// At is how much of the turn's thinking came before it, in bytes.
	At      int            `json:"at"`
	Doing   string         `json:"doing"`
	Did     string         `json:"did"`
	Failed  bool           `json:"failed"`
	Sources []ChatSource   `json:"sources"`
	Case    *SuggestedCase `json:"case,omitempty"`
}

func lookupOf(u *ToolUse) Lookup {
	l := Lookup{ID: u.ID, At: u.ThoughtAt, Doing: u.Doing, Did: u.Did, Failed: u.Failed, Sources: u.Sources, Case: u.Case}
	if l.Sources == nil {
		l.Sources = []ChatSource{}
	}
	return l
}

func (s *Store) thread(ctx context.Context, u core.User, id uuid.UUID) (dbq.ChatThread, error) {
	t, err := s.q.GetChatThread(ctx, dbq.GetChatThreadParams{ID: id, UserID: u.ID})
	if errors.Is(err, pgx.ErrNoRows) {
		return t, core.ErrNotFound
	}
	return t, err
}

// List returns a person's threads, the one asked in last first.
func (t *Threads) List(ctx context.Context, u core.User) ([]ThreadSummary, error) {
	rows, err := t.Store.q.ListChatThreads(ctx, dbq.ListChatThreadsParams{UserID: u.ID, MaxRows: 200})
	if err != nil {
		return nil, err
	}
	out := make([]ThreadSummary, len(rows))
	for i, r := range rows {
		out[i] = ThreadSummary{ID: r.ID, Title: r.Title, UpdatedAt: r.UpdatedAt}
	}
	return out, nil
}

// Get returns a person's own thread.
func (t *Threads) Get(ctx context.Context, u core.User, id uuid.UUID) (Thread, error) {
	row, err := t.Store.thread(ctx, u, id)
	if err != nil {
		return Thread{}, err
	}
	turns, err := t.Store.q.ChatTurns(ctx, id)
	if err != nil {
		return Thread{}, err
	}
	keys := t.issueKeys(ctx)
	var listed []string // the repositories' names, as the model's list gives them
	if all, err := t.Knowledge.Catalogue(ctx); err == nil {
		for _, r := range all {
			listed = append(listed, r.Name)
		}
	}
	out := Thread{ThreadSummary: ThreadSummary{ID: row.ID, Title: row.Title, UpdatedAt: row.UpdatedAt}, CreatedAt: row.CreatedAt, Turns: make([]Turn, len(turns))}
	var shown []string // what the model was shown so far in the thread, and what the person wrote
	sourced := false
	for i, r := range turns {
		var uses []*ToolUse
		_ = json.Unmarshal(r.Uses, &uses)
		turn := Turn{
			ID: r.ID, Question: r.Question, Answer: r.Answer, Status: r.Status, Error: r.Error,
			Thinking: r.Thinking, ThinkingMs: int(r.ThinkingMs), Lookups: make([]Lookup, len(uses)), CreatedAt: r.CreatedAt,
		}
		if turn.Status == "running" && brokenOff(r.SeenAt) {
			turn.Status, turn.Error = "failed", "The answer broke off: Zunft stopped while it was answering."
		}
		shown = append(shown, r.Question)
		found, looked := false, false
		for j, use := range uses {
			turn.Lookups[j] = lookupOf(use)
			shown = append(shown, use.Result)
			if use.Case == nil {
				looked = true
				found = found || (!use.Failed && len(use.Sources) > 0)
			}
		}
		switch {
		case found:
			turn.Basis = "sources"
		case looked:
			turn.Basis = "nothing"
		case sourced:
			turn.Basis = "earlier"
		case namesRepo(turn.Answer, listed):
			turn.Basis = "list"
		default:
			turn.Basis = "model"
		}
		sourced = sourced || found
		turn.Unchecked = unchecked(turn.Answer, shown, keys)
		out.Turns[i] = turn
	}
	return out, nil
}

// Delete removes a person's own thread.
func (t *Threads) Delete(ctx context.Context, u core.User, id uuid.UUID) error {
	n, err := t.Store.q.DeleteChatThread(ctx, dbq.DeleteChatThreadParams{ID: id, UserID: u.ID})
	if err == nil && n == 0 {
		return core.ErrNotFound
	}
	return err
}

// issueKeys are the keys of the connected Jira projects: what an issue's key starts with.
func (t *Threads) issueKeys(ctx context.Context) []string {
	if t.Knowledge == nil || t.Knowledge.Jira == nil {
		return nil
	}
	projects, err := t.Knowledge.Jira.List(ctx)
	if err != nil {
		return nil
	}
	keys := make([]string, len(projects))
	for i, p := range projects {
		keys[i] = p.Key
	}
	return keys
}

var (
	urlLike = regexp.MustCompile(`https?://\S+`)
	// A file by its name: with directories or without, with an ending code and configuration
	// files have, and maybe a line.
	fileLike  = regexp.MustCompile(`(?:[\w.@-]+/)*[\w.@-]+\.(?:go|mod|sum|py|toml|cfg|ts|tsx|js|jsx|mjs|svelte|vue|java|kt|scala|rb|rs|c|h|cc|cpp|hpp|cs|php|swift|sh|bash|sql|proto|tf|yaml|yml|json|xml|ini|env|md|txt|html|css|scss|gradle|lock)\b`)
	issueLike = regexp.MustCompile(`\b([A-Z][A-Z0-9]{1,9})-\d+\b`)
)

// unchecked lists the files and Jira issues an answer names that nothing shown to the model in
// the thread contains: not a tool's result, not the person's own words. The model may be right
// about them all the same; nobody checked. Evidence decides, the model explains.
func unchecked(answer string, shown []string, issueKeys []string) []string {
	if strings.TrimSpace(answer) == "" {
		return []string{}
	}
	text := urlLike.ReplaceAllString(answer, " ")
	contains := func(s string) bool {
		return slices.ContainsFunc(shown, func(t string) bool { return strings.Contains(t, s) })
	}
	// A path counts as shown with fewer directories in front, too: models put the repository's
	// name before a path they read ("billing-api/internal/retry.go"). A bare file name at the end
	// of a longer path proves nothing, so at least one directory has to stay.
	seen := func(s string) bool {
		for {
			if contains(s) {
				return true
			}
			_, rest, ok := strings.Cut(s, "/")
			if !ok || !strings.Contains(rest, "/") {
				return false
			}
			s = rest
		}
	}
	out := []string{}
	add := func(s string) {
		if len(out) < 8 && !slices.Contains(out, s) && !seen(s) {
			out = append(out, s)
		}
	}
	for _, f := range fileLike.FindAllString(text, -1) {
		f = strings.TrimLeft(f, "./")
		// A name as everyone has one says nothing about this company's code.
		if !strings.Contains(f, "/") && slices.Contains([]string{"README.md", "go.mod", "go.sum", "package.json", "Makefile", "AGENTS.md"}, f) {
			continue
		}
		if f != "" {
			add(f)
		}
	}
	for _, m := range issueLike.FindAllStringSubmatch(text, -1) {
		if slices.Contains(issueKeys, m[1]) {
			add(m[0])
		}
	}
	return out
}

// namesRepo reports whether an answer names one of the repositories, by its full name or by the
// last part of it.
func namesRepo(answer string, names []string) bool {
	lower := strings.ToLower(answer)
	for _, n := range names {
		for _, name := range []string{n, n[strings.LastIndex(n, "/")+1:]} {
			name = strings.ToLower(name)
			if len(name) < 3 {
				continue
			}
			for at := 0; ; {
				i := strings.Index(lower[at:], name)
				if i < 0 {
					break
				}
				i += at
				end := i + len(name)
				// A full stop after a name ends the sentence, unless the name goes on after it.
				after := end == len(lower) || !nameChar(lower[end]) ||
					lower[end] == '.' && (end+1 == len(lower) || !nameChar(lower[end+1]) || lower[end+1] == '.')
				before := i == 0 || !nameChar(lower[i-1])
				if before && after {
					return true
				}
				at = i + 1
			}
		}
	}
	return false
}

func nameChar(c byte) bool {
	return c == '-' || c == '_' || c == '.' || c == '/' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9'
}

// title makes a thread's title from its first question.
func title(question string) string {
	t := strings.Join(strings.Fields(question), " ")
	if r := []rune(t); len(r) > 80 {
		t = string(r[:79]) + "…"
	}
	return t
}

// conversation is what the model reads for a new question: the system prompt with the list of
// repositories, the earlier turns as they went (its own answers and the tools' results), and the
// question. When that outgrows
// half the model's context, the oldest turns leave its view; forgotten says how many.
func (t *Threads) conversation(u core.User, repos string, turns []dbq.ChatTurn, question string) (messages []json.RawMessage, forgotten int) {
	budget := max(t.ContextWindow, 8000) * 2 // characters: about half the window's tokens
	var kept [][]json.RawMessage
	used := len(question)
	for i := len(turns) - 1; i >= 0; i-- {
		turn := turns[i]
		q, _ := json.Marshal(map[string]string{"role": "user", "content": turn.Question})
		msgs := []json.RawMessage{q}
		var answer []json.RawMessage
		switch {
		case turn.Status == "done" && json.Unmarshal(turn.Messages, &answer) == nil && len(answer) > 0:
			msgs = append(msgs, answer...)
		case strings.TrimSpace(turn.Answer) != "":
			// An answer that was stopped or broke off: its text as far as it got.
			a, _ := json.Marshal(map[string]string{"role": "assistant", "content": turn.Answer + "\n\n(The answer ended here.)"})
			msgs = append(msgs, a)
		default:
			continue // a question that got no answer
		}
		size := 0
		for _, m := range msgs {
			size += len(m)
		}
		if used+size > budget {
			forgotten = i + 1
			break
		}
		used += size
		kept = append(kept, msgs)
	}
	prompt := ChatInstructions + "\n\nThe person you talk with is " + u.DisplayName + ". Today is " + time.Now().Format("2 January 2006") + "."
	if repos != "" {
		prompt += "\n\n" + repos
	}
	sys, _ := json.Marshal(map[string]string{"role": "system", "content": prompt})
	messages = append(messages, sys)
	for _, msgs := range slices.Backward(kept) {
		messages = append(messages, msgs...)
	}
	q, _ := json.Marshal(map[string]string{"role": "user", "content": question})
	return append(messages, q), forgotten
}

type askBody struct {
	// Thread is the thread the question continues; empty starts one.
	Thread   string `json:"thread"`
	Question string `json:"question"`
}

// Ask answers a question in a thread, as a stream of server-sent events: POST with
// {"thread": "<id or empty>", "question": "…"}. Each event is a JSON object with a type:
//
//	turn      the thread and the turn the answer belongs to, first
//	thinking  a piece of the model's thinking
//	text      a piece of the answer
//	lookup    one of Zunft's tools: at its start (running: true), and when it's done
//	done      the turn as it's kept, with what it rests on
//	error     the answer broke off; the turn is kept as far as it got
//
// The answer is tied to the request: when the person stops it or the page goes, it ends, and
// what there is of it is kept.
func (t *Threads) Ask(w http.ResponseWriter, r *http.Request) {
	u, ok := core.UserFrom(r.Context())
	if !ok {
		http.Error(w, `{"title":"Unauthorized","status":401,"detail":"Please log in."}`, http.StatusUnauthorized)
		return
	}
	problem := func(status int, detail string) {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"title": http.StatusText(status), "status": status, "detail": detail})
	}
	var in askBody
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&in); err != nil {
		problem(http.StatusBadRequest, "The request isn't JSON.")
		return
	}
	question := strings.TrimSpace(in.Question)
	if question == "" || len(question) > maxQuestion {
		problem(http.StatusUnprocessableEntity, "Ask something, in at most 20,000 characters.")
		return
	}
	ctx := r.Context()
	q := t.Store.q
	var thread dbq.ChatThread
	var earlier []dbq.ChatTurn
	var err error
	if in.Thread == "" {
		thread, err = q.InsertChatThread(ctx, dbq.InsertChatThreadParams{UserID: u.ID, Title: title(question)})
	} else {
		id, perr := uuid.Parse(in.Thread)
		if perr != nil {
			problem(http.StatusNotFound, "No such chat.")
			return
		}
		if thread, err = t.Store.thread(ctx, u, id); errors.Is(err, core.ErrNotFound) {
			problem(http.StatusNotFound, "No such chat.")
			return
		}
		if err == nil {
			earlier, err = q.ChatTurns(ctx, id)
		}
	}
	if err != nil {
		t.Log.Error("chat: open thread", "err", err)
		problem(http.StatusInternalServerError, "Couldn't open the chat.")
		return
	}
	if n := len(earlier); n > 0 && earlier[n-1].Status == "running" && !brokenOff(earlier[n-1].SeenAt) {
		problem(http.StatusConflict, "This chat is still answering your last question.")
		return
	}
	turn, err := q.InsertChatTurn(ctx, dbq.InsertChatTurnParams{ThreadID: thread.ID, Question: question})
	if err == nil {
		err = q.TouchChatThread(ctx, thread.ID)
	}
	if err != nil {
		t.Log.Error("chat: add turn", "err", err)
		problem(http.StatusInternalServerError, "Couldn't keep the question.")
		return
	}

	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	sink := &threadSink{w: w}
	messages, forgotten := t.conversation(u, t.Knowledge.RepoList(ctx), earlier, question)
	sink.send(map[string]any{"type": "turn", "thread": thread.ID, "title": thread.Title, "turn": turn.ID, "forgotten": forgotten})

	body := map[string]json.RawMessage{}
	body["messages"], _ = json.Marshal(messages)
	if t.ReasoningEffort != "" {
		body["reasoning_effort"], _ = json.Marshal(t.ReasoningEffort)
	}
	// The heartbeat: the turn is alive, with the answer so far, until it ends.
	beating := make(chan struct{})
	go func() {
		tick := time.NewTicker(beat)
		defer tick.Stop()
		for {
			select {
			case <-beating:
				return
			case <-tick.C:
				answer, thinking, _ := sink.sofar()
				bctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), beat)
				if err := q.BeatChatTurn(bctx, dbq.BeatChatTurnParams{ID: turn.ID, Answer: answer, Thinking: thinking}); err != nil {
					t.Log.Warn("chat: mark the turn alive", "err", err)
				}
				cancel()
			}
		}
	}()
	res, runErr := t.Engine.Run(ctx, Request{
		User: u, Caller: llm.Caller{Kind: "person", Name: "chat", Ungated: true},
		Body: body, Tools: t.Knowledge.Tools(ctx, false),
	}, sink)
	close(beating)

	// How it ended, and what is kept of it. Kept also when the person is gone by now.
	status, failure := "done", ""
	switch {
	case runErr != nil && ctx.Err() != nil:
		status = "stopped"
	case runErr != nil:
		status, failure = "failed", "The model is unreachable."
		if ve, ok := errors.AsType[*core.ValidationError](runErr); ok {
			failure = ve.Msg
		}
		t.Log.Warn("chat: answer broke off", "err", runErr)
	case res.Status != http.StatusOK:
		status, failure = "failed", modelRefusal(res)
	}
	var kept []byte
	if status == "done" {
		// The next question comes after this answer, and a model reads only the thinking of the
		// answer it's working on; the thinking to show is kept on its own.
		kept, _ = json.Marshal(withoutThinking(res.Messages))
	}
	uses, _ := json.Marshal(res.Uses)
	if res.Uses == nil {
		uses = []byte("[]")
	}
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	answer, thinking, thinkingMs := sink.sofar()
	if err := q.FinishChatTurn(save, dbq.FinishChatTurnParams{
		ID: turn.ID, Answer: answer, Thinking: thinking, ThinkingMs: int32(thinkingMs),
		Messages: kept, Uses: uses, Status: status, Error: failure,
	}); err != nil {
		t.Log.Error("chat: keep the answer", "err", err)
		sink.send(map[string]any{"type": "error", "message": "The answer couldn't be kept."})
		return
	}
	switch status {
	case "stopped":
		return // nobody is listening any more
	case "failed":
		sink.send(map[string]any{"type": "error", "message": failure})
		return
	}
	// The turn as the thread shows it from now on.
	if full, err := t.Get(save, u, thread.ID); err == nil && len(full.Turns) > 0 {
		sink.send(map[string]any{"type": "done", "turn": full.Turns[len(full.Turns)-1]})
	}
}

// modelRefusal is what the model said when it refused a call, for the person.
func modelRefusal(res Result) string {
	var e struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(res.Error, &e) == nil && e.Error.Message != "" {
		return "The model refused: " + e.Error.Message
	}
	return fmt.Sprintf("The model answered with status %d.", res.Status)
}

// threadSink writes an answer to the chat page as events, and keeps its text and the model's
// thinking. The heartbeat reads what it kept while the answer is still being written.
type threadSink struct {
	w http.ResponseWriter

	mu       sync.Mutex
	answer   strings.Builder
	thinking strings.Builder
	// The thinking's time: since when the model thinks now, and how long it thought before.
	thinkingSince time.Time
	thought       time.Duration
	// Something other than thinking came since the model last thought: its next thoughts start a
	// paragraph of their own.
	broke bool
}

func (s *threadSink) send(v any) {
	b, _ := json.Marshal(v)
	fmt.Fprintf(s.w, "data: %s\n\n", b)
	if f, ok := s.w.(http.Flusher); ok {
		f.Flush()
	}
}

// sofar is the answer and the thinking as far as they go, and how long the model thought.
func (s *threadSink) sofar() (answer, thinking string, ms int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.thought
	if !s.thinkingSince.IsZero() {
		d += time.Since(s.thinkingSince)
	}
	return s.answer.String(), s.thinking.String(), int(d.Milliseconds())
}

// stopThinking ends a stretch of thinking; s.mu is held.
func (s *threadSink) stopThinking() {
	if !s.thinkingSince.IsZero() {
		s.thought += time.Since(s.thinkingSince)
		s.thinkingSince = time.Time{}
	}
	s.broke = true
}

func (s *threadSink) Reasoning(text string) {
	s.mu.Lock()
	if s.thinkingSince.IsZero() {
		s.thinkingSince = time.Now()
	}
	if s.broke && s.thinking.Len() > 0 {
		text = "\n\n" + strings.TrimLeft(text, "\n")
	}
	s.broke = false
	if s.thinking.Len()+len(text) <= maxThinking {
		s.thinking.WriteString(text)
	}
	s.mu.Unlock()
	s.send(map[string]any{"type": "thinking", "text": text})
}

func (s *threadSink) Text(text string) {
	s.mu.Lock()
	s.stopThinking()
	s.answer.WriteString(text)
	s.mu.Unlock()
	s.send(map[string]any{"type": "text", "text": text})
}

// The chat brings no tools of its own, so the model has none to call but Zunft's.
func (s *threadSink) CallDelta(int, string, string, string) {}

func (s *threadSink) ToolStart(use *ToolUse) {
	s.mu.Lock()
	s.stopThinking()
	use.ThoughtAt = s.thinking.Len()
	// What the model wrote before it looked something up and what it writes after are two
	// paragraphs.
	gap := s.answer.Len() > 0 && !strings.HasSuffix(s.answer.String(), "\n\n")
	s.mu.Unlock()
	if gap {
		s.Text("\n\n")
	}
	s.send(map[string]any{"type": "lookup", "running": true, "lookup": lookupOf(use)})
}

func (s *threadSink) ToolEnd(use *ToolUse) {
	s.send(map[string]any{"type": "lookup", "running": false, "lookup": lookupOf(use)})
}
