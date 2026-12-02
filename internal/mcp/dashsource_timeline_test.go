package mcp

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/dashboard"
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

func TestSessionTimelineForAClaudeSessionShowsItsAuditAndAPendingRowAndNeverTouchesNative(t *testing.T) {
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
		sawPending = sawPending || (it.Kind == "pending" && strings.Contains(it.Note, "ADR-021"))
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
