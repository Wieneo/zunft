package llm_test

import (
	"log/slog"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/prometheus/client_golang/prometheus"

	"zunft/internal/db/dbq"
	"zunft/internal/llm"
	"zunft/internal/testdb"
)

func ptr[T any](v T) *T { return &v }

func TestStoreAndCapacityReport(t *testing.T) {
	pool := testdb.New(t)
	store := llm.NewStore(pool, llm.NewMetrics(prometheus.NewRegistry()), slog.Default())
	reports := llm.NewReports(pool, llm.Settings{Model: "qwen-27b", HardCapDay: 4, HardCapNight: 8})
	mem0 := llm.Caller{Kind: "service", Name: "mem0", Priority: llm.PriorityMemory}

	// Nothing recorded yet, and no gate: no call has gone through the proxy.
	c, err := reports.Capacity(t.Context(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if c.Gate != nil || len(c.Callers) != 0 || c.Settings.Model != "qwen-27b" {
		t.Fatalf("empty capacity = %+v", c)
	}

	now := time.Now()
	for i, d := range []time.Duration{2 * time.Second, 4 * time.Second, 6 * time.Second} {
		store.Record(llm.Call{
			Started: now.Add(-time.Duration(i) * time.Minute), Caller: mem0, Endpoint: "chat", Status: 200,
			QueueWait: time.Duration(i) * time.Second, Duration: d, PromptTokens: ptr(1000), OutputTokens: ptr(60),
			LimitAtStart: 2,
		})
	}
	store.Record(llm.Call{Started: now, Caller: mem0, Endpoint: "chat", Status: 429, Error: "rate limited", Duration: time.Second, Slow: true, LimitAtStart: 2})
	store.Record(llm.Call{Started: now, Caller: mem0, Endpoint: "embeddings", Status: 200, Duration: 100 * time.Millisecond, PromptTokens: ptr(20)})
	// A call older than a day counts only in the recent list.
	store.Record(llm.Call{Started: now.Add(-25 * time.Hour), Caller: mem0, Endpoint: "chat", Status: 200, Duration: time.Second})

	var got llm.Capacity
	waitUntil(t, func() bool {
		got, err = reports.Capacity(t.Context(), time.Now())
		return err == nil && len(got.Recent) == 6
	})
	// Everything is stored now; read once more, so no part of the report predates an insert.
	if got, err = reports.Capacity(t.Context(), time.Now()); err != nil {
		t.Fatal(err)
	}
	var chat llm.CallerUsage
	for _, u := range got.Callers {
		if u.Endpoint == "chat" {
			chat = u
		}
	}
	if chat.Calls != 4 || chat.Errors != 1 || chat.Slow != 1 || chat.DurationP50Ms != 3000 || chat.PromptTokens != 3000 || chat.OutputTokens != 180 {
		t.Errorf("chat usage = %+v", chat)
	}
	// 60 output tokens in 2, 4 and 6 seconds: a median of 15 tokens per second.
	if chat.TokensPerSecondP50 != 15 {
		t.Errorf("tokens per second = %v, want 15", chat.TokensPerSecondP50)
	}
	if len(got.Callers) != 2 {
		t.Errorf("callers = %+v, want chat and embeddings", got.Callers)
	}

	// Pruning removes what's older than the cut-off.
	n, err := store.Prune(t.Context(), now.Add(-24*time.Hour))
	if err != nil || n != 1 {
		t.Errorf("pruned %d (%v), want the one old call", n, err)
	}
}

func waitUntil(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Two limit changes in one gate transaction (the cap drops, then the same call's sample moves
// the limit) share a timestamp; the capacity page keys rows by id, so both must come back
// with distinct ids.
func TestCapacityLimitChangesShareTimestamp(t *testing.T) {
	pool := testdb.New(t)
	ctx := t.Context()
	q := dbq.New(pool)
	if err := q.InitLLMGate(ctx, dbq.InitLLMGateParams{AdaptiveLimit: 4, HardCap: 4}); err != nil {
		t.Fatal(err)
	}
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		tq := q.WithTx(tx)
		if err := tq.InsertLLMLimitChange(ctx, dbq.InsertLLMLimitChangeParams{LimitValue: 2, HardCap: 4, Reason: "working hours: lower hard cap"}); err != nil {
			return err
		}
		return tq.InsertLLMLimitChange(ctx, dbq.InsertLLMLimitChangeParams{LimitValue: 1, HardCap: 4, Reason: "slow or failed call"})
	})
	if err != nil {
		t.Fatal(err)
	}
	reports := llm.NewReports(pool, llm.Settings{})
	c, err := reports.Capacity(ctx, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Limits) != 2 {
		t.Fatalf("limits = %+v, want both changes of one transaction", c.Limits)
	}
	if !c.Limits[0].At.Equal(c.Limits[1].At) {
		t.Fatalf("limits = %+v, want one timestamp for both", c.Limits)
	}
	if c.Limits[0].ID == c.Limits[1].ID {
		t.Fatalf("limits = %+v, want distinct ids", c.Limits)
	}
}

// The model has room only with a live gate, nothing waiting and a slot free (D95).
func TestIdle(t *testing.T) {
	pool := testdb.New(t)
	ctx := t.Context()
	reports := llm.NewReports(pool, llm.Settings{})
	q := dbq.New(pool)
	idle := func() bool {
		t.Helper()
		ok, err := reports.Idle(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if idle() {
		t.Error("idle without a gate")
	}
	if err := q.InitLLMGate(ctx, dbq.InitLLMGateParams{AdaptiveLimit: 2, HardCap: 4}); err != nil {
		t.Fatal(err)
	}
	if !idle() {
		t.Error("not idle with nothing running")
	}
	one, _ := q.InsertLLMSlot(ctx, dbq.InsertLLMSlotParams{Priority: 1, Owner: "test"})
	if _, err := pool.Exec(ctx, "UPDATE llm_slots SET granted_at = now() WHERE id = $1", one); err != nil {
		t.Fatal(err)
	}
	if !idle() {
		t.Error("not idle with one of two slots running")
	}
	waiting, _ := q.InsertLLMSlot(ctx, dbq.InsertLLMSlotParams{Priority: 1, Owner: "test"})
	if idle() {
		t.Error("idle while a call waits")
	}
	if _, err := pool.Exec(ctx, "UPDATE llm_slots SET granted_at = now() WHERE id = $1", waiting); err != nil {
		t.Fatal(err)
	}
	if idle() {
		t.Error("idle with every slot of the adaptive limit running")
	}
	if _, err := pool.Exec(ctx, "DELETE FROM llm_slots; UPDATE llm_gate SET updated_at = now() - interval '2 minutes'"); err != nil {
		t.Fatal(err)
	}
	if idle() {
		t.Error("idle with a gate no proxy kept up to date")
	}
}
