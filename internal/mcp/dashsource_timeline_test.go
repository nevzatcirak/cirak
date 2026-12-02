package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/dashboard"
	"github.com/nevzatcirak/cirak/internal/execution"
)

// ADR-031 S3: the production source feeds the timeline merge with ONE admitted session's ring entries, native messages
// and executions; an unlisted session is ErrNotFound before any native call.

func TestSessionTimelineUnlistedSessionIsNotFoundBeforeAnyNativeCall(t *testing.T) {
	s, n := newDashServer(t, []string{"ses_a", dashClaude}, nil)
	src := s.DashboardSource(nil)
	ctx := context.Background()
	for _, tc := range []struct{ harness, id string }{
		{"opencode", "ses_b"}, {"opencode", "ses_out"}, {"opencode", "../x"}, {"opencode", ""}, {"claudecode", "00000000-0000-4000-8000-000000000002"}, {"other", "ses_a"},
	} {
		if _, err := src.SessionTimeline(ctx, tc.harness, tc.id, dashboard.TimelinePage{}); !errors.Is(err, dashboard.ErrNotFound) {
			t.Errorf("%s:%s = %v, want ErrNotFound", tc.harness, tc.id, err)
		}
	}
	for _, r := range n.log() {
		if strings.Contains(r, "/message") || strings.Contains(r, "/vcs/diff") {
			t.Fatalf("a native timeline read for an unlisted session: %v", n.log())
		}
	}
}

func TestSessionTimelineMergesTheRingTheNativeMessagesAndTheWorkingTree(t *testing.T) {
	s, n := newDashServer(t, []string{"ses_a", "ses_b"}, nil)
	raw, err := os.ReadFile("../adapters/opencode/testdata/messages_parts_1_19_4.json")
	if err != nil {
		t.Fatal(err)
	}
	n.history = func(string) string { return string(raw) }
	src := s.DashboardSource(nil)
	ring := dashboard.NewAuditRing()
	log := slog.New(dashboard.NewAuditTee(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}), ring))
	log.Info("prompt submission", "event", "prompt_submission", "tool", "send_prompt", "outcome", "new", "session_id", "opencode:ses_a", "principal", "local", "prompt_bytes", 21)
	log.Info("prompt submission", "event", "prompt_submission", "tool", "send_prompt", "outcome", "new", "session_id", "opencode:ses_b", "principal", "local")
	src.(interface{ UseAudit(dashboard.AuditSource) }).UseAudit(ring)

	tl, err := src.SessionTimeline(context.Background(), "opencode", "ses_a", dashboard.TimelinePage{})
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, it := range tl.Items {
		kinds = append(kinds, it.Source+"/"+it.Kind)
	}
	if got := strings.Join(kinds, ","); got != "native/assistant_message,native/user_message,audit/mcp_call" && got != "audit/mcp_call,native/assistant_message,native/user_message" {
		t.Fatalf("items = %s", got)
	}
	var user, assistant *dashboard.MessageItem
	var auditIt *dashboard.AuditItem
	for _, it := range tl.Items {
		switch {
		case it.ID == "msg_u1":
			user = it.Message
		case it.ID == "msg_a1":
			assistant = it.Message
		case it.Source == dashboard.SourceAudit:
			auditIt = it.Audit
		}
	}
	if user == nil || assistant == nil || auditIt == nil {
		t.Fatalf("missing items: %+v", tl.Items)
	}
	if user.DiffState != "changes" || len(user.Diffs) != 2 || user.Diffs[0].File != "a.go" || user.Diffs[0].Additions != 3 {
		t.Fatalf("user diffs: %+v", user)
	}
	// every tool state of the recorded shapes is read defensively; an output is never carried
	var tools []string
	for _, p := range assistant.Parts {
		if p.Type == "tool" {
			tools = append(tools, p.Tool+":"+p.Status+":"+p.Title)
		}
		if p.Text == "ok" {
			t.Fatalf("a tool output reached the item: %+v", p)
		}
	}
	if strings.Join(tools, ",") != "bash:completed:go test ./...,read:error:,edit:running:editing,grep:pending:" {
		t.Fatalf("tool lines = %v", tools)
	}
	if auditIt.PromptBytes == nil || *auditIt.PromptBytes != 21 || auditIt.Principal != "local" {
		t.Fatalf("audit item = %+v", auditIt)
	}
	// only THIS session's ring entries; the other session's entry is not shown
	for _, it := range tl.Items {
		if it.Source == dashboard.SourceAudit && it.Audit.PromptBytes == nil {
			t.Fatalf("another session's audit entry appeared: %+v", it)
		}
	}
	if tl.WorkingTree == nil || len(tl.WorkingTree.Files) == 0 {
		t.Fatalf("the first page lacks the working-tree header: %+v", tl.WorkingTree)
	}
	for _, r := range n.log() {
		if !strings.HasPrefix(r, "GET ") {
			t.Fatalf("a mutating native request: %s", r)
		}
	}
}

func TestSessionTimelineForAClaudeSessionWithoutTheAdapterShowsItsAuditAndAnExplicitNotEnabledRow(t *testing.T) {
	s, n := newDashServer(t, []string{dashClaude}, nil)
	src := s.DashboardSource(nil)
	ring := dashboard.NewAuditRing()
	log := slog.New(dashboard.NewAuditTee(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}), ring))
	log.Info("prompt submission", "event", "prompt_submission", "tool", "send_prompt", "outcome", "new", "session_id", dashClaude, "principal", "local")
	src.(interface{ UseAudit(dashboard.AuditSource) }).UseAudit(ring)
	tl, err := src.SessionTimeline(context.Background(), "claudecode", "00000000-0000-4000-8000-000000000001", dashboard.TimelinePage{})
	if err != nil {
		t.Fatal(err)
	}
	var sawPending, sawAudit bool
	for _, it := range tl.Items {
		sawPending = sawPending || (it.Kind == "pending" && strings.Contains(it.Note, "not enabled"))
		sawAudit = sawAudit || it.Source == dashboard.SourceAudit
	}
	if !sawPending || !sawAudit {
		t.Fatalf("claude timeline: pending=%v audit=%v items=%+v", sawPending, sawAudit, tl.Items)
	}
	if got := n.log(); len(got) != 0 {
		t.Fatalf("a claudecode: session made native requests: %v", got)
	}
}

func TestEveryTimelineCursorBelongsToTheProcessGeneration(t *testing.T) {
	s, n := newDashServer(t, []string{"ses_a"}, nil)
	raw := `[` + strings.Repeat(`{"info":{"id":"m","role":"user","sessionID":"ses_a","time":{"created":1}},"parts":[]},`, 1) + `{"info":{"id":"m2","role":"user","sessionID":"ses_a","time":{"created":2}},"parts":[]}]`
	n.history = func(string) string { return raw }
	a, b := s.DashboardSource(nil), s.DashboardSource(nil) // two sources = two Bridge processes, two generations
	ring := dashboard.NewAuditRing()
	log := slog.New(dashboard.NewAuditTee(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}), ring))
	for i := 0; i < 5; i++ {
		log.Info("x", "event", "interrupt", "tool", "interrupt_execution", "outcome", "accepted", "session_id", "opencode:ses_a")
	}
	a.(interface{ UseAudit(dashboard.AuditSource) }).UseAudit(ring)
	b.(interface{ UseAudit(dashboard.AuditSource) }).UseAudit(ring)
	p1, err := a.SessionTimeline(context.Background(), "opencode", "ses_a", dashboard.TimelinePage{Limit: 2})
	if err != nil || p1.Next == "" {
		t.Fatalf("page 1: %v next %q", err, p1.Next)
	}
	if _, err := a.SessionTimeline(context.Background(), "opencode", "ses_a", dashboard.TimelinePage{Before: p1.Next}); err != nil {
		t.Fatalf("same process: %v", err)
	}
	if _, err := b.SessionTimeline(context.Background(), "opencode", "ses_a", dashboard.TimelinePage{Before: p1.Next}); !errors.Is(err, dashboard.ErrCursorExpired) {
		t.Fatalf("another process generation = %v, want ErrCursorExpired", err)
	}
}

// #789 P2-2 (R787-FIX-1): a Claude session's timeline carries its executions (item 6, one per turn, `pos` = the turn's
// history sequence number) and its prompts and assistant text (items 2 and 3) from the ADR-021 history store, read-only,
// after the same admission; a live execution is shown as the adapter holds it; there is no "history pending" row.
func TestSessionTimelineForAClaudeSessionReadsItsHistoryAndExecutions(t *testing.T) {
	s, n := newDashServer(t, []string{dashClaude}, nil)
	f := newFakeClaude()
	at0 := time.Unix(1_700_000_100, 0).UTC()
	rec := func(seq int64, exec, kind string, mod func(*claudecode.Record)) claudecode.Record {
		r := claudecode.Record{V: 1, Seq: seq, At: at0.Add(time.Duration(seq) * time.Second), ExecutionID: exec, Kind: kind}
		if mod != nil {
			mod(&r)
		}
		return r
	}
	f.history = claudecode.ReadResult{Records: []claudecode.Record{
		rec(1, "e1", claudecode.KindTurnStart, func(r *claudecode.Record) { r.Prompt = "hello claude"; r.Principal = "local" }),
		rec(2, "e1", claudecode.KindAssistantBlock, func(r *claudecode.Record) { r.Block = &claudecode.Block{Type: "text", Text: "the answer"} }),
		rec(3, "e1", claudecode.KindToolResult, func(r *claudecode.Record) { r.Content = "TOOL-OUTPUT-MUST-NOT-APPEAR" }),
		rec(4, "e1", claudecode.KindTurnEnd, func(r *claudecode.Record) { r.State = "completed" }),
		rec(5, "e2", claudecode.KindTurnStart, func(r *claudecode.Record) { r.Prompt = "second prompt" }),
	}}
	f.execs["e2"] = execution.Execution{ID: "e2", SessionID: dashClaude, State: "running", Started: at0.Add(5 * time.Second), Updated: at0.Add(9 * time.Second)}
	s.Claude = f
	src := s.DashboardSource(nil)
	uuid := strings.TrimPrefix(dashClaude, "claudecode:")
	tl, err := src.SessionTimeline(context.Background(), "claudecode", uuid, dashboard.TimelinePage{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	state := map[string]string{}
	for _, it := range tl.Items {
		got = append(got, it.Source+":"+it.Kind+":"+it.Pos)
		if it.Execution != nil {
			state[it.Execution.Execution.ID] = it.Execution.Execution.State
		}
		if it.Kind == "pending" {
			t.Fatalf("a pending row although the history is readable: %+v", it)
		}
	}
	want := map[string]bool{"native:user_message:rec_5": true, "native:assistant_message:rec_2": true, "native:user_message:rec_1": true, "execution:execution:5": true, "execution:execution:1": true}
	for k := range want {
		found := false
		for _, g := range got {
			found = found || g == k
		}
		if !found {
			t.Errorf("missing item %s in %v", k, got)
		}
	}
	if len(got) != len(want) {
		t.Errorf("items = %v, want exactly %d (tool results and turn ends are not items)", got, len(want))
	}
	if state["e1"] != "completed" || state["e2"] != "running" {
		t.Errorf("execution states = %v (the terminal record for e1, the live adapter state for e2)", state)
	}
	if strings.Contains(fmtJSON(t, tl), "TOOL-OUTPUT-MUST-NOT-APPEAR") {
		t.Error("a tool result reached the timeline")
	}
	if got := n.log(); len(got) != 0 {
		t.Fatalf("a claudecode: session made native requests: %v", got)
	}
	// an unlisted Claude session is still ErrNotFound before the history is read
	if _, err := src.SessionTimeline(context.Background(), "claudecode", "00000000-0000-4000-8000-000000000002", dashboard.TimelinePage{}); !errors.Is(err, dashboard.ErrNotFound) {
		t.Fatalf("unlisted claude session: %v", err)
	}
}

func fmtJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
