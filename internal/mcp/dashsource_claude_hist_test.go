package mcp

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/execution"
)

// histReader is a claudeReader whose History answers from a per-session map and counts the reads, so a test can see
// exactly which session's store was read and how often.
type histReader struct {
	hist  map[string]claudecode.ReadResult
	calls map[string]int
}

func (h *histReader) History(session string) (claudecode.ReadResult, error) {
	h.calls[session]++
	if h.hist == nil {
		return claudecode.ReadResult{}, errors.New("no history")
	}
	return h.hist[session], nil
}

func (h *histReader) Owns(string) bool { return false }
func (h *histReader) Get(string) (execution.Execution, error) {
	return execution.Execution{}, errors.New("no execution")
}

// histSource builds a dashboard source whose Claude reader and clock are the test's own.
func histSource(t *testing.T, h claudeReader) (*dashSource, func(time.Duration)) {
	t.Helper()
	s, _ := newDashServer(t, []string{claudeGlobal}, nil)
	s.Claude = newFakeClaude()
	d := s.DashboardSource(nil).(*dashSource)
	d.claudeH = h
	now := time.Unix(1_700_000_000, 0)
	d.now = func() time.Time { return now }
	return d, func(by time.Duration) { now = now.Add(by) }
}

func histTurnStart(seq int64, exec, prompt string, at time.Time) claudecode.Record {
	return claudecode.Record{Seq: seq, At: at, Kind: claudecode.KindTurnStart, ExecutionID: exec, Prompt: prompt}
}

func histTurnEnd(seq int64, exec, state string, at time.Time) claudecode.Record {
	return claudecode.Record{Seq: seq, At: at, Kind: claudecode.KindTurnEnd, ExecutionID: exec, State: state}
}

func histAssistant(seq int64, exec, text string, at time.Time) claudecode.Record {
	return claudecode.Record{Seq: seq, At: at, Kind: claudecode.KindAssistantBlock, ExecutionID: exec,
		Block: &claudecode.Block{Type: "text", Text: text}}
}

// The cache is keyed per session: two sessions in one list never share a value (A's "one key for every session" mutant
// would serve one session's title to the other).
func TestClaudeHistoryCacheIsKeyedPerSession(t *testing.T) {
	t0 := time.Unix(1_700_000_000, 0)
	h := &histReader{hist: map[string]claudecode.ReadResult{
		"claudecode:a": {Records: []claudecode.Record{histTurnStart(1, "e1", "title A", t0)}},
		"claudecode:b": {Records: []claudecode.Record{histTurnStart(1, "e2", "title B", t0)}},
	}, calls: map[string]int{}}
	d, _ := histSource(t, h)
	ta, _, _, _ := d.claudeSummary("claudecode:a")
	tb, _, _, _ := d.claudeSummary("claudecode:b")
	if ta != "title A" || tb != "title B" {
		t.Fatalf("cross-session leak: a=%q b=%q", ta, tb)
	}
}

// An entry past the TTL is neither served nor retained (A's "TTL ignored" mutant would serve the stale title and keep the
// stale entry).
func TestClaudeHistoryCacheExpiresAfterTheTTL(t *testing.T) {
	t0 := time.Unix(1_700_000_000, 0)
	h := &histReader{hist: map[string]claudecode.ReadResult{
		claudeGlobal: {Records: []claudecode.Record{histTurnStart(1, "e1", "v1", t0)}},
	}, calls: map[string]int{}}
	d, advance := histSource(t, h)
	title, _, _, _ := d.claudeSummary(claudeGlobal)
	if title != "v1" || h.calls[claudeGlobal] != 1 {
		t.Fatalf("first read: title=%q reads=%d", title, h.calls[claudeGlobal])
	}
	h.hist[claudeGlobal] = claudecode.ReadResult{Records: []claudecode.Record{histTurnStart(2, "e2", "v2", t0.Add(time.Minute))}}
	advance(claudeHistoryTTL + time.Millisecond)
	title, _, _, _ = d.claudeSummary(claudeGlobal)
	if title != "v2" || h.calls[claudeGlobal] != 2 {
		t.Fatalf("a stale entry was served after the TTL: title=%q reads=%d", title, h.calls[claudeGlobal])
	}
	d.claudeHistMu.Lock()
	e, ok := d.claudeHist[claudeGlobal]
	d.claudeHistMu.Unlock()
	if !ok || e.title != "v2" {
		t.Fatalf("the stale entry was retained: %+v", e)
	}
}

// The cache is bounded to claudeHistoryMax entries even when more sessions are read (A's "eviction removed" mutant would
// let it grow without bound).
func TestClaudeHistoryCacheIsBoundedToMaxEntries(t *testing.T) {
	t0 := time.Unix(1_700_000_000, 0)
	h := &histReader{hist: map[string]claudecode.ReadResult{}, calls: map[string]int{}}
	d, _ := histSource(t, h)
	for i := 0; i < claudeHistoryMax+1; i++ {
		sess := fmt.Sprintf("claudecode:%032x", i)
		h.hist[sess] = claudecode.ReadResult{Records: []claudecode.Record{histTurnStart(1, "e", "t", t0)}}
		d.claudeSummary(sess)
	}
	d.claudeHistMu.Lock()
	n := len(d.claudeHist)
	d.claudeHistMu.Unlock()
	if n > claudeHistoryMax {
		t.Fatalf("the cache grew to %d entries, want at most %d", n, claudeHistoryMax)
	}
}

// The cache serves the second read within the TTL without re-reading the store (A's "store removed" mutant would re-read
// on every call).
func TestClaudeHistoryCacheReusesOneReadPerTTL(t *testing.T) {
	t0 := time.Unix(1_700_000_000, 0)
	h := &histReader{hist: map[string]claudecode.ReadResult{
		claudeGlobal: {Records: []claudecode.Record{histTurnStart(1, "e1", "t", t0)}},
	}, calls: map[string]int{}}
	d, _ := histSource(t, h)
	d.claudeSummary(claudeGlobal)
	d.claudeSummary(claudeGlobal)
	if h.calls[claudeGlobal] != 1 {
		t.Fatalf("the cache re-read the store within the TTL: %d reads", h.calls[claudeGlobal])
	}
}

// The cache entry holds only the small derived values (title, last activity, execution list), never the full history
// records, so an expired or evicted entry cannot retain up to MaxReadBytes of prompts, assistant text or tool inputs.
func TestClaudeHistoryCacheEntryRetainsNoRecords(t *testing.T) {
	rt := reflect.TypeOf(claudeHistEntry{})
	for i := 0; i < rt.NumField(); i++ {
		f := rt.Field(i)
		ft := f.Type.String()
		if ft == "claudecode.ReadResult" || strings.Contains(ft, "claudecode.Record") {
			t.Errorf("claudeHistEntry.%s holds %s: the cache must keep only derived values", f.Name, ft)
		}
	}
	t0 := time.Unix(1_700_000_000, 0)
	h := &histReader{hist: map[string]claudecode.ReadResult{
		claudeGlobal: {Records: []claudecode.Record{
			histTurnStart(1, "e1", "the title", t0),
			histAssistant(2, "e1", "SECRET-ASSISTANT-TEXT", t0.Add(time.Second)),
			histTurnEnd(3, "e1", "completed", t0.Add(2*time.Second)),
		}},
	}, calls: map[string]int{}}
	d, _ := histSource(t, h)
	d.claudeSummary(claudeGlobal)
	d.claudeHistMu.Lock()
	e, ok := d.claudeHist[claudeGlobal]
	d.claudeHistMu.Unlock()
	if !ok || e.title != "the title" || len(e.execs) != 1 {
		t.Fatalf("derived entry: %+v", e)
	}
	if strings.Contains(e.title, "SECRET-ASSISTANT-TEXT") {
		t.Errorf("the assistant text leaked into the cached title")
	}
}

// SessionDetail (the detail JSON poll's reader) never reads the history store for the transcript: it reads the store once
// per TTL for the summary (title, activity, executions), and the transcript is a separate capability read only by the HTML
// route. Five SessionDetail calls inside one TTL make exactly one store read (A's/B's finding 2 mutant, which re-added the
// transcript read to SessionDetail, made six).
func TestSessionDetailDoesNotReadHistoryForTheTranscript(t *testing.T) {
	t0 := time.Unix(1_700_000_000, 0)
	h := &histReader{hist: map[string]claudecode.ReadResult{
		claudeGlobal: {Records: []claudecode.Record{histTurnStart(1, "e1", "t", t0)}},
	}, calls: map[string]int{}}
	d, _ := histSource(t, h)
	for i := 0; i < 5; i++ {
		if _, err := d.SessionDetail(context.Background(), "claudecode", claudeUUID); err != nil {
			t.Fatalf("SessionDetail: %v", err)
		}
	}
	if h.calls[claudeGlobal] != 1 {
		t.Fatalf("SessionDetail read the history store %d times for 5 calls, want 1 (summary only, cached)", h.calls[claudeGlobal])
	}
}

// The transcript lists the newest maxClaudeTranscript lines only (B's finding 3 / A's nit 1): a 50-line history renders
// the newest 40, and the cap-removed mutant returns all 50.
func TestClaudeTranscriptCapsAtTheNewestLines(t *testing.T) {
	t0 := time.Unix(1_700_000_000, 0)
	var recs []claudecode.Record
	for i := 0; i < maxClaudeTranscript+10; i++ {
		recs = append(recs, histTurnStart(int64(i), fmt.Sprintf("e%03d", i), fmt.Sprintf("prompt %02d", i), t0.Add(time.Duration(i)*time.Second)))
	}
	h := &histReader{hist: map[string]claudecode.ReadResult{claudeGlobal: {Records: recs}}, calls: map[string]int{}}
	d, _ := histSource(t, h)
	lines, err := d.ClaudeTranscript(context.Background(), "claudecode", claudeUUID)
	if err != nil {
		t.Fatalf("ClaudeTranscript: %v", err)
	}
	if len(lines) != maxClaudeTranscript {
		t.Fatalf("transcript has %d lines, want %d", len(lines), maxClaudeTranscript)
	}
	if lines[0].Text != "prompt 10" || lines[len(lines)-1].Text != "prompt 49" {
		t.Errorf("the newest lines are not kept: first %q last %q", lines[0].Text, lines[len(lines)-1].Text)
	}
}

// An idle Claude session whose adapter answers "unknown" (an unreaped execution holds the guard) but whose history
// store we can read and whose turns have all ended shows Idle, not Unknown (ADR-032 S3 desk item 4): the list and the
// Overview must not say Unknown for a session that is demonstrably idle.
func TestClaudeIdleSessionWithAReadableTranscriptShowsIdle(t *testing.T) {
	t0 := time.Unix(1_700_000_000, 0)
	h := &histReader{hist: map[string]claudecode.ReadResult{
		claudeGlobal: {Records: []claudecode.Record{
			histTurnStart(1, "e1", "hello", t0),
			histTurnEnd(2, "e1", "completed", t0.Add(time.Second)),
		}},
	}, calls: map[string]int{}}
	d, _ := histSource(t, h)
	d.cl.Claude.(*fakeClaude).state = "unknown"
	rows, err := d.Sessions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.Harness == "claudecode" {
			if r.State != "idle" {
				t.Errorf("an idle Claude session with a readable transcript shows %q, want idle", r.State)
			}
			if r.LastActivity.IsZero() {
				t.Errorf("the readable transcript's last activity was not set")
			}
			return
		}
	}
	t.Fatal("no Claude row in the list")
}

// A Claude session that is still running (a turn_start without a turn_end) stays Unknown even when its adapter's
// guard state is uncertain: the history store cannot prove it idle.
func TestClaudeRunningSessionStaysUnknown(t *testing.T) {
	t0 := time.Unix(1_700_000_000, 0)
	h := &histReader{hist: map[string]claudecode.ReadResult{
		claudeGlobal: {Records: []claudecode.Record{histTurnStart(1, "e1", "hello", t0)}},
	}, calls: map[string]int{}}
	d, _ := histSource(t, h)
	d.cl.Claude.(*fakeClaude).state = "unknown"
	rows, err := d.Sessions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.Harness == "claudecode" && r.State != "unknown" {
			t.Errorf("a running Claude session shows %q, want unknown", r.State)
		}
	}
}

// The transcript lists only user prompts and assistant text blocks: tool_use blocks and tool results are dropped, as the
// page promises (A's nit 1b).
func TestClaudeTranscriptListsOnlyUserPromptsAndAssistantText(t *testing.T) {
	t0 := time.Unix(1_700_000_000, 0)
	recs := []claudecode.Record{
		histTurnStart(1, "e1", "user prompt", t0),
		histAssistant(2, "e1", "assistant text", t0.Add(time.Second)),
		{Seq: 3, At: t0.Add(2 * time.Second), Kind: claudecode.KindAssistantBlock, ExecutionID: "e1", Block: &claudecode.Block{Type: "tool_use", Name: "Bash", Input: "ls -la"}},
		{Seq: 4, At: t0.Add(3 * time.Second), Kind: claudecode.KindToolResult, ExecutionID: "e1", Content: "tool output"},
		histTurnEnd(5, "e1", "completed", t0.Add(4*time.Second)),
	}
	h := &histReader{hist: map[string]claudecode.ReadResult{claudeGlobal: {Records: recs}}, calls: map[string]int{}}
	d, _ := histSource(t, h)
	lines, err := d.ClaudeTranscript(context.Background(), "claudecode", claudeUUID)
	if err != nil {
		t.Fatalf("ClaudeTranscript: %v", err)
	}
	if len(lines) != 2 {
		t.Fatalf("transcript has %d lines, want 2 (user prompt + assistant text)", len(lines))
	}
	if lines[0].Role != "user" || lines[0].Text != "user prompt" {
		t.Errorf("first line %+v, want the user prompt", lines[0])
	}
	if lines[1].Role != "assistant" || lines[1].Text != "assistant text" {
		t.Errorf("second line %+v, want the assistant text", lines[1])
	}
}
