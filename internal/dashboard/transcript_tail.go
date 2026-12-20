package dashboard

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
)

// ADR-041 T5: follow live. The transcript page's JSON tail, GET /api/state/session/{harness}/{id}/transcript/tail?after=<execution_id>:<rows>, in the
// shape of ADR-040 section 4.2 (polling with a cursor, no stream; ADR-040 S1 is not accepted, so the route is this ADR's own). It answers the rows of
// the LATEST run after the cursor, built by the page's own path (transcriptRun: clean, redact, the e-mail rule, the caps; a tool row carries its
// name, a file tool's path and the per-item links, never an input or an output, invariant 8). At most trTailMax rows a response; the rest on the next
// poll. A newer run comes with its header, and "skip" when rows between the cursor and it were never sent; "capped" when the follower has the
// last row the page can show of a run that has more. A cursor the history does not match (an
// unknown run, a row count past its run, a malformed value) is answered "reset" and nothing else: a stale or crafted cursor never brings content at or
// before it. The model is read through the dashboard's one-second single-flight cache (d.model): one source read a second per cursor, an ETag on
// the body and 304 when unchanged; every response is no-store (the shell).

const (
	trTailSegment = "tail"
	trTailMax     = 100 // rows of one response (ADR-040 section 4.2's proposal)
)

type trTailItem struct {
	K string `json:"k"`           // p: prose, t: tool, l: a note
	T string `json:"t,omitempty"` // the text of a prose row or a note
	N string `json:"n,omitempty"` // the tool name
	P string `json:"p,omitempty"` // the path of a file tool
	I string `json:"i,omitempty"` // the per-item input link
	O string `json:"o,omitempty"` // the per-item output link
}

type trTailRun struct {
	N      int    `json:"n"`
	State  string `json:"state"`
	Prompt string `json:"prompt"`
	Source string `json:"source"`
}

type trTail struct {
	Cursor string       `json:"cursor"`
	Run    *trTailRun   `json:"run,omitempty"`
	Items  []trTailItem `json:"items"`
	More   bool         `json:"more,omitempty"`
	Skip   bool         `json:"skip,omitempty"`
	Reset  bool         `json:"reset,omitempty"`
	// Capped: the follower has every row the page can show of the latest run, and the run has more (the page's cap of trMaxItems rows or its text
	// budget, "N more entries not shown"): nothing past it will ever come, so the script says so and stops (review #1386 P2-1).
	Capped bool `json:"capped,omitempty"`
}

// trTailCursorMax bounds the cursor kept in the cache key; the gate passes only the item shape, which is shorter.
const trTailCursorMax = 160

// parseTailCursor reads "<execution_id>:<rows>": the transcript item's shape (trPartItem), the row count from 0.
func parseTailCursor(v string) (execution string, rows int, ok bool) {
	m := trPartItem.FindStringSubmatch(v)
	if m == nil {
		return "", 0, false
	}
	n, err := strconv.Atoi(m[2])
	if err != nil || n < 0 {
		return "", 0, false
	}
	return m[1], n, true
}

// tailCursor is the cursor after the first rows rows of a run, or "" when its execution id cannot make one (the page then does not follow).
func tailCursor(execution string, rows int) string {
	c := execution + ":" + strconv.Itoa(rows)
	if _, _, ok := parseTailCursor(c); !ok {
		return ""
	}
	return c
}

func tailHref(harness, id string) string {
	return statePrefix + harness + "/" + id + "/" + transcriptSegment + "/" + trTailSegment
}

func (d *dash) transcriptTail(w http.ResponseWriter, r *http.Request, harness, id string) {
	src, ok := d.src.(TranscriptModelSource)
	if !ok || harness != harnessClaudeCode {
		writeJSONError(w, ErrNotFound)
		return
	}
	q := r.URL.Query()
	has, after := q.Has("after"), q.Get("after")
	if len(after) > trTailCursorMax {
		after = "\x00" // malformed: answered reset, and the cache key stays bounded
	}
	key := "state\x00tail\x00" + harness + "\x00" + id + "\x00" + strconv.FormatBool(has) + "\x00" + after
	m, err := d.model(r.Context(), key, func(c context.Context) ([]byte, error) {
		tm, err := src.TranscriptModel(c, harness, id)
		if err != nil {
			return nil, err
		}
		return json.Marshal(d.buildTail(tm, harness, id, has, after))
	})
	if err != nil {
		writeJSONError(w, err)
		return
	}
	writeModel(w, r, m)
}

func (d *dash) buildTail(m TranscriptModel, harness, id string, has bool, after string) trTail {
	reset := trTail{Reset: true, Items: []trTailItem{}}
	if m.State != TranscriptOK || len(m.Runs) == 0 {
		return reset
	}
	runs := m.Runs
	if len(runs) > trMaxRuns {
		runs = runs[len(runs)-trMaxRuns:]
	}
	offset := len(m.Runs) - len(runs) // run numbers stay the page's
	last := len(runs) - 1
	base := transcriptHref(harness, id)
	all := trFilter{View: trViewAll}
	tr := d.transcriptRun(runs[last], offset+last+1, true, base, all)
	if !has { // no cursor (or one the gate dropped): where the history ends, nothing else
		return trTail{Cursor: tailCursor(runs[last].ExecutionID, len(tr.Items)), Items: []trTailItem{}}
	}
	exec, k, ok := parseTailCursor(after)
	if !ok {
		return reset
	}
	ci := -1
	for i := range runs {
		if runs[i].ExecutionID == exec {
			ci = i // the last match: an execution id is one run
		}
	}
	if ci < 0 {
		return reset
	}
	out := trTail{Items: []trTailItem{}}
	start := k
	if ci == last {
		if k > len(tr.Items) {
			return reset
		}
	} else {
		prev := d.transcriptRun(runs[ci], offset+ci+1, true, base, all)
		if k > len(prev.Items) {
			return reset
		}
		out.Skip = ci != last-1 || k < len(prev.Items)
		out.Run = &trTailRun{N: tr.N, State: tr.StateText, Prompt: tr.Prompt, Source: tr.Source}
		start = 0
	}
	end := min(start+trTailMax, len(tr.Items))
	for _, it := range tr.Items[start:end] {
		out.Items = append(out.Items, tailItem(it))
	}
	out.More = end < len(tr.Items)
	out.Capped = !out.More && tr.More != ""
	out.Cursor = tailCursor(runs[last].ExecutionID, end)
	if out.Cursor == "" {
		return reset
	}
	return out
}

func tailItem(it trItem) trTailItem {
	switch {
	case it.Prose:
		return trTailItem{K: "p", T: it.Text}
	case it.Tool:
		return trTailItem{K: "t", N: it.Name, P: it.PathText, I: it.InputHref, O: it.OutputHref}
	default:
		return trTailItem{K: "l", T: it.Note}
	}
}
