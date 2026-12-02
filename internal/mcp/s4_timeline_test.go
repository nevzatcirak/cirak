package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/dashboard"
)

// ADR-031 slice S4 at the production source: every text is redacted BEFORE its cap (with the redactor of the request), a
// tool output is never carried by the page, and the per-item expand reads exactly one message, redacted and capped.

const (
	s4Ant  = "sk-ant-api03-PLANTEDMESSAGESECRETx1"
	s4Ghp  = "ghp_PLANTEDTOOLCOMMANDSECRETabcdefghijklm0123"
	s4AKIA = "AKIAPLANTEDOUTPUT001"
)

func s4Json(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func s4Messages() (userMsgJSON, asstMsgJSON string) {
	// a secret that STRADDLES the 8 KiB cut of its text
	straddle := strings.Repeat("a", dashboard.TimelineTextBytes-9) + "sk-ant-" + strings.Repeat("Q", 40) + " end"
	userMsgJSON = s4Json(map[string]any{
		"info":  map[string]any{"id": "msg_u1", "role": "user", "sessionID": "ses_a", "time": map[string]any{"created": 1700000000000}},
		"parts": []any{map[string]any{"id": "prt_u1", "type": "text", "text": straddle}},
	})
	asstMsgJSON = s4Json(map[string]any{
		"info": map[string]any{"id": "msg_a1", "role": "assistant", "sessionID": "ses_a", "time": map[string]any{"created": 1700000001000}},
		"parts": []any{
			map[string]any{"id": "prt_a1", "type": "text", "text": "key is " + s4Ant},
			map[string]any{"id": "prt_a2", "type": "tool", "tool": "bash", "state": map[string]any{"status": "completed", "title": "echo " + s4Ghp,
				"input": map[string]any{"command": "echo " + s4Ghp}, "output": "token=" + s4AKIA + "\n" + strings.Repeat("o", 3*dashboard.TimelineTextBytes)}},
			map[string]any{"id": "prt_a3", "type": "tool", "tool": "read", "state": map[string]any{"status": "pending"}},
			map[string]any{"id": "prt_a4", "type": "tool", "tool": "grep", "state": map[string]any{"status": "completed", "title": "grep x", "output": "match " + s4Ant}},
		},
	})
	return
}

func s4Server(t *testing.T) (dashboard.Source, *dashNative) {
	t.Helper()
	s, n := newDashServer(t, []string{"ses_a", dashClaude}, nil)
	u, a := s4Messages()
	n.history = func(string) string { return "[" + u + "," + a + "]" }
	n.message = func(id, mid string) (string, bool) {
		switch mid {
		case "msg_a1":
			return a, true
		case "msg_u1":
			return u, true
		}
		return "", false
	}
	return s.DashboardSource(nil), n
}

func s4Page(red *dashboard.Redactor) dashboard.TimelinePage {
	return dashboard.TimelinePage{Redactor: red}
}

func TestTimelineItemsAreRedactedBeforeTheCutAndCarryNoOutput(t *testing.T) {
	src, n := s4Server(t)
	tl, err := src.SessionTimeline(context.Background(), "opencode", "ses_a", s4Page(nil))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(tl)
	body := string(b)
	for _, planted := range []string{s4Ant, s4Ghp, s4AKIA, "sk-ant-", "QQQQ", "ghp_PLANTED", "AKIAPLANTED", "token="} {
		if strings.Contains(body, planted) {
			t.Errorf("the timeline carries %q", planted)
		}
	}
	var user, asst *dashboard.MessageItem
	for _, it := range tl.Items {
		switch it.ID {
		case "msg_u1":
			user = it.Message
		case "msg_a1":
			asst = it.Message
		}
	}
	if user == nil || asst == nil {
		t.Fatalf("items: %+v", tl.Items)
	}
	// the straddling secret was replaced as a whole BEFORE the 8 KiB cut: the cut text ends in the marker or before it
	if user.Parts[0].Redactions != 1 || len(user.Parts[0].Text) > dashboard.TimelineTextBytes {
		t.Fatalf("user text: %d redactions, %d bytes", user.Parts[0].Redactions, len(user.Parts[0].Text))
	}
	// the bash title is redacted and collapsed; the part says it has an output, which is NOT carried
	bash := asst.Parts[1]
	if bash.Tool != "bash" || !bash.Collapsed || !bash.HasOutput || bash.Redactions != 1 || !strings.Contains(bash.Title, "[redacted]") {
		t.Fatalf("bash part = %+v", bash)
	}
	if asst.Parts[2].HasOutput || !asst.Parts[3].HasOutput {
		t.Fatalf("has_output: pending %v, grep %v", asst.Parts[2].HasOutput, asst.Parts[3].HasOutput)
	}
	if asst.Redactions != 2 {
		t.Fatalf("assistant item redactions = %d, want 2 (text, bash title)", asst.Redactions)
	}
	for _, r := range n.log() {
		if !strings.HasPrefix(r, "GET ") || strings.Contains(r, "/message/") {
			t.Errorf("unexpected native request %s (a page reads windows only)", r)
		}
	}
}

// the redactor of the request is the one applied: the operator's pattern replaces its value in the source too.
func TestTimelineUsesTheRedactorOfTheRequest(t *testing.T) {
	s, n := newDashServer(t, []string{"ses_a"}, nil)
	n.history = func(string) string {
		return s4Json([]any{map[string]any{"info": map[string]any{"id": "msg_1", "role": "user", "time": map[string]any{"created": 1700000000000}},
			"parts": []any{map[string]any{"id": "prt_1", "type": "text", "text": "operator secret corp-0123456789abcdef"}}}})
	}
	red, err := dashboard.NewRedactor([]string{`corp-[0-9a-f]{16}`})
	if err != nil {
		t.Fatal(err)
	}
	tl, err := s.DashboardSource(nil).SessionTimeline(context.Background(), "opencode", "ses_a", s4Page(red))
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(tl); strings.Contains(string(b), "corp-0123456789abcdef") {
		t.Fatalf("the operator pattern was not applied: %s", b)
	}
}

func TestExpandReadsOneMessageRedactedAndCapped(t *testing.T) {
	src, n := s4Server(t)
	ctx := context.Background()
	tl, err := src.SessionTimeline(ctx, "opencode", "ses_a", dashboard.TimelinePage{Expand: "msg_a1:prt_a2"})
	if err != nil {
		t.Fatal(err)
	}
	if len(tl.Items) != 0 || tl.Expanded == nil || len(tl.Expanded.Parts) != 1 {
		t.Fatalf("expanded = %+v items %d", tl.Expanded, len(tl.Items))
	}
	p := tl.Expanded.Parts[0]
	if p.ID != "prt_a2" || p.Kind != "output" || p.Tool != "bash" || strings.Contains(p.Text, "AKIA") || strings.Contains(p.Title, "ghp_") ||
		!strings.Contains(p.Text, "[redacted]") || len(p.Text) > dashboard.TimelineTextBytes || p.TruncatedBytes == 0 || p.Redactions != 2 {
		t.Fatalf("expanded part = %+v", p)
	}
	// the whole message: every part that has an output, none that has not
	tl, err = src.SessionTimeline(ctx, "opencode", "ses_a", dashboard.TimelinePage{Expand: "msg_a1"})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, p := range tl.Expanded.Parts {
		ids = append(ids, p.ID)
	}
	if strings.Join(ids, ",") != "prt_a2,prt_a4" {
		t.Fatalf("parts with a collapsed output = %v", ids)
	}
	if b, _ := json.Marshal(tl); strings.Contains(string(b), "sk-ant-api03") {
		t.Fatal("an expanded output carries a planted value")
	}
	var gets []string
	for _, r := range n.log() {
		if !strings.HasPrefix(r, "GET ") {
			t.Errorf("a native request that is not a read: %s", r)
		}
		if strings.Contains(r, "/message/") {
			path, query, _ := strings.Cut(r, "?")
			gets = append(gets, path)
			// the only query value is the session's own approved directory (ADR-031 section 4)
			if query != "directory="+url.QueryEscape(n.root) {
				t.Errorf("a native message read with query %q, want only the approved directory", query)
			}
		}
	}
	if strings.Join(gets, ",") != "GET /session/ses_a/message/msg_a1,GET /session/ses_a/message/msg_a1" {
		t.Fatalf("native message reads = %v", gets)
	}
}

func TestExpandRefusesWhatIsNotAnAdmittedSessionsMessage(t *testing.T) {
	src, n := s4Server(t)
	ctx := context.Background()
	for _, tc := range []struct{ harness, id, item string }{
		{"opencode", "ses_b", "msg_a1"}, {"opencode", "ses_out", "msg_a1"}, {"other", "ses_a", "msg_a1"}, {"opencode", "ses_a", "msg_nope"},
		{"opencode", "ses_a", "../x"}, {"opencode", "ses_a", "msg_a1:../x"}, {"opencode", "ses_a", "prt_a1"}, {"opencode", "ses_a", "msg_a1:prt_a1:x"},
		{"opencode", "ses_a", "msg_a1:prt_missing"},
	} {
		page := dashboard.TimelinePage{Expand: tc.item}
		if tc.item == "" { // an empty Expand is an ordinary page, not an expand
			continue
		}
		before := n.count("/message/")
		_, err := src.SessionTimeline(ctx, tc.harness, tc.id, page)
		if !errors.Is(err, dashboard.ErrNotFound) {
			t.Errorf("%s/%s item %q: %v, want ErrNotFound", tc.harness, tc.id, tc.item, err)
		}
		if tc.id != "ses_a" || tc.harness != "opencode" || !strings.HasPrefix(tc.item, "msg_a1") && !strings.HasPrefix(tc.item, "msg_nope") {
			if n.count("/message/") != before {
				t.Errorf("%s/%s item %q: a native message read was made for a refused request", tc.harness, tc.id, tc.item)
			}
		}
	}
}

// a Claude tool_use block's input is the collapsed detail of its part (the history store keeps no tool output); it is
// redacted and capped, and the page itself still never carries it (TestClaudeToolInputIsNeverShown...).
func TestClaudeExpandShowsTheRedactedInputOnly(t *testing.T) {
	s, _ := newDashServer(t, []string{dashClaude}, nil)
	f := newFakeClaude()
	at0 := time.Unix(1_700_000_100, 0).UTC()
	f.history = claudecode.ReadResult{Records: []claudecode.Record{
		{V: 1, Seq: 1, At: at0, ExecutionID: "e1", Kind: claudecode.KindTurnStart, Prompt: "p"},
		{V: 1, Seq: 2, At: at0, ExecutionID: "e1", Kind: claudecode.KindAssistantBlock, Block: &claudecode.Block{Type: "tool_use", Name: "Bash", Input: "echo " + s4Ghp + strings.Repeat(" x", 8000)}},
		{V: 1, Seq: 3, At: at0, ExecutionID: "e1", Kind: claudecode.KindAssistantBlock, Block: &claudecode.Block{Type: "text", Text: "done"}},
	}}
	s.Claude = f
	src := s.DashboardSource(nil)
	uuid := strings.TrimPrefix(dashClaude, "claudecode:")
	ctx := context.Background()
	tl, err := src.SessionTimeline(ctx, "claudecode", uuid, dashboard.TimelinePage{Expand: "rec_2"})
	if err != nil {
		t.Fatal(err)
	}
	if tl.Expanded == nil || len(tl.Expanded.Parts) != 1 {
		t.Fatalf("expanded = %+v", tl.Expanded)
	}
	p := tl.Expanded.Parts[0]
	if p.Kind != "input" || p.Tool != "Bash" || strings.Contains(p.Text, "ghp_") || !strings.Contains(p.Text, "[redacted]") || len(p.Text) > dashboard.TimelineTextBytes || p.TruncatedBytes == 0 {
		t.Fatalf("claude part = %+v", p)
	}
	// the page marks the tool part as having a detail
	page, err := src.SessionTimeline(ctx, "claudecode", uuid, dashboard.TimelinePage{})
	if err != nil {
		t.Fatal(err)
	}
	var has bool
	for _, it := range page.Items {
		if it.ID == "rec_2" && it.Message != nil && len(it.Message.Parts) == 1 {
			has = it.Message.Parts[0].HasOutput && it.Message.Parts[0].Collapsed
		}
	}
	if !has {
		t.Fatalf("the Claude tool part is not marked collapsed with a detail: %s", fmt.Sprint(page.Items))
	}
	// a text record has nothing to expand; an unknown record, a malformed one and an unlisted session are not found
	for _, item := range []string{"rec_3", "rec_99", "rec_x", "../x", "rec_2:prt"} {
		if tl, err := src.SessionTimeline(ctx, "claudecode", uuid, dashboard.TimelinePage{Expand: item}); item == "rec_3" {
			if err != nil || tl.Expanded == nil || len(tl.Expanded.Parts) != 0 {
				t.Errorf("rec_3: %v %+v", err, tl.Expanded)
			}
		} else if !errors.Is(err, dashboard.ErrNotFound) {
			t.Errorf("%s: %v, want ErrNotFound", item, err)
		}
	}
	if _, err := src.SessionTimeline(ctx, "claudecode", "00000000-0000-4000-8000-000000000002", dashboard.TimelinePage{Expand: "rec_2"}); !errors.Is(err, dashboard.ErrNotFound) {
		t.Errorf("unlisted: %v", err)
	}
}

// the expand never shows a message other than the one asked for: a native answer whose ID differs is not found.
func TestExpandRefusesAnAnswerForAnotherSession(t *testing.T) {
	s, n := newDashServer(t, []string{"ses_a"}, nil)
	_, a := s4Messages()
	n.message = func(id, mid string) (string, bool) {
		return strings.Replace(a, `"sessionID":"ses_a"`, `"sessionID":"ses_b"`, 1), true
	}
	_, err := s.DashboardSource(nil).SessionTimeline(context.Background(), "opencode", "ses_a", dashboard.TimelinePage{Expand: "msg_a1"})
	if !errors.Is(err, dashboard.ErrNotFound) {
		t.Fatalf("an answer that names another session = %v, want ErrNotFound", err)
	}
}

func TestExpandRefusesAnAnswerForAnotherMessage(t *testing.T) {
	s, n := newDashServer(t, []string{"ses_a"}, nil)
	_, a := s4Messages()
	n.message = func(id, mid string) (string, bool) {
		return strings.Replace(a, `"id":"msg_a1"`, `"id":"msg_other"`, 1), true
	}
	_, err := s.DashboardSource(nil).SessionTimeline(context.Background(), "opencode", "ses_a", dashboard.TimelinePage{Expand: "msg_a1"})
	if !errors.Is(err, dashboard.ErrNotFound) {
		t.Fatalf("an answer for another message = %v, want ErrNotFound", err)
	}
}
