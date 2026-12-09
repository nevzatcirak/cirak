package mcp

import (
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
