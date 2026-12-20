package mcp

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/dashboard"
)

// ADR-041 T7 (D86 item 1, Q1b): a terminal-run session (a native transcript was admitted, the history store holds no run) shows the D70 ReadTail tail in the transcript model:
// no new reader, no widening. The only call is the existing NativeTail of the session's own Admitted chain; a session Cirak ran never takes this path.

func t7Env(t *testing.T, store claudecode.ReadResult, storeErr error) (*nativeRoot, *dashSource, string) {
	t.Helper()
	n, src, _ := dashWaitingEnv(t)
	d := src.(*dashSource)
	h := &histReader{hist: map[string]claudecode.ReadResult{}, calls: map[string]int{}}
	if storeErr != nil {
		h.hist = nil
	}
	d.claudeH = &keyedHist{histReader: h, res: store}
	row := claudeRowOf(t, src)
	// the list read above is the waiting card's own D70 read: forget it, so a test counts only what the transcript page reads
	n.mu.Lock()
	n.calls = nil
	n.mu.Unlock()
	d.cl.nativeMu.Lock()
	d.cl.nativeCache = nil
	d.cl.nativeMu.Unlock()
	return n, d, row.ID
}

// keyedHist answers the same store for any session id (the root-admitted id is not the explicit one of histSource).
type keyedHist struct {
	*histReader
	res claudecode.ReadResult
}

func (k *keyedHist) History(session string) (claudecode.ReadResult, error) {
	k.calls[session]++
	if k.hist == nil {
		return claudecode.ReadResult{}, errors.New("no history")
	}
	return k.res, nil
}

func t7Tail() claudecode.Tail {
	tl := tailOf(
		rec("user", "text", "please fix the bug", asked.Add(-time.Hour)),
		rec("assistant", "text", "Looking at it.", asked.Add(-59*time.Minute)),
		claudecode.TailRecord{Role: "assistant", Kind: "tool_use", Tool: "Bash", ToolUseID: "toolu_1", Text: "THE-COMMAND-OR-QUESTION", At: asked.Add(-58 * time.Minute)},
		claudecode.TailRecord{Role: "tool", Kind: "tool_result", ToolUseID: "toolu_1", Text: "OUTPUT-OF-A-TOOL", At: asked.Add(-57 * time.Minute)},
		rec("assistant", "text", "Done.", asked.Add(-56*time.Minute)),
	)
	tl.Truncated = true
	tl.Waiting = &claudecode.Waiting{Question: "Which database?", ToolUseID: "toolu_q1", At: asked}
	return tl
}

func TestT7ATerminalRunSessionShowsTheD70Tail(t *testing.T) {
	n, d, id := t7Env(t, claudecode.ReadResult{}, nil)
	n.tail = t7Tail()
	m, err := d.TranscriptModel(context.Background(), "claudecode", id)
	if err != nil {
		t.Fatal(err)
	}
	if m.State != dashboard.TranscriptTerminalTail || len(m.Runs) != 0 || !m.TailTruncated || len(m.Tail) != 5 {
		t.Fatalf("model: state %q runs %d truncated %v tail %d", m.State, len(m.Runs), m.TailTruncated, len(m.Tail))
	}
	want := []struct{ role, kind, tool, text string }{
		{"user", "text", "", "please fix the bug"}, {"assistant", "text", "", "Looking at it."}, {"assistant", "tool_use", "Bash", ""},
		{"tool", "tool_result", "", ""}, {"assistant", "text", "", "Done."},
	}
	for i, w := range want {
		g := m.Tail[i]
		if g.Role != w.role || g.Kind != w.kind || g.Tool != w.tool || g.Text != w.text {
			t.Errorf("entry %d: %+v, want %+v", i, g, w)
		}
	}
	// the one call is the existing D70 read of the session's own admitted chain
	if n.callCount() != 1 || n.calls[0].Transcript != "/home/x/.claude/projects/p/"+rootClaudeUUID+".jsonl" {
		t.Errorf("native reads: %d %+v", n.callCount(), n.calls)
	}
	if n.spawned != 0 {
		t.Error("the console started a child")
	}
}

// Neither a tool input (or the question text) nor a tool result's text leaves the Source: the model cannot show what it does not hold.
func TestT7TheModelHoldsNoToolInputOutputOrQuestion(t *testing.T) {
	n, d, id := t7Env(t, claudecode.ReadResult{}, nil)
	n.tail = t7Tail()
	m, _ := d.TranscriptModel(context.Background(), "claudecode", id)
	for _, e := range m.Tail {
		for _, bad := range []string{"THE-COMMAND-OR-QUESTION", "OUTPUT-OF-A-TOOL", "Which database"} {
			if strings.Contains(e.Text, bad) || strings.Contains(e.Tool, bad) {
				t.Errorf("the model holds %q: %+v", bad, e)
			}
		}
	}
}

// A session Cirak ran (the store holds a run) never takes this path, even with an admitted native transcript: no native read at all.
func TestT7ACirakRunSessionNeverTakesTheTailPath(t *testing.T) {
	t0 := time.Unix(1_700_000_000, 0)
	store := claudecode.ReadResult{Records: []claudecode.Record{histTurnStart(1, "e1", "prompt", t0), histAssistant(2, "e1", "reply", t0), histTurnEnd(3, "e1", "completed", t0)}}
	n, d, id := t7Env(t, store, nil)
	n.tail = t7Tail()
	m, err := d.TranscriptModel(context.Background(), "claudecode", id)
	if err != nil || m.State != dashboard.TranscriptOK || len(m.Runs) != 1 || len(m.Tail) != 0 || m.TailTruncated {
		t.Fatalf("model: %v %+v", err, m)
	}
	if n.callCount() != 0 {
		t.Errorf("a Cirak-run session read its native transcript %d time(s)", n.callCount())
	}
}

// An unreadable store is "unreadable", never a fallback to the tail (the store is the primary source; the tail is for sessions with no run).
func TestT7AnUnreadableStoreDoesNotFallBackToTheTail(t *testing.T) {
	for name, tc := range map[string]struct {
		res claudecode.ReadResult
		err error
	}{
		"corrupt": {claudecode.ReadResult{Records: []claudecode.Record{histTurnStart(1, "e1", "p", time.Unix(1_700_000_000, 0))}, Corrupt: true}, nil},
		"error":   {claudecode.ReadResult{}, errors.New("boom")},
	} {
		n, d, id := t7Env(t, tc.res, tc.err)
		n.tail = t7Tail()
		m, err := d.TranscriptModel(context.Background(), "claudecode", id)
		if err != nil || m.State != dashboard.TranscriptNotReadable || m.Reason != dashboard.ReasonUnreadable || len(m.Tail) != 0 {
			t.Errorf("%s: %v %+v", name, err, m)
		}
		if n.callCount() != 0 {
			t.Errorf("%s: the tail was read", name)
		}
	}
}

// A read that fails, or an adapter without the D70 capability, leaves the old answer: not readable, terminal run.
func TestT7AFailedOrMissingNativeReadIsNotReadable(t *testing.T) {
	n, d, id := t7Env(t, claudecode.ReadResult{}, nil)
	n.err = errors.New("the transcript is not a regular file")
	m, err := d.TranscriptModel(context.Background(), "claudecode", id)
	if err != nil || m.State != dashboard.TranscriptNotReadable || m.Reason != dashboard.ReasonTerminalRun || len(m.Tail) != 0 {
		t.Errorf("failed read: %v %+v", err, m)
	}
	if n.callCount() != 1 {
		t.Errorf("failed read: %d reads", n.callCount())
	}
	// no capability: the adapter is the plain fake
	_, d2, id2 := t7Env(t, claudecode.ReadResult{}, nil)
	d2.cl.Claude = d2.cl.Claude.(*nativeRoot).fakeRootClaude
	m, err = d2.TranscriptModel(context.Background(), "claudecode", id2)
	if err != nil || m.State != dashboard.TranscriptNotReadable || m.Reason != dashboard.ReasonTerminalRun {
		t.Errorf("no capability: %v %+v", err, m)
	}
}

// An explicit-list session (no admitted transcript) with no run stays empty, and nothing is read.
func TestT7AnExplicitListSessionWithNoRunStaysEmpty(t *testing.T) {
	if m := noRunModel(nil); m.State != dashboard.TranscriptEmpty || len(m.Tail) != 0 {
		t.Errorf("%+v", m)
	}
}

// The page cap is the D70 reader's own record cap, never a wider one.
func TestT7ThePageCapIsTheD70RecordCap(t *testing.T) {
	if dashboard.MaxTailEntries != claudecode.MaxTailRecords {
		t.Errorf("page cap %d, ReadTail cap %d", dashboard.MaxTailEntries, claudecode.MaxTailRecords)
	}
}

// Review #1383 P2-1: the tail path is for a store with NO record at all. A store that holds records but no run (a turn_start left out by the read bound, or a store that
// begins mid-run) is a session Cirak ran: no native read, and never the words "run in a terminal".
func TestT7RecordsWithoutARunAreNotATerminalRunSession(t *testing.T) {
	t0 := time.Unix(1_700_000_000, 0)
	for name, res := range map[string]claudecode.ReadResult{
		"partial, the start was left out": {Records: []claudecode.Record{histAssistant(5, "e1", "reply", t0), histTurnEnd(6, "e1", "completed", t0)}, Partial: true},
		"not partial, no turn_start":      {Records: []claudecode.Record{histAssistant(5, "e1", "reply", t0), histTurnEnd(6, "e1", "completed", t0)}},
	} {
		n, d, id := t7Env(t, res, nil)
		n.tail = t7Tail()
		m, err := d.TranscriptModel(context.Background(), "claudecode", id)
		if err != nil || m.State != dashboard.TranscriptNotReadable || m.Reason != dashboard.ReasonPartialHistory || len(m.Tail) != 0 || len(m.Runs) != 0 {
			t.Errorf("%s: %v %+v", name, err, m)
		}
		if n.callCount() != 0 {
			t.Errorf("%s: a session Cirak ran read its native transcript %d time(s)", name, n.callCount())
		}
	}
}

// Review #1383 P3-2: an explicit-list session (no admitted transcript) with no record stays empty through the whole path, and nothing is read.
func TestT7AnExplicitListSessionWithNoRecordStaysEmptyEndToEnd(t *testing.T) {
	n, d, id := t7Env(t, claudecode.ReadResult{}, nil)
	for i := range d.cl.Claude.(*nativeRoot).list {
		d.cl.Claude.(*nativeRoot).list[i].Admitted = nil
	}
	d.claudeMu.Lock()
	d.claudeOK, d.claudeSess = false, nil // forget the listing cached by the rig
	d.claudeMu.Unlock()
	n.tail = t7Tail()
	m, err := d.TranscriptModel(context.Background(), "claudecode", id)
	if err != nil || m.State != dashboard.TranscriptEmpty || len(m.Tail) != 0 {
		t.Errorf("%v %+v", err, m)
	}
	if n.callCount() != 0 {
		t.Errorf("an explicit-list session read a native transcript %d time(s)", n.callCount())
	}
}
