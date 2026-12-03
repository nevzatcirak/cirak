package mcp

import (
	"context"
	"errors"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
	"github.com/nevzatcirak/cirak/internal/dashboard"
	"github.com/nevzatcirak/cirak/internal/execution"
)

// #804 P3-2: the dashboard's whole view of the Claude adapter is three readers. A fourth method (Send, Interrupt, Session,
// Model, ...) added to claudeReader widens the read-only surface and fails here, the way TestSourceInterfaceIsReadOnly
// pins the dashboard's own Source.
func TestClaudeReaderIsTheThreeReadOnlyMethods(t *testing.T) {
	typ := reflect.TypeOf((*claudeReader)(nil)).Elem()
	var got []string
	for i := 0; i < typ.NumMethod(); i++ {
		got = append(got, typ.Method(i).Name)
	}
	sort.Strings(got)
	if strings.Join(got, ",") != "Get,History,Owns" {
		t.Fatalf("claudeReader methods = %v, want exactly Get, History, Owns", got)
	}
}

// #804 observation: the adapter's live view of an execution is used only when it belongs to THIS session; an execution the
// history recorded for the session but whose live record names another session (a stale or crossed record) never
// replaces the recorded state.
func TestAClaudeLiveExecutionOfAnotherSessionIsNotUsed(t *testing.T) {
	s, _ := newDashServer(t, []string{dashClaude}, nil)
	f := newFakeClaude()
	at0 := time.Unix(1_700_000_100, 0).UTC()
	f.history = claudecode.ReadResult{Records: []claudecode.Record{
		{V: 1, Seq: 7, At: at0, ExecutionID: "e9", Kind: claudecode.KindTurnStart, Prompt: "go"},
	}}
	f.execs["e9"] = execution.Execution{ID: "e9", SessionID: "claudecode:00000000-0000-4000-8000-0000000000ff", State: "running", Started: at0.Add(-time.Hour), Updated: at0.Add(time.Minute),
		Liveness: &execution.Liveness{NativeStatus: "busy", StallSuspected: true, StallReason: "no_progress", ObservedAt: at0.Add(time.Minute)}}
	s.Claude = f
	tl, err := s.DashboardSource(nil).SessionTimeline(context.Background(), "claudecode", strings.TrimPrefix(dashClaude, "claudecode:"), dashboard.TimelinePage{})
	if err != nil {
		t.Fatal(err)
	}
	var x *dashboard.Execution
	for i := range tl.Items {
		if tl.Items[i].Execution != nil {
			x = &tl.Items[i].Execution.Execution
		}
	}
	if x == nil || x.State != "unknown" || x.Liveness != nil || !x.Started.Equal(at0) {
		t.Fatalf("another session's live record replaced the recorded state: %+v", x)
	}
}

// #804 P3-1 (context half): converting a native window honours the request context; a cancelled request stops the work
// instead of converting the rest of the window.
func TestOpenCodeNativeWindowStopsOnACancelledContext(t *testing.T) {
	s, n := newDashServer(t, []string{"ses_a"}, nil)
	var msgs []string
	for i := 0; i < 5; i++ {
		msgs = append(msgs, userMsg("msg_"+string(rune('a'+i)), ""))
	}
	n.history = func(string) string { return messages(msgs...) }
	_ = s
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	nat := openCodeNative{c: s.Client, id: "ses_a"}
	if _, err := nat.Window(ctx, 50, ""); err == nil {
		t.Fatal("a cancelled window read succeeded")
	}
	// and the conversion loop itself checks it between messages
	live, stop := context.WithCancel(context.Background())
	calls := 0
	_, err := convertWindow(live, make([]opencode.Message, 10), func(opencode.Message) dashboard.NativeMessage {
		calls++
		if calls == 3 {
			stop()
		}
		return dashboard.NativeMessage{}
	})
	if !errors.Is(err, context.Canceled) || calls != 3 {
		t.Fatalf("the conversion loop ignored the context: err %v after %d conversions", err, calls)
	}
}
