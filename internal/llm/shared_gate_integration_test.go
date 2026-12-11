package llm_test

import (
	"context"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"zunft/internal/db/dbq"
	"zunft/internal/llm"
	"zunft/internal/testdb"
)

// capSchedule is a schedule whose hard cap the test sets.
type capSchedule struct {
	mu    sync.Mutex
	cap   int
	night bool
}

func (s *capSchedule) HardCap(time.Time) (int, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cap, s.night
}

func (s *capSchedule) set(c int, night bool) {
	s.mu.Lock()
	s.cap, s.night = c, night
	s.mu.Unlock()
}

// replica starts a gate as one server replica would: with its background loop.
func replica(t *testing.T, pool *pgxpool.Pool, name string, start int, s llm.Schedule) *llm.SharedGate {
	t.Helper()
	g := llm.NewSharedGate(pool, name, start, s, nil, slog.Default())
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { g.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return g
}

func slots(t *testing.T, pool *pgxpool.Pool) dbq.CountLLMSlotsRow {
	t.Helper()
	c, err := dbq.New(pool).CountLLMSlots(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestSharedGateServesPriorityAcrossReplicas(t *testing.T) {
	pool := testdb.New(t)
	s := &capSchedule{cap: 1}
	a, b := replica(t, pool, "a", 1, s), replica(t, pool, "b", 1, s)

	hold, err := a.Acquire(t.Context(), llm.PrioritySweep)
	if err != nil {
		t.Fatal(err)
	}
	order := make(chan string, 3)
	for i, w := range []struct {
		g    *llm.SharedGate
		p    llm.Priority
		name string
	}{{b, llm.PrioritySweep, "sweep on b"}, {a, llm.PriorityReview, "review on a"}, {b, llm.PriorityAlert, "alert on b"}} {
		go func() {
			rel, err := w.g.Acquire(context.Background(), w.p)
			if err != nil {
				t.Error(err)
				return
			}
			order <- w.name
			rel(llm.Sample{Ignore: true})
		}()
		waitUntil(t, func() bool { return slots(t, pool).Waiting == int32(i+1) })
	}
	hold(llm.Sample{Ignore: true})
	for _, want := range []string{"alert on b", "review on a", "sweep on b"} {
		select {
		case got := <-order:
			if got != want {
				t.Fatalf("ran %q, want %q next", got, want)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("timed out waiting for %q", want)
		}
	}
	waitUntil(t, func() bool { c := slots(t, pool); return c.Running == 0 && c.Waiting == 0 })
}

func TestSharedGateAdaptsAndFollowsTheCap(t *testing.T) {
	pool := testdb.New(t)
	s := &capSchedule{cap: 4}
	g := replica(t, pool, "a", 2, s)
	ctx := t.Context()

	r1, _ := g.Acquire(ctx, llm.PriorityReview)
	r2, _ := g.Acquire(ctx, llm.PriorityReview)
	if g.Limit() != 2 {
		t.Fatalf("starting limit = %d, want 2", g.Limit())
	}
	r1(llm.Sample{Start: time.Now()}) // fast, all slots busy: one more
	if g.Limit() != 3 {
		t.Fatalf("limit after a fast call with all slots busy = %d, want 3", g.Limit())
	}
	r2(llm.Sample{Start: time.Now()}) // fast, but slots free: no change
	if g.Limit() != 3 {
		t.Fatalf("limit after a fast call with free slots = %d, want 3", g.Limit())
	}
	r3, _ := g.Acquire(ctx, llm.PriorityReview)
	r3(llm.Sample{Start: time.Now(), Slow: true})
	if g.Limit() != 1 {
		t.Fatalf("limit after a slow call = %d, want 1", g.Limit())
	}

	// At night the cap rises; the limit stays until calls show it can grow.
	s.set(8, true)
	if err := g.Grant(ctx); err != nil {
		t.Fatal(err)
	}
	c, err := llm.NewReports(pool, llm.Settings{}).Capacity(ctx, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if c.Gate == nil || c.Gate.HardCap != 8 || !c.Gate.Night || c.Gate.Limit != 1 || c.Gate.Stale {
		t.Fatalf("night gate = %+v", c.Gate)
	}
	reasons := []string{}
	for _, l := range c.Limits {
		reasons = append(reasons, l.Reason)
	}
	want := []string{"start", "all slots busy and calls fast", "slow or failed call", "night: higher hard cap"}
	if len(reasons) != len(want) {
		t.Fatalf("limit changes = %q, want %q", reasons, want)
	}
	for i := range want {
		if reasons[i] != want[i] {
			t.Fatalf("limit changes = %q, want %q", reasons, want)
		}
	}
}

func TestSharedGateLimitDropsWithTheCap(t *testing.T) {
	pool := testdb.New(t)
	s := &capSchedule{cap: 8, night: true}
	g := replica(t, pool, "a", 6, s)
	if err := g.Grant(t.Context()); err != nil {
		t.Fatal(err)
	}
	if g.Limit() != 6 {
		t.Fatalf("night limit = %d, want 6", g.Limit())
	}
	s.set(4, false)
	if err := g.Grant(t.Context()); err != nil {
		t.Fatal(err)
	}
	if g.Limit() != 4 {
		t.Fatalf("limit after the cap dropped = %d, want 4", g.Limit())
	}
	// A slow call now halves the limit that applies, not one above the cap.
	rel, _ := g.Acquire(t.Context(), llm.PriorityReview)
	rel(llm.Sample{Start: time.Now(), Slow: true})
	if g.Limit() != 2 {
		t.Errorf("limit after a slow call = %d, want 2", g.Limit())
	}
}

func TestSharedGateFreesDeadReplicasSlots(t *testing.T) {
	pool := testdb.New(t)
	s := &capSchedule{cap: 1}
	// Replica a takes the only slot and dies: no loop touches its slot any more.
	dead := llm.NewSharedGate(pool, "dead", 1, s, nil, slog.Default())
	if _, err := dead.Acquire(t.Context(), llm.PriorityReview); err != nil {
		t.Fatal(err)
	}
	b := replica(t, pool, "b", 1, s)
	got := make(chan struct{})
	go func() {
		rel, err := b.Acquire(context.Background(), llm.PriorityReview)
		if err == nil {
			close(got)
			rel(llm.Sample{Ignore: true})
		}
	}()
	waitUntil(t, func() bool { return slots(t, pool).Waiting == 1 })
	if _, err := pool.Exec(t.Context(), "UPDATE llm_slots SET seen_at = now() - interval '2 minutes' WHERE owner = 'dead'"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-got: // b's loop granted again within seconds, after expiring the dead slot
	case <-time.After(15 * time.Second):
		t.Fatal("the dead replica's slot was never freed")
	}
}

func TestSharedGateCallerGivesUpWhileWaiting(t *testing.T) {
	pool := testdb.New(t)
	g := replica(t, pool, "a", 1, &capSchedule{cap: 1})
	hold, _ := g.Acquire(t.Context(), llm.PriorityReview)
	ctx, cancel := context.WithCancel(t.Context())
	errs := make(chan error, 1)
	go func() {
		_, err := g.Acquire(ctx, llm.PriorityReview)
		errs <- err
	}()
	waitUntil(t, func() bool { return slots(t, pool).Waiting == 1 })
	cancel()
	if err := <-errs; err == nil {
		t.Fatal("a cancelled wait must fail")
	}
	if c := slots(t, pool); c.Waiting != 0 || c.Running != 1 {
		t.Errorf("slots = %+v, want nothing waiting and one running", c)
	}
	hold(llm.Sample{Ignore: true})
	if c := slots(t, pool); c.Running != 0 {
		t.Errorf("running after release = %d, want 0", c.Running)
	}
}

func TestSharedGateAgesWaitingCalls(t *testing.T) {
	pool := testdb.New(t)
	g := replica(t, pool, "a", 1, &capSchedule{cap: 1})
	g.SetAging(200 * time.Millisecond)

	hold, err := g.Acquire(t.Context(), llm.PriorityReview)
	if err != nil {
		t.Fatal(err)
	}
	order := make(chan string, 2)
	wait := func(p llm.Priority, name string) {
		go func() {
			rel, err := g.Acquire(context.Background(), p)
			if err != nil {
				t.Error(err)
				return
			}
			order <- name
			rel(llm.Sample{Ignore: true})
		}()
	}
	// The sweep call waits long enough to move up past every class; then an alert comes in.
	wait(llm.PrioritySweep, "sweep")
	waitUntil(t, func() bool { return slots(t, pool).Waiting == 1 })
	time.Sleep(1500 * time.Millisecond)
	wait(llm.PriorityAlert, "alert")
	waitUntil(t, func() bool { return slots(t, pool).Waiting == 2 })
	hold(llm.Sample{Ignore: true})
	for _, want := range []string{"sweep", "alert"} {
		select {
		case got := <-order:
			if got != want {
				t.Fatalf("ran %q, want %q next", got, want)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("timed out waiting for %q", want)
		}
	}
}
