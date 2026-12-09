package mcp

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/lifecycle"
)

// R998-FIX-1 (#1008): the reviews' findings on create_session {harness:"claudecode"} at the MCP layer. A P2-1 (a panic after
// the bootstrap may have started), A P2-2 (f) to (i) (one negative test per control) and A P3-3 (a definite refusal does not
// cost the hourly budget).

// A P2-1: a panic once the bootstrap may have started records an unknown outcome; the same key never starts a second one.
func TestClaudeCreatePanicAfterTheBootstrapStartedIsNeverRetried(t *testing.T) {
	e, f := newClaudeCreateEnv(t, nil)
	f.hook = func(claudecode.CreateParams) { panic("inside the bootstrap") }
	const k = "key-cc-panic-01"
	func() {
		defer func() { _ = recover() }()
		_, _ = e.s.call(context.Background(), "create_session", args{Harness: "claudecode", Root: e.rootA, IdempotencyKey: k})
	}()
	f.hook = nil
	if _, err := e.create(args{Harness: "claudecode", Root: e.rootA, IdempotencyKey: k}); codeOf(err) != "UNKNOWN_OUTCOME" {
		t.Fatalf("the same key after a panic in the bootstrap: %v", err)
	}
	if f.n() != 1 {
		t.Fatalf("the key started %d bootstraps", f.n())
	}
}

// A P2-2 (f): a Claude create counts against create_per_hour, for the OpenCode creates after it and for the next Claude one.
func TestClaudeCreateCountsAgainstTheHourlyCap(t *testing.T) {
	e, f := newClaudeCreateEnv(t, func(c *lifecycle.Config) { c.CreatePerHour = 1 })
	e.mustCreate(args{Harness: "claudecode", Root: e.rootA, IdempotencyKey: "key-cc-hour-001"})
	if _, err := e.create(args{Root: e.rootA, IdempotencyKey: "key-cc-hour-002"}); codeOf(err) != "SESSION_LIMIT" || e.count("POST") != 0 {
		t.Fatalf("an OpenCode create after a Claude one at the cap: %v, %d POSTs", err, e.count("POST"))
	}
	if _, err := e.create(args{Harness: "claudecode", Root: e.rootA, IdempotencyKey: "key-cc-hour-003"}); codeOf(err) != "SESSION_LIMIT" || f.n() != 1 {
		t.Fatalf("a second Claude create at the cap: %v, %d bootstraps", err, f.n())
	}
}

// A P3-3: a definite refusal by the adapter (nothing started) does not cost the hourly budget.
func TestClaudeCreateDefiniteRefusalDoesNotCostTheHourlyBudget(t *testing.T) {
	e, f := newClaudeCreateEnv(t, func(c *lifecycle.Config) { c.CreatePerHour = 1 })
	f.res, f.err = claudecode.CreateResult{}, execution.Fail("FORBIDDEN", "the directory failed the path checks")
	if _, err := e.create(args{Harness: "claudecode", Root: e.rootA, IdempotencyKey: "key-cc-refund-1"}); codeOf(err) != "FORBIDDEN" {
		t.Fatalf("refusal: %v", err)
	}
	f.res, f.err = okCreate(), nil
	if _, err := e.create(args{Harness: "claudecode", Root: e.rootA, IdempotencyKey: "key-cc-refund-2"}); err != nil {
		t.Fatalf("the refusal cost the hourly unit: %v", err)
	}
}

// A P2-2 (g): the identity re-check BEFORE the bootstrap: a directory replaced after the authorization starts nothing.
func TestClaudeCreateDirectoryReplacedBeforeTheBootstrapIsRefused(t *testing.T) {
	e, f := newClaudeCreateEnv(t, func(c *lifecycle.Config) { c.Roots[1].MaxDepth = 1 })
	p := e.mkdirs(e.rootB, "p")
	gitAt(t, p)
	f.listHook = func() {
		f.listHook = nil
		if err := os.Rename(p, p+"-old"); err != nil {
			t.Error(err)
		}
		e.mkdirs(p)
		gitAt(t, p)
	}
	if _, err := e.create(args{Harness: "claudecode", Root: e.rootB, Subdirectory: "p", IdempotencyKey: "key-cc-ident-01"}); codeOf(err) != "FORBIDDEN" || f.n() != 0 {
		t.Fatalf("a directory replaced before the bootstrap: %v, %d bootstraps", err, f.n())
	}
}

// A P2-2 (h): the identity re-check AFTER the bootstrap: a directory replaced while it ran is an unknown outcome, not a
// created session, and is never retried.
func TestClaudeCreateDirectoryReplacedDuringTheBootstrapIsUnknown(t *testing.T) {
	e, f := newClaudeCreateEnv(t, func(c *lifecycle.Config) { c.Roots[1].MaxDepth = 1 })
	q := e.mkdirs(e.rootB, "q")
	gitAt(t, q)
	f.hook = func(claudecode.CreateParams) {
		if err := os.Rename(q, q+"-old"); err != nil {
			t.Error(err)
		}
		e.mkdirs(q)
		gitAt(t, q)
	}
	const k = "key-cc-ident-02"
	if _, err := e.create(args{Harness: "claudecode", Root: e.rootB, Subdirectory: "q", IdempotencyKey: k}); codeOf(err) != "UNKNOWN_OUTCOME" {
		t.Fatalf("a directory replaced during the bootstrap: %v", err)
	}
	f.hook = nil
	if _, err := e.create(args{Harness: "claudecode", Root: e.rootB, Subdirectory: "q", IdempotencyKey: k}); codeOf(err) != "UNKNOWN_OUTCOME" || f.n() != 1 {
		t.Fatalf("replay: %v, %d bootstraps", err, f.n())
	}
}

// A P2-2 (i): max_total_sessions counts the root-admitted Claude sessions under every lifecycle root (not outside them).
func TestClaudeCreateMaxTotalSessions(t *testing.T) {
	e, f := newClaudeCreateEnv(t, func(c *lifecycle.Config) { c.MaxTotalSessions = 2; c.Roots[0].MaxSessions = 10 })
	f.list = []claudecode.Session{{ID: "claudecode:a", Root: e.rootA}, {ID: "claudecode:b", Root: e.rootB}}
	_, err := e.create(args{Harness: "claudecode", Root: e.rootA, IdempotencyKey: "key-cc-total-01"})
	if codeOf(err) != "SESSION_LIMIT" || !strings.Contains(err.Error(), "max_total_sessions") || f.n() != 0 {
		t.Fatalf("total cap: %v, %d bootstraps", err, f.n())
	}
	f.list = []claudecode.Session{{ID: "claudecode:a", Root: e.rootA}, {ID: "claudecode:c", Root: "/elsewhere"}}
	if _, err := e.create(args{Harness: "claudecode", Root: e.rootA, IdempotencyKey: "key-cc-total-02"}); err != nil || f.n() != 1 {
		t.Fatalf("a session outside the roots counted: %v", err)
	}
}
