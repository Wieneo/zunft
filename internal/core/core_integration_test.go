package core_test

import (
	"log/slog"
	"strings"
	"testing"
	"time"

	"zunft/internal/core"
	"zunft/internal/testdb"
)

func TestLoginAndAudit(t *testing.T) {
	pool := testdb.New(t)
	ctx := t.Context()
	c := core.New(pool, slog.Default())

	u, err := c.LoginOIDC(ctx, core.OIDCIdentity{Subject: "sub-1", Email: "lena@example.com", DisplayName: "Lena Hoffmann", Groups: []string{"platform-team"}})
	if err != nil {
		t.Fatal(err)
	}
	again, err := c.LoginOIDC(ctx, core.OIDCIdentity{Subject: "sub-1", Email: "lena@example.com", DisplayName: "Lena H."})
	if err != nil {
		t.Fatal(err)
	}
	if again.ID != u.ID || again.DisplayName != "Lena H." || len(again.Groups) != 0 {
		t.Errorf("second login should update the same user, got %+v", again)
	}

	for i := range 3 {
		if err := c.Audit(ctx, core.SystemActor(), "test.event", "item", map[string]any{"n": i}); err != nil {
			t.Fatal(err)
		}
	}
	first, err := c.ListAudit(ctx, 2, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Entries) != 2 || first.Next == nil || first.Entries[0].Action != "test.event" {
		t.Fatalf("first page = %+v", first)
	}
	rest, err := c.ListAudit(ctx, 10, *first.Next)
	if err != nil {
		t.Fatal(err)
	}
	// 2 logins + 3 events = 5 entries in total.
	if len(rest.Entries) != 3 || rest.Next != nil {
		t.Fatalf("second page = %+v", rest)
	}
	if rest.Entries[2].Action != "user.login" || rest.Entries[2].ActorName != "Lena Hoffmann" {
		t.Errorf("oldest entry should be the first login, got %+v", rest.Entries[2])
	}
}

func TestAuditLogIsAppendOnly(t *testing.T) {
	pool := testdb.New(t)
	ctx := t.Context()
	c := core.New(pool, slog.Default())
	if err := c.Audit(ctx, core.SystemActor(), "test.event", "", nil); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		"UPDATE audit_log SET action = 'changed'",
		"DELETE FROM audit_log",
		"TRUNCATE audit_log",
	} {
		_, err := pool.Exec(ctx, stmt)
		if err == nil || !strings.Contains(err.Error(), "append-only") {
			t.Errorf("%s: want an append-only error, got %v", stmt, err)
		}
	}
}

func TestWorkerStatus(t *testing.T) {
	pool := testdb.New(t)
	ctx := t.Context()
	c := core.New(pool, slog.Default())

	st, err := c.WorkerStatus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if st.Alive || st.LastSeen != nil {
		t.Errorf("no heartbeat yet, got %+v", st)
	}
	if err := c.Heartbeat(ctx, "w1", "test", time.Now()); err != nil {
		t.Fatal(err)
	}
	st, err = c.WorkerStatus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Alive || st.WorkerID != "w1" {
		t.Errorf("after a heartbeat the worker should be alive, got %+v", st)
	}
}
