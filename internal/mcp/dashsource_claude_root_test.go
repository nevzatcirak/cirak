package mcp

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/dashboard"
)

// DASH-CLAUDE-LIST: the dashboard lists the Claude sessions the MCP list_sessions would admit by root (ADR-021 A1), on each
// refresh, not the set that existed when the Bridge started. The admission is the one the MCP tools use: a session outside
// every root, or one the resolution refuses, never appears; the explicit acl.sessions path is unchanged.

// countingRootClaude counts the root listings, so the cache bound can be asserted.
type countingRootClaude struct {
	*fakeRootClaude
	mu    sync.Mutex
	lists int
}

func (c *countingRootClaude) ListByRoot(ctx context.Context) ([]claudecode.Session, error) {
	c.mu.Lock()
	c.lists++
	c.mu.Unlock()
	return c.fakeRootClaude.ListByRoot(ctx)
}

func (c *countingRootClaude) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lists
}

const (
	dashRootClaudeA = "claudecode:44444444-4444-4444-8444-444444444444"
	dashRootClaudeB = "claudecode:66666666-6666-4666-8666-666666666666"
)

// dashClaudeEnv builds a root-admission Claude fake with an EMPTY list and the dashboard source over it.
func dashClaudeEnv(t *testing.T) (*discoveryEnv, *countingRootClaude, dashboard.Source) {
	t.Helper()
	e := newDiscoveryEnv(t, false)
	base := newFakeClaude()
	base.sess = nil
	f := &countingRootClaude{fakeRootClaude: &fakeRootClaude{fakeClaude: base, admit: map[string]claudecode.Session{}}}
	e.s.Claude = f
	e.s.Policy.EnableClaudeRootAdmission()
	return e, f, e.s.DashboardSource(nil)
}

// dashClock replaces the source's clock with a manual one and returns the function that advances it.
func dashClock(src dashboard.Source) func(time.Duration) {
	d := src.(*dashSource)
	now := time.Unix(1_700_000_000, 0)
	d.now = func() time.Time { return now }
	return func(by time.Duration) { now = now.Add(by) }
}

func claudeRowIDs(rows []dashboard.Session) []string {
	var ids []string
	for _, r := range rows {
		if r.Harness == "claudecode" {
			ids = append(ids, r.ID)
		}
	}
	return ids
}

func mustDir(t *testing.T, root, name string) string {
	t.Helper()
	d := filepath.Join(root, name)
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestDashboardListsAClaudeSessionAdmittedByRootAfterTheSourceWasBuilt(t *testing.T) {
	e, f, src := dashClaudeEnv(t)
	advance := dashClock(src)
	ctx := context.Background()
	rows, err := src.Sessions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if ids := claudeRowIDs(rows); len(ids) != 0 {
		t.Fatalf("nothing is admitted yet, got %v", ids)
	}
	// a session is created and admitted AFTER the source was built (the live case: claudecode:ee47ece4...)
	dir := mustDir(t, e.root, "claudeproj")
	f.list = []claudecode.Session{{ID: dashRootClaudeA, Root: dir}}
	advance(claudeRootTTL + time.Millisecond) // the next refresh, past the cache bound
	rows, err = src.Sessions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ids := claudeRowIDs(rows)
	if strings.Join(ids, ",") != strings.TrimPrefix(dashRootClaudeA, "claudecode:") {
		t.Fatalf("claude rows = %v, want the session admitted after the source was built", ids)
	}
	// the OpenCode part is intact
	var oc int
	for _, r := range rows {
		if r.Harness == "opencode" {
			oc++
		}
	}
	if oc != 1 {
		t.Fatalf("opencode rows = %d, want 1", oc)
	}
}

func TestDashboardNeverListsAClaudeSessionOutsideTheRootsOrRefusedByAdmission(t *testing.T) {
	e, f, src := dashClaudeEnv(t)
	out := filepath.Join(os.TempDir(), "dash-claude-outside")
	_ = os.MkdirAll(out, 0o755)
	t.Cleanup(func() { _ = os.RemoveAll(out) })
	inside := mustDir(t, e.root, "claudeproj")
	f.list = []claudecode.Session{
		{ID: dashRootClaudeA, Root: inside}, // admitted
		{ID: dashRootClaudeB, Root: out},    // resolved directory outside every root
		{ID: "claudecode:not-a-uuid", Root: inside},
	}
	rows, err := src.Sessions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if ids := claudeRowIDs(rows); strings.Join(ids, ",") != strings.TrimPrefix(dashRootClaudeA, "claudecode:") {
		t.Fatalf("claude rows = %v, want only the in-root, well-formed session", ids)
	}
}

func TestDashboardClaudeRowsEqualWhatListSessionsAdmits(t *testing.T) {
	e, f, src := dashClaudeEnv(t)
	out := filepath.Join(os.TempDir(), "dash-claude-outside-eq")
	_ = os.MkdirAll(out, 0o755)
	t.Cleanup(func() { _ = os.RemoveAll(out) })
	f.list = []claudecode.Session{{ID: dashRootClaudeA, Root: mustDir(t, e.root, "a")}, {ID: dashRootClaudeB, Root: out}}
	want := map[string]bool{}
	for _, v := range e.s.claudeViews(context.Background()) {
		want[strings.TrimPrefix(v.SessionID, "claudecode:")] = true
	}
	rows, err := src.Sessions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := claudeRowIDs(rows)
	if len(got) != len(want) {
		t.Fatalf("dashboard %v, list_sessions admits %v", got, want)
	}
	for _, id := range got {
		if !want[id] {
			t.Fatalf("dashboard lists %s that list_sessions would not admit", id)
		}
	}
}

func TestDashboardDetailAndTimelineServeARootAdmittedClaudeSessionOnly(t *testing.T) {
	e, f, src := dashClaudeEnv(t)
	f.list = []claudecode.Session{{ID: dashRootClaudeA, Root: mustDir(t, e.root, "a")}}
	ctx := context.Background()
	if _, err := src.Sessions(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := src.SessionDetail(ctx, "claudecode", strings.TrimPrefix(dashRootClaudeA, "claudecode:")); err != nil {
		t.Fatalf("detail of a root-admitted session: %v", err)
	}
	other := strings.TrimPrefix(dashRootClaudeB, "claudecode:")
	if _, err := src.SessionDetail(ctx, "claudecode", other); err != dashboard.ErrNotFound {
		t.Fatalf("detail of an unlisted session = %v, want ErrNotFound", err)
	}
	if _, err := src.SessionTimeline(ctx, "claudecode", other, dashboard.TimelinePage{}); err != dashboard.ErrNotFound {
		t.Fatalf("timeline of an unlisted session = %v, want ErrNotFound", err)
	}
}

func TestDashboardClaudeDiscoveryFailureIsPartialAndSaysWhy(t *testing.T) {
	e, f, src := dashClaudeEnv(t)
	f.list = []claudecode.Session{{ID: dashRootClaudeA, Root: mustDir(t, e.root, "a")}}
	f.listErr = claudecode.ErrBudget
	ctx := context.Background()
	rows, err := src.Sessions(ctx)
	if err != nil {
		t.Fatalf("a failing Claude discovery must not fail the OpenCode list: %v", err)
	}
	if len(claudeRowIDs(rows)) != 0 {
		t.Fatalf("a failed discovery lists nothing (never a partial set): %v", claudeRowIDs(rows))
	}
	var oc int
	for _, r := range rows {
		if r.Harness == "opencode" {
			oc++
		}
	}
	if oc != 1 {
		t.Fatalf("the OpenCode list must survive, got %d rows", oc)
	}
	h, err := src.Health(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var state string
	for _, r := range h.Reach {
		if r.Harness == "claudecode" {
			state = r.State
		}
	}
	if state != "unavailable (budget)" {
		t.Fatalf("claudecode reachability = %q, want a bounded reason", state)
	}
}

func TestDashboardReusesOneClaudeDiscoveryWithinTheCacheBound(t *testing.T) {
	e, f, src := dashClaudeEnv(t)
	advance := dashClock(src)
	f.list = []claudecode.Session{{ID: dashRootClaudeA, Root: mustDir(t, e.root, "a")}}
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if _, err := src.Sessions(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := src.SessionDetail(ctx, "claudecode", strings.TrimPrefix(dashRootClaudeA, "claudecode:")); err != nil {
		t.Fatal(err)
	}
	if n := f.count(); n != 1 {
		t.Fatalf("%d root discoveries inside the cache bound, want 1", n)
	}
	advance(claudeRootTTL + time.Millisecond)
	if _, err := src.Sessions(ctx); err != nil {
		t.Fatal(err)
	}
	if n := f.count(); n != 2 {
		t.Fatalf("%d root discoveries after the bound, want 2", n)
	}
}

func TestDashboardKeepsAFailedClaudeDiscoveryForTheBoundThenRetries(t *testing.T) {
	e, f, src := dashClaudeEnv(t)
	advance := dashClock(src)
	f.list = []claudecode.Session{{ID: dashRootClaudeA, Root: mustDir(t, e.root, "a")}}
	f.listErr = claudecode.ErrBudget
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if _, err := src.Sessions(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if n := f.count(); n != 1 {
		t.Fatalf("a failing discovery ran %d times inside the bound, want 1 (no hammering)", n)
	}
	f.listErr = nil
	advance(claudeRootTTL + time.Millisecond)
	rows, err := src.Sessions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if ids := claudeRowIDs(rows); len(ids) != 1 {
		t.Fatalf("after the bound the discovery must retry and list, got %v", ids)
	}
}

func TestDashboardExplicitClaudeACLPathIsUnchanged(t *testing.T) {
	e := newDiscoveryEnv(t, true)
	enableClaude(t, e.s)
	src := e.s.DashboardSource(nil)
	rows, err := src.Sessions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if ids := claudeRowIDs(rows); len(ids) != 1 || "claudecode:"+ids[0] != claudeGlobal {
		t.Fatalf("the explicit ACL row = %v, want %s", ids, claudeGlobal)
	}
}

// Without the Policy's root rule (the two-user mode, or single-user mode not enabled) a listing the adapter could produce is not
// used: neither list_sessions nor the dashboard shows it.
func TestClaudeRootListingIsOffWithoutThePolicyRule(t *testing.T) {
	e := newDiscoveryEnv(t, false)
	base := newFakeClaude()
	base.sess = nil
	f := &countingRootClaude{fakeRootClaude: &fakeRootClaude{fakeClaude: base, admit: map[string]claudecode.Session{}}}
	f.list = []claudecode.Session{{ID: dashRootClaudeA, Root: mustDir(t, e.root, "a")}}
	e.s.Claude = f // the Policy keeps root admission OFF
	if v := e.s.claudeViews(context.Background()); len(v) != 0 {
		t.Fatalf("list_sessions side lists %d Claude sessions without the root rule", len(v))
	}
	rows, err := e.s.DashboardSource(nil).Sessions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if ids := claudeRowIDs(rows); len(ids) != 0 {
		t.Fatalf("the dashboard lists %v without the root rule", ids)
	}
	if f.count() != 0 {
		t.Fatalf("the adapter was asked to list %d times without the root rule", f.count())
	}
}
