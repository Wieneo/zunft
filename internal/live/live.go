// Package live tells the browsers what changed, so the UI updates without a reload. Postgres
// announces each change to a table people look at (the channel zunft_changes, from triggers);
// every server replica listens, gathers the tables for a moment, and sends them as server-sent
// events to the browsers it serves. The browser reloads what it shows of those tables.
package live

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"zunft/internal/core"
)

// Channel is the Postgres channel the triggers notify (migration 00028).
const Channel = "zunft_changes"

// All, sent instead of table names, means: reload everything (after the hub reconnected and may
// have missed changes).
const All = "*"

type Hub struct {
	dsn string
	log *slog.Logger
	// Gather is how long the hub collects changes before it sends them: a Jira poll or a big
	// transaction becomes one event.
	Gather time.Duration
	// Ping keeps idle streams open through proxies.
	Ping time.Duration

	mu   sync.Mutex
	subs map[chan []string]struct{}
	done chan struct{}
	once sync.Once
}

func New(dsn string, log *slog.Logger) *Hub {
	return &Hub{dsn: dsn, log: log, Gather: 500 * time.Millisecond, Ping: 25 * time.Second, subs: map[chan []string]struct{}{}, done: make(chan struct{})}
}

// Close ends the streams, e.g. when the server shuts down.
func (h *Hub) Close() { h.once.Do(func() { close(h.done) }) }

// Run listens until ctx is done, reconnecting after errors.
func (h *Hub) Run(ctx context.Context) {
	defer h.Close()
	first := true
	for ctx.Err() == nil {
		err := h.listen(ctx, first)
		if ctx.Err() != nil {
			return
		}
		first = false
		h.log.Warn("live: listening stopped; reconnecting", "err", err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
}

func (h *Hub) listen(ctx context.Context, first bool) error {
	conn, err := pgx.Connect(ctx, h.dsn)
	if err != nil {
		return err
	}
	defer conn.Close(context.WithoutCancel(ctx))
	if _, err := conn.Exec(ctx, "LISTEN "+Channel); err != nil {
		return err
	}
	if !first {
		h.broadcast([]string{All}) // changes may have been missed while disconnected
	}
	tables := make(chan string, 256)
	errc := make(chan error, 1)
	lctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		for {
			n, err := conn.WaitForNotification(lctx)
			if err != nil {
				errc <- err
				return
			}
			tables <- n.Payload
		}
	}()
	var pending []string
	var flush <-chan time.Time
	for {
		select {
		case err := <-errc:
			return err
		case t := <-tables:
			if !slices.Contains(pending, t) {
				pending = append(pending, t)
			}
			if flush == nil {
				flush = time.After(h.Gather)
			}
		case <-flush:
			h.broadcast(pending)
			pending, flush = nil, nil
		}
	}
}

func (h *Hub) broadcast(tables []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch := range h.subs {
		select {
		case ch <- tables:
		default: // a stream that doesn't keep up gets everything next time
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- []string{All}:
			default:
			}
		}
	}
}

func (h *Hub) subscribe() chan []string {
	ch := make(chan []string, 16)
	h.mu.Lock()
	h.subs[ch] = struct{}{}
	h.mu.Unlock()
	return ch
}

func (h *Hub) unsubscribe(ch chan []string) {
	h.mu.Lock()
	delete(h.subs, ch)
	h.mu.Unlock()
}

// ServeHTTP is GET /api/events: a stream of "change" events, each naming the tables that
// changed, for a signed-in user.
func (h *Hub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if _, ok := core.UserFrom(r.Context()); !ok {
		http.Error(w, "Please log in.", http.StatusUnauthorized)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no") // nginx: don't hold the events back
	rc := http.NewResponseController(w)
	ch := h.subscribe()
	defer h.unsubscribe(ch)
	if _, err := fmt.Fprint(w, "retry: 3000\n: connected\n\n"); err != nil || rc.Flush() != nil {
		return
	}
	ping := time.NewTicker(h.Ping)
	defer ping.Stop()
	for {
		var err error
		select {
		case <-r.Context().Done():
			return
		case <-h.done:
			return
		case tables := <-ch:
			b, _ := json.Marshal(map[string][]string{"tables": tables})
			_, err = fmt.Fprintf(w, "event: change\ndata: %s\n\n", b)
		case <-ping.C:
			_, err = fmt.Fprint(w, ": ping\n\n")
		}
		if err != nil || rc.Flush() != nil {
			return
		}
	}
}
