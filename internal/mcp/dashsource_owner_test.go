package mcp

import (
	"context"
	"errors"
	"sort"
	"testing"

	"github.com/nevzatcirak/cirak/internal/access"
	"github.com/nevzatcirak/cirak/internal/dashboard"
)

// ADR-044 P1: the console's lists and by-id reads filter by the owner of the record. Two people who are not the administrator (bob, carol) each see only their own sessions; "not
// yours" is answered exactly as "does not exist" (the same error, and no native request is made for it); the administrator sees the state of every session but not its conversation
// (see: conversation is `logged` for them, and nothing writes that line yet); a context with no person sees nothing once owners are set.
func TestDashboardSourceFiltersEveryListAndReadByTheOwnerOfTheRecord(t *testing.T) {
	s, n := newDashServer(t, []string{"ses_a", "ses_b"}, nil)
	own := map[string]string{"opencode:ses_a": "bob", "opencode:ses_b": "carol"}
	s.Owners = func(k access.Kind, id string) string {
		if k != access.KindSession {
			t.Errorf("asked about a %s", k)
		}
		return own[id]
	}
	src := s.DashboardSource(nil)
	as := func(p string) context.Context { return access.WithPerson(context.Background(), p) }
	ids := func(ctx context.Context) []string {
		rows, err := src.Sessions(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, r := range rows {
			out = append(out, r.Harness+":"+r.ID)
		}
		sort.Strings(out)
		return out
	}
	eq := func(a, b []string) bool {
		if len(a) != len(b) {
			return false
		}
		for i := range a {
			if a[i] != b[i] {
				return false
			}
		}
		return true
	}
	if got := ids(as("bob")); !eq(got, []string{"opencode:ses_a"}) {
		t.Errorf("bob sees %v", got)
	}
	if got := ids(as("carol")); !eq(got, []string{"opencode:ses_b"}) {
		t.Errorf("carol sees %v", got)
	}
	if got := ids(as("default")); len(got) != 2 { // the administrator reads the state of all (ADR-044 section 2: see: state)
		t.Errorf("the administrator sees %v", got)
	}
	if got := ids(context.Background()); len(got) != 0 { // no person: nothing (closed by default)
		t.Errorf("a request with no person sees %v", got)
	}
	// by id: not yours is the miss of a session that is not there, and it asks the native side nothing
	before := len(n.log())
	for _, who := range []string{"bob", "default", ""} {
		ctx := context.Background()
		if who != "" {
			ctx = as(who)
		}
		miss := func(call func(id string) error) {
			t.Helper()
			want := call("ses_nowhere") // not in the ACL at all
			if !errors.Is(want, dashboard.ErrNotFound) {
				t.Fatalf("%q: an unknown session is %v", who, want)
			}
			if got := call("ses_b"); got == nil || got.Error() != want.Error() || !errors.Is(got, dashboard.ErrNotFound) {
				t.Errorf("%q: carol's session answers %v, an unknown one %v", who, got, want)
			}
		}
		miss(func(id string) error { _, err := src.SessionDetail(ctx, "opencode", id); return err })
		miss(func(id string) error { _, err := src.SessionTurns(ctx, "opencode", id); return err })
		miss(func(id string) error { _, err := src.TurnDiff(ctx, "opencode", id, "msg_a"); return err })
		miss(func(id string) error { _, err := src.WorkingTreeDiff(ctx, "opencode", id); return err })
	}
	if got := n.log()[before:]; len(got) != 0 {
		t.Errorf("a session that is not the person's made native requests: %v", got)
	}
	// carol's own detail still works
	if _, err := src.SessionDetail(as("carol"), "opencode", "ses_b"); err != nil {
		t.Errorf("carol's own session: %v", err)
	}
}

// The same for a Claude Code session: its row, its detail, its transcript and its holder word are the owner's, and another person's request gets the miss of a session that is not there.
func TestDashboardSourceKeepsAClaudeSessionFromEveryoneButItsOwner(t *testing.T) {
	s, _ := newDashServer(t, []string{claudeGlobal}, nil)
	s.Claude = newFakeClaude()
	s.Owners = func(k access.Kind, id string) string {
		if id == "claudecode:"+claudeUUID {
			return "bob"
		}
		return ""
	}
	src := s.DashboardSource(nil)
	as := func(p string) context.Context { return access.WithPerson(context.Background(), p) }
	claudeRows := func(ctx context.Context) int {
		rows, err := src.Sessions(ctx)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, r := range rows {
			if r.Harness == "claudecode" {
				n++
			}
		}
		return n
	}
	if claudeRows(as("bob")) != 1 || claudeRows(as("carol")) != 0 || claudeRows(context.Background()) != 0 {
		t.Errorf("rows: bob %d carol %d nobody %d", claudeRows(as("bob")), claudeRows(as("carol")), claudeRows(context.Background()))
	}
	if _, err := src.SessionDetail(as("bob"), "claudecode", claudeUUID); err != nil {
		t.Errorf("bob's own: %v", err)
	}
	for _, who := range []context.Context{as("carol"), as("default"), context.Background()} {
		if _, err := src.SessionDetail(who, "claudecode", claudeUUID); !errors.Is(err, dashboard.ErrNotFound) {
			t.Errorf("detail: %v", err)
		}
		if _, err := src.SessionTurns(who, "claudecode", claudeUUID); !errors.Is(err, dashboard.ErrNotFound) {
			t.Errorf("turns: %v", err)
		}
		if _, err := src.WorkingTreeDiff(who, "claudecode", claudeUUID); !errors.Is(err, dashboard.ErrNotFound) {
			t.Errorf("working tree: %v", err)
		}
		if _, err := src.TurnDiff(who, "claudecode", claudeUUID, "msg_a"); !errors.Is(err, dashboard.ErrNotFound) {
			t.Errorf("turn diff: %v", err)
		}
	}
}

// The holder word of a Claude session is cached for a few seconds: the cache is behind the owner's gate, so another person never reads the word the owner's read left in it.
func TestTheHolderWordOfASessionIsNeverReadFromTheCacheByAnotherPerson(t *testing.T) {
	d, hc, _ := holderRig(t, "found")
	hc.pids = []int{4242}
	d.srv.Owners = func(k access.Kind, id string) string {
		if id == "claudecode:"+claudeUUID {
			return "bob"
		}
		return ""
	}
	as := func(p string) context.Context { return access.WithPerson(context.Background(), p) }
	if w, p := d.ClaudeHolder(as("bob"), "claudecode", claudeUUID); w != "found" || len(p) != 1 {
		t.Fatalf("the owner reads %q %v", w, p)
	}
	for _, who := range []context.Context{as("carol"), context.Background()} {
		if w, p := d.ClaudeHolder(who, "claudecode", claudeUUID); w != "unknown" || p != nil {
			t.Errorf("another person reads %q %v from the cache", w, p)
		}
	}
	if w, _ := d.ClaudeHolder(as("default"), "claudecode", claudeUUID); w != "found" { // the administrator reads the state of every session (see: state)
		t.Errorf("the administrator reads %q", w)
	}
}
