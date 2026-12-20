package dashboard

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// Task #1403 (reviews #1386 and #1387 of PR #1382): the live view must not stall silently at the page's run caps, and the reviewers' untested
// branches are pinned.

type t5Capped struct {
	Capped bool `json:"capped"`
}

func t5Rows(n int, text func(i int) string) []TranscriptItem {
	out := make([]TranscriptItem, n)
	for i := range out {
		out[i] = prose(text(i))
	}
	return out
}

// P2-1 (#1386 finding 1 = #1387 P3-1): past the page's cap of a run (trMaxItems rows or the text budget) the follower is told "capped" once it has
// every row the page can show, instead of the same cursor with nothing for ever.
func TestT5TailSaysCappedWhenTheRunIsLongerThanThePageShows(t *testing.T) {
	long := newTrSource(t5Model(trRunOf(1, t5Rows(250, func(i int) string { return fmt.Sprintf("row %d", i) })...)))
	// the page's own cursor is exec-1:200 (the reviewers' probe)
	_, body, _ := t5Get(t, long, t5Tail)
	if r := t5Decode(t, body); r.Cursor != "exec-1:200" {
		t.Fatalf("cursorless: %+v", r)
	}
	for _, c := range []struct {
		after          string
		items          int
		more, capped   bool
		cursor, lastTx string
	}{
		{"exec-1:200", 0, false, true, "exec-1:200", ""},
		{"exec-1:150", 50, false, true, "exec-1:200", "row 199"},
		{"exec-1:50", 100, true, false, "exec-1:150", "row 149"},
	} {
		_, body, _ := t5Get(t, long, t5Tail+"?after="+c.after)
		r := t5Decode(t, body)
		var x t5Capped
		_ = jsonUnmarshal(body, &x)
		if r.Reset || len(r.Items) != c.items || r.More != c.more || x.Capped != c.capped || r.Cursor != c.cursor {
			t.Errorf("after %s: items %d more %v capped %v cursor %q reset %v; want %d %v %v %q", c.after, len(r.Items), r.More, x.Capped, r.Cursor, r.Reset, c.items, c.more, c.capped, c.cursor)
			continue
		}
		if c.lastTx != "" && r.Items[len(r.Items)-1].T != c.lastTx {
			t.Errorf("after %s: last row %q", c.after, r.Items[len(r.Items)-1].T)
		}
		if strings.Contains(body, "row 200") {
			t.Errorf("after %s: a row past the page's cap was sent", c.after)
		}
	}
	// the text budget is a cap too: 150 rows of 1000 bytes do not fit, under the row cap
	big := newTrSource(t5Model(trRunOf(1, t5Rows(150, func(int) string { return strings.Repeat("x", 1000) })...)))
	_, body, _ = t5Get(t, big, t5Tail)
	cur := t5Decode(t, body).Cursor
	_, body, _ = t5Get(t, big, t5Tail+"?after="+cur)
	var x t5Capped
	_ = jsonUnmarshal(body, &x)
	if r := t5Decode(t, body); !x.Capped || len(r.Items) != 0 || r.Reset {
		t.Errorf("over the text budget at %s: %s", cur, body)
	}
	// a run within the caps is never capped
	_, body, _ = t5Get(t, newTrSource(t5TwoRuns()), t5Tail+"?after=exec-2:3")
	if strings.Contains(body, "capped") {
		t.Errorf("a short run says capped: %s", body)
	}
	// a newer run that is itself over the cap: the header and the first rows, then capped at its end
	two := newTrSource(t5Model(trRunOf(1, prose("one")), trRunOf(2, t5Rows(250, func(i int) string { return fmt.Sprintf("r2 %d", i) })...)))
	_, body, _ = t5Get(t, two, t5Tail+"?after=exec-1:1")
	x = t5Capped{}
	_ = jsonUnmarshal(body, &x)
	if r := t5Decode(t, body); r.Run == nil || len(r.Items) != 100 || !r.More || x.Capped {
		t.Errorf("newer long run, first answer: %s", body[:min(len(body), 300)])
	}
}

// #1386 finding 2 = #1387 P3-2(a): a row count past a PREVIOUS run is a crafted or stale cursor: reset, no row.
func TestT5RowsPastAPreviousRunAreAnsweredReset(t *testing.T) {
	for _, after := range []string{"exec-1:3", "exec-1:99"} {
		_, body, _ := t5Get(t, newTrSource(t5TwoRuns()), t5Tail+"?after="+after)
		if r := t5Decode(t, body); !r.Reset || len(r.Items) != 0 || r.Run != nil || r.Cursor != "" {
			t.Errorf("after %s: %s", after, body)
		}
	}
}

// #1387 P3-2(c): runs present but a model that is not ok is reset, nothing else.
func TestT5ANotOKModelWithRunsIsReset(t *testing.T) {
	for _, st := range []string{TranscriptNotReadable, TranscriptEmpty} {
		m := t5TwoRuns()
		m.State = st
		_, body, _ := t5Get(t, newTrSource(m), t5Tail+"?after=exec-2:1")
		if r := t5Decode(t, body); !r.Reset || len(r.Items) != 0 || strings.Contains(body, "run two") {
			t.Errorf("state %s: %s", st, body)
		}
	}
}

// t5Two is two sessions with their own histories.
type t5Two struct {
	*trSource
	models map[string]TranscriptModel
}

func (s *t5Two) TranscriptModel(_ context.Context, _, id string) (TranscriptModel, error) {
	return s.models[id], nil
}

// #1387 P3-2(b): the one-second cache never answers one session with another's: the key holds the session id.
func TestT5TheTailCacheIsPerSession(t *testing.T) {
	src := &t5Two{trSource: newTrSource(TranscriptModel{}), models: map[string]TranscriptModel{
		trSession:          t5Model(trRunOf(1, prose("A one"), prose("A two"))),
		"claudecode-other": t5Model(TranscriptRun{ExecutionID: "other-9", State: "completed", Prompt: "p", Items: []TranscriptItem{prose("B one")}}),
	}}
	h := v2Handler(src)
	other := "/api/state/session/claudecode/claudecode-other/transcript/tail"
	for _, q := range []string{"", "?after=exec-1:1"} {
		_, a, _ := t5Serve(h, t5Tail+q)
		_, b, _ := t5Serve(h, other+strings.Replace(q, "exec-1:1", "other-9:0", 1))
		ra, rb := t5Decode(t, a), t5Decode(t, b)
		if strings.HasPrefix(rb.Cursor, "exec-") || strings.Contains(b, "A one") || strings.Contains(b, "A two") {
			t.Errorf("query %q: session B answered with A's: %s", q, b)
		}
		if !strings.HasPrefix(ra.Cursor, "exec-1:") || !strings.HasPrefix(rb.Cursor, "other-9:") {
			t.Errorf("query %q: cursors %q %q", q, ra.Cursor, rb.Cursor)
		}
	}
}

func jsonUnmarshal(body string, v any) error { return json.Unmarshal([]byte(body), v) }
