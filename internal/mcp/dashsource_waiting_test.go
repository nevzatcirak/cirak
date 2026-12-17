package mcp

import (
	"context"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/dashboard"
)

// D70 at the console: the dashboard's Claude rows (the list and the detail) show a session that waits for an answer as waiting_for_input with its question and time, from the same
// bounded native read as the MCP tools, and nothing else about the session changes.

func dashWaitingEnv(t *testing.T) (*nativeRoot, dashboard.Source, string) {
	t.Helper()
	e := newDiscoveryEnv(t, false)
	f, id := enableRootClaude(t, e.s)
	adm := &claudecode.Admitted{ID: id, UUID: rootClaudeUUID, Dir: f.admit[id].Root, Transcript: "/home/x/.claude/projects/p/" + rootClaudeUUID + ".jsonl", MTime: asked}
	f.list = []claudecode.Session{{ID: id, Root: f.admit[id].Root, Admitted: adm}}
	n := &nativeRoot{fakeRootClaude: f}
	n.tail = tailOf()
	n.tail.Waiting = &claudecode.Waiting{Question: "Which database?", ToolUseID: "toolu_q1", At: asked}
	e.s.Claude = n
	return n, e.s.DashboardSource(nil), id
}

func claudeRowOf(t *testing.T, src dashboard.Source) dashboard.Session {
	t.Helper()
	rows, err := src.Sessions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.Harness == "claudecode" {
			return r
		}
	}
	t.Fatal("no Claude row")
	return dashboard.Session{}
}

func TestTheDashboardListAndDetailShowAWaitingClaudeSession(t *testing.T) {
	n, src, _ := dashWaitingEnv(t)
	row := claudeRowOf(t, src)
	if row.State != "waiting_for_input" || row.WaitingQuestion != "Which database?" || !row.WaitingSince.Equal(asked) {
		t.Fatalf("list row: %+v", row)
	}
	det, err := src.SessionDetail(context.Background(), "claudecode", row.ID)
	if err != nil || det.State != "waiting_for_input" || det.WaitingQuestion != "Which database?" {
		t.Fatalf("detail: %v %+v", err, det.Session)
	}
	if n.spawned != 0 {
		t.Error("the console started a child")
	}
}

func TestTheDashboardLeavesEveryOtherStateAlone(t *testing.T) {
	n, src, _ := dashWaitingEnv(t)
	now := asked.Add(time.Minute)
	src.(*dashSource).cl.nativeNow = func() time.Time { return now }
	next := func() { now = now.Add(time.Minute) } // past the cache window: the next row is read afresh
	n.state = "running"
	if row := claudeRowOf(t, src); row.State != "running" || row.WaitingQuestion != "" {
		t.Errorf("running: %+v", row)
	}
	if n.callCount() != 0 {
		t.Error("the transcript of a session the Bridge is running was read")
	}
	next()
	n.state = "idle"
	n.tail.Waiting = nil
	if row := claudeRowOf(t, src); row.State == "waiting_for_input" || row.WaitingQuestion != "" {
		t.Errorf("answered: %+v", row)
	}
	next()
	n.err = claudecode.ErrTailRefused
	n.tail.Waiting = &claudecode.Waiting{Question: "q?", ToolUseID: "t", At: asked}
	if row := claudeRowOf(t, src); row.State == "waiting_for_input" || row.WaitingQuestion != "" {
		t.Errorf("a refused read still showed a question: %+v", row)
	}
}

func TestOneTranscriptIsReadOncePerWindowForTheListAndTheDetail(t *testing.T) {
	n, src, _ := dashWaitingEnv(t)
	d := src.(*dashSource)
	now := asked.Add(time.Minute)
	d.cl.nativeNow = func() time.Time { return now }
	claudeRowOf(t, src)
	claudeRowOf(t, src)
	if _, err := src.SessionDetail(context.Background(), "claudecode", rootClaudeUUID); err != nil {
		t.Fatal(err)
	}
	if got := n.callCount(); got != 1 {
		t.Fatalf("%d reads for a list, a list and a detail inside the window, want 1", got)
	}
}
