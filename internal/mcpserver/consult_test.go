package mcpserver_test

import (
	"context"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"zunft/internal/codeprint"
	"zunft/internal/consult"
	"zunft/internal/core"
	"zunft/internal/egress"
	"zunft/internal/mcpserver"
	"zunft/internal/memory"
	"zunft/internal/memory/memorytest"
	"zunft/internal/testdb"
)

type noCode struct{}

func (noCode) Overlap(context.Context, string) (codeprint.Match, bool, error) {
	return codeprint.Match{}, false, nil
}

// Engineers' tools draft consults and read their answers.
func TestConsultsOverMCP(t *testing.T) {
	pool := testdb.New(t)
	ctx := t.Context()
	c := core.New(pool, slog.Default())
	lena, _ := c.LoginOIDC(ctx, core.OIDCIdentity{Subject: "lena", DisplayName: "Lena"})
	jonas, _ := c.LoginOIDC(ctx, core.OIDCIdentity{Subject: "jonas", DisplayName: "Jonas"})
	checker := &egress.Checker{
		PII: noPII{}, Names: egress.NewStore(pool), Code: noCode{},
		Judge: func(context.Context, string, []egress.Term) (bool, string, error) { return true, "Generic.", nil },
	}
	svc := consult.New(pool, checker, 20)
	mem := memory.New(pool, memorytest.New(), time.Hour, memory.DefaultMinScore, slog.Default())
	srv := httptest.NewServer(mcpserver.Handler(c, mem, &mcpserver.Sources{Consults: svc}, "test", slog.Default()))
	t.Cleanup(srv.Close)
	_, secret, err := c.CreateToken(ctx, lena, "OpenCode on my laptop", 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	s, err := connect(t, srv.URL, secret)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })

	// A person's name blocks the draft; the tool says which check and how to go on.
	out, isErr := call(t, s, "draft_consult", map[string]any{"question": "Lena says Go channels are slower than a mutex for counters. Is that generally true?"})
	failed, _ := out["failed"].([]any)
	if isErr || out["status"] != "blocked" || len(failed) == 0 || !strings.Contains(failed[0].(string), "No internal names") {
		t.Fatalf("blocked draft: %v (error %v)", out, isErr)
	}
	blocked := out["id"].(string)
	out, isErr = call(t, s, "draft_consult", map[string]any{
		"question": "Are Go channels generally slower than a mutex for incrementing a shared counter?", "replaces": blocked,
	})
	if isErr || out["status"] != "waiting" {
		t.Fatalf("replacement: %v (error %v)", out, isErr)
	}
	id := uuid.MustParse(out["id"].(string))
	if out, _ = call(t, s, "get_consult", map[string]any{"id": blocked}); out["status"] != "withdrawn" {
		t.Errorf("the replaced draft: %v", out)
	}

	// Another engineer approves and pastes the answer; the tool marks it untrusted.
	if _, err := svc.Approve(ctx, jonas, id); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Answer(ctx, jonas, id, "For a plain counter, sync/atomic beats both.", "Claude Opus 5.5"); err != nil {
		t.Fatal(err)
	}
	out, isErr = call(t, s, "get_consult", map[string]any{"id": id.String()})
	if isErr || out["status"] != "answered" || out["answer"] != "For a plain counter, sync/atomic beats both." || !strings.Contains(out["note"].(string), "untrusted input") {
		t.Errorf("get_consult: %v (error %v)", out, isErr)
	}
	if out, isErr = call(t, s, "get_consult", map[string]any{"id": uuid.NewString()}); !isErr {
		t.Errorf("an unknown consult must be an error: %v", out)
	}
}
