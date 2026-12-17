package mcp

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/dashboard"
)

// Task #1237: a Claude session started in a terminal that is working shows its real state. The native transcript's modification time is the last activity of every admitted
// Claude session, and an idle session whose transcript changed within the live window and whose newest record is not a finished assistant turn reads `active`.
// waiting_for_input (D70) still wins, a run of this Bridge is `running`, and everything else stays idle.

var activeNow = asked.Add(42 * time.Minute) // nativeRig's clock

func assistantText(at time.Time) claudecode.TailRecord { return rec("assistant", "text", "Done.", at) }

func TestAFreshUnfinishedTranscriptReadsActive(t *testing.T) {
	cases := []struct {
		name string
		last claudecode.TailRecord
	}{
		{"a prompt just given", rec("user", "text", "go on", activeNow.Add(-5*time.Second))},
		{"a tool call in flight", claudecode.TailRecord{Role: "assistant", Kind: "tool_use", Tool: "Bash", ToolUseID: "t1", At: activeNow.Add(-5 * time.Second)}},
		{"a tool result the model has not answered", claudecode.TailRecord{Role: "tool", Kind: "tool_result", ToolUseID: "t1", At: activeNow.Add(-5 * time.Second)}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			n, _, id, call := nativeRig(t)
			n.tail = tailOf(rec("user", "text", "start", activeNow.Add(-time.Hour)), c.last)
			n.tail.MTime = activeNow.Add(-5 * time.Second)
			if v := call("get_session", map[string]any{"session_id": id}); v["state"] != "active" || v["waiting_input"] != nil {
				t.Fatalf("get_session: %v", v)
			}
			if n.spawned != 0 {
				t.Error("a read started a child")
			}
		})
	}
}

// the listings carry the state too (the discovery env lists the Claude session, as D70's listing test does)
func TestTheListingsCarryActive(t *testing.T) {
	e := newDiscoveryEnv(t, false)
	f, id := enableRootClaude(t, e.s)
	m := activeNow.Add(-5 * time.Second)
	adm := &claudecode.Admitted{ID: id, UUID: rootClaudeUUID, Dir: f.admit[id].Root, Transcript: "/home/x/.claude/projects/p/" + rootClaudeUUID + ".jsonl", MTime: m}
	f.list = []claudecode.Session{{ID: id, Root: f.admit[id].Root, Admitted: adm}}
	n := &nativeRoot{fakeRootClaude: f}
	n.tail = claudecode.Tail{Records: []claudecode.TailRecord{rec("user", "text", "go", m)}, MTime: m}
	e.s.Claude = n
	e.s.nativeNow = func() time.Time { return activeNow }
	for _, tool := range []string{"find_sessions", "list_sessions"} {
		if got := stateOfListed(t, structured(t, invoke(t, e.client, tool, map[string]any{}, false)), id); got != "active" {
			t.Errorf("%s: state %q", tool, got)
		}
	}
	if got := n.callCount(); got != 1 {
		t.Errorf("%d transcript reads for three listings, want 1", got)
	}
}

func stateOfListed(t *testing.T, listing map[string]any, id string) string {
	t.Helper()
	for _, r := range listing["sessions"].([]any) {
		if row := r.(map[string]any); row["session_id"] == id {
			s, _ := row["state"].(string)
			return s
		}
	}
	t.Fatalf("session %s is not listed", id)
	return ""
}

func TestEverythingElseStaysIdle(t *testing.T) {
	fresh := activeNow.Add(-5 * time.Second)
	cases := []struct {
		name  string
		tail  func() claudecode.Tail
		err   error
		state string
	}{
		{"a finished assistant turn, fresh", func() claudecode.Tail {
			return claudecode.Tail{Records: []claudecode.TailRecord{rec("user", "text", "go", fresh.Add(-time.Minute)), assistantText(fresh)}, MTime: fresh}
		}, nil, "idle"},
		{"an unfinished turn, transcript older than the window", func() claudecode.Tail {
			return claudecode.Tail{Records: []claudecode.TailRecord{rec("user", "text", "go", activeNow.Add(-10*time.Minute))}, MTime: activeNow.Add(-10 * time.Minute)}
		}, nil, "idle"},
		{"exactly at the window", func() claudecode.Tail {
			return claudecode.Tail{Records: []claudecode.TailRecord{rec("user", "text", "go", activeNow.Add(-120*time.Second))}, MTime: activeNow.Add(-120 * time.Second)}
		}, nil, "idle"},
		{"a modification time in the far future", func() claudecode.Tail {
			return claudecode.Tail{Records: []claudecode.TailRecord{rec("user", "text", "go", fresh)}, MTime: activeNow.Add(24 * time.Hour)}
		}, nil, "idle"},
		{"no modification time", func() claudecode.Tail {
			return claudecode.Tail{Records: []claudecode.TailRecord{rec("user", "text", "go", fresh)}}
		}, nil, "idle"},
		{"no records", func() claudecode.Tail { return claudecode.Tail{MTime: fresh} }, nil, "idle"},
		{"an unreadable transcript", func() claudecode.Tail {
			return claudecode.Tail{Records: []claudecode.TailRecord{rec("user", "text", "go", fresh)}, MTime: fresh}
		}, claudecode.ErrTailRefused, "idle"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			n, _, id, call := nativeRig(t)
			n.tail, n.err = c.tail(), c.err
			if v := call("get_session", map[string]any{"session_id": id}); v["state"] != c.state {
				t.Fatalf("state %v, want %s", v["state"], c.state)
			}
		})
	}
}

func TestJustInsideTheWindowIsActive(t *testing.T) {
	n, _, id, call := nativeRig(t)
	m := activeNow.Add(-119 * time.Second)
	n.tail = claudecode.Tail{Records: []claudecode.TailRecord{rec("user", "text", "go", m)}, MTime: m}
	if v := call("get_session", map[string]any{"session_id": id}); v["state"] != "active" {
		t.Fatalf("state %v", v["state"])
	}
}

func TestWaitingForInputAndARunStillWin(t *testing.T) {
	n, _, id, call := nativeRig(t)
	fresh := activeNow.Add(-5 * time.Second)
	n.tail = claudecode.Tail{Records: []claudecode.TailRecord{rec("user", "text", "go", fresh)}, MTime: fresh}
	n.tail.Waiting = &claudecode.Waiting{Question: "Which?", ToolUseID: "q1", At: fresh}
	if v := call("get_session", map[string]any{"session_id": id}); v["state"] != "waiting_for_input" {
		t.Fatalf("a fresh transcript with an open question: %v", v["state"])
	}
	n.tail.Waiting = nil
	n.state = "running"
	before := n.callCount()
	if v := call("get_session", map[string]any{"session_id": id}); v["state"] != "running" {
		t.Fatalf("a Bridge run: %v", v["state"])
	}
	if n.callCount() != before {
		t.Error("the transcript of a session the Bridge is running was read")
	}
}

func TestTheLiveWindowIsConfigurable(t *testing.T) {
	n, s, id, call := nativeRig(t)
	m := activeNow.Add(-45 * time.Second)
	n.tail = claudecode.Tail{Records: []claudecode.TailRecord{rec("user", "text", "go", m)}, MTime: m}
	s.ClaudeActiveWindow = 30 * time.Second
	if v := call("get_session", map[string]any{"session_id": id}); v["state"] != "idle" {
		t.Fatalf("45 s old with a 30 s window: %v", v["state"])
	}
	s.ClaudeActiveWindow = 60 * time.Second
	s.nativeMu.Lock()
	s.nativeCache = nil
	s.nativeMu.Unlock()
	if v := call("get_session", map[string]any{"session_id": id}); v["state"] != "active" {
		t.Fatalf("45 s old with a 60 s window: %v", v["state"])
	}
}

func TestTheStateFilterNamesActive(t *testing.T) {
	var ok bool
	for _, w := range stateFilterEnum() {
		ok = ok || w == any("active")
	}
	if !ok {
		t.Fatalf("the state filter lacks active: %v", stateFilterEnum())
	}
}

// ---- the console ----

func dashActiveEnv(t *testing.T, mtime time.Time, recs ...claudecode.TailRecord) (*nativeRoot, dashboard.Source) {
	t.Helper()
	e := newDiscoveryEnv(t, false)
	f, id := enableRootClaude(t, e.s)
	adm := &claudecode.Admitted{ID: id, UUID: rootClaudeUUID, Dir: f.admit[id].Root, Transcript: "/home/x/.claude/projects/p/" + rootClaudeUUID + ".jsonl", MTime: mtime}
	f.list = []claudecode.Session{{ID: id, Root: f.admit[id].Root, Admitted: adm}}
	n := &nativeRoot{fakeRootClaude: f}
	n.tail = claudecode.Tail{Records: recs, MTime: mtime}
	e.s.Claude = n
	src := e.s.DashboardSource(nil)
	src.(*dashSource).cl.nativeNow = func() time.Time { return activeNow }
	return n, src
}

func TestTheConsoleShowsAnActiveSessionWithItsLastActivity(t *testing.T) {
	m := activeNow.Add(-8 * time.Second)
	n, src := dashActiveEnv(t, m, rec("user", "text", "go", m))
	row := claudeRowOf(t, src)
	if row.State != "active" || !row.LastActivity.Equal(m) {
		t.Fatalf("list row: state %q last %v, want active at %v", row.State, row.LastActivity, m)
	}
	det, err := src.SessionDetail(context.Background(), "claudecode", row.ID)
	if err != nil || det.State != "active" || !det.LastActivity.Equal(m) {
		t.Fatalf("detail: %v %q %v", err, det.State, det.LastActivity)
	}
	if n.spawned != 0 {
		t.Error("the console started a child")
	}
}

func TestAnIdleConsoleRowStillShowsTheTranscriptsLastActivity(t *testing.T) {
	m := activeNow.Add(-3 * time.Hour)
	_, src := dashActiveEnv(t, m, assistantText(m))
	row := claudeRowOf(t, src)
	if row.State != "idle" || !row.LastActivity.Equal(m) {
		t.Fatalf("row: state %q last %v, want idle at %v", row.State, row.LastActivity, m)
	}
}

// The transcript changed after the listing was taken: the row shows the later time the native read saw, not the stale listing value.
func TestTheNativeReadsModificationTimeWinsOverAStaleListing(t *testing.T) {
	listed := activeNow.Add(-30 * time.Minute)
	fresh := activeNow.Add(-4 * time.Second)
	_, src := dashActiveEnv(t, listed, rec("user", "text", "go", fresh))
	n := src.(*dashSource).cl.Claude.(*nativeRoot)
	n.tail.MTime = fresh
	row := claudeRowOf(t, src)
	if !row.LastActivity.Equal(fresh) || row.State != "active" {
		t.Fatalf("row: state %q last %v, want active at %v", row.State, row.LastActivity, fresh)
	}
}

func TestTheConsoleDoesNotMakeAFinishedOrStaleSessionActive(t *testing.T) {
	m := activeNow.Add(-5 * time.Second)
	_, src := dashActiveEnv(t, m, assistantText(m))
	if row := claudeRowOf(t, src); row.State != "idle" {
		t.Errorf("finished turn: %q", row.State)
	}
	old := activeNow.Add(-time.Hour)
	_, src = dashActiveEnv(t, old, rec("user", "text", "go", old))
	if row := claudeRowOf(t, src); row.State != "idle" {
		t.Errorf("stale transcript: %q", row.State)
	}
	if !strings.Contains(string(mustJSON(t, stateFilterEnum())), "active") {
		t.Error("the filter enum lacks active")
	}
}
