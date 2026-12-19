package dashboard

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// ADR-041 T1 (D86 item 1): the console's transcript page, GET /session/<harness>/<id>/transcript. The model comes from the Bridge's own history store ONLY (Q1); this file
// turns it into an escaped page. A tool row carries a name and, for a file tool, a path: never a command and never an output (Q6, invariant 8). Thinking is never read (Q3).
// Everything a model string holds is cleaned, redacted (the page's rules plus an e-mail rule, Q2), capped and then escaped by the template. Filters and search (view, q) are T3,
// the run strip T2, the right rail T4, live follow T5: none is here.

// The states of a TranscriptModel.
const (
	TranscriptOK          = "ok"
	TranscriptEmpty       = "empty"        // the session is listed and its history holds no run
	TranscriptNotReadable = "not_readable" // the page cannot show it; Reason says why in one closed word
)

// The closed reasons of TranscriptNotReadable.
const (
	ReasonTerminalRun = "terminal_run" // a session run in a terminal: Cirak holds no history of it (Q1b is T7)
	ReasonUnreadable  = "unreadable"   // the history store could not be read
)

// The kinds of a TranscriptItem.
const (
	ItemProse         = "prose"          // an assistant text block of the main thread (or of a record that states no thread)
	ItemTool          = "tool"           // one tool call of the main thread: Tool, and Path for a file tool
	ItemSubagent      = "subagent"       // the collapsed tool calls and text of one subagent thread: Count of them
	ItemUnknownThread = "unknown_thread" // tool calls of records written before the thread id was kept: Count of them, never drawn as the main thread's
)

// TranscriptItem is one entry of a run, in order. Text and Path are raw (the page cleans, redacts and caps them). A tool call's input is NOT a field: the page cannot show what
// the model does not carry.
type TranscriptItem struct {
	Kind  string
	At    time.Time
	Text  string // ItemProse
	Tool  string // ItemTool
	Path  string // ItemTool of a file tool only
	Count int    // ItemSubagent, ItemUnknownThread
}

// TranscriptRun is one Cirak run (a turn of the history store): the create bootstrap or one send_prompt.
type TranscriptRun struct {
	ExecutionID string
	State       string // the turn_end state word; "" while the turn has no turn_end
	Started     time.Time
	Ended       time.Time // zero while the turn has no turn_end
	CostUSD     float64   // 0: not reported
	Denials     int       // permission_denials, the COUNT (the entry shape is UNVERIFIED in T0)
	Prompt      string
	Principal   string // who sent it (the Bridge's principal word), never a key
	KeyHash     string // the idempotency-key hash PREFIX, never the key
	Items       []TranscriptItem
}

// TranscriptModel is the whole read of one session. Runs are in order, oldest first.
type TranscriptModel struct {
	State  string
	Reason string
	// Partial is set when the store read stopped at its byte bound and older history was left out: Runs are the newest ones read.
	Partial bool
	Runs    []TranscriptRun
}

// TranscriptModelSource is an optional capability of a Source, read-only and separate from Source (like ClaudeTranscriptSource), so the proof that the dashboard cannot
// mutate is unchanged. ErrNotFound for a session the dashboard does not list (the page then answers like any unknown session).
type TranscriptModelSource interface {
	TranscriptModel(ctx context.Context, harness, id string) (TranscriptModel, error)
}

// transcriptSegment is the path word of the page under a session.
const transcriptSegment = "transcript"

// fileTools are the tools whose row may show a path (ADR-041 section 2.3).
var fileTools = map[string]bool{"Read": true, "Edit": true, "Write": true}

const (
	trKeepRuns     = 3     // the last runs shown in full; older ones are one line
	trMaxItems     = 200   // tool rows (every item counts) shown per run
	trMaxRunBytes  = 65536 // text shown per run: prompt, prose and tool-row summaries
	trMaxProse     = 8192  // runes of one prose block or prompt
	trMaxPath      = 512
	trMaxRuns      = 500 // runs read into one page
	trMaxToolName  = 64
	trMaxWordRunes = 64
)

// emailRule is the e-mail rule of D86 Q2: an address is masked on this page (best effort, like every rule).
var emailRule = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)

// cleanTranscriptText makes untrusted text safe to show: invalid UTF-8, NUL and other control characters (but not newline and tab) and the bidirectional and zero-width
// format characters become U+FFFD. HTML escaping is the template's job and is done after this.
func cleanTranscriptText(s string) string {
	s = strings.ToValidUTF8(s, "�")
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return r
		case r == '\r':
			return '\n'
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0):
			return utf8.RuneError
		case r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x2069, r >= 0x2060 && r <= 0x2064, r == 0x180e, r >= 0xfe00 && r <= 0xfe0f, r >= 0xe0000 && r <= 0xe007f, r == 0x200b, r == 0x200c, r == 0x200d, r == 0x200e, r == 0x200f, r == 0x061c, r == 0xfeff, r == 0x2028, r == 0x2029:
			return utf8.RuneError
		}
		return r
	}, s)
}

// transcriptText is the one path a model string takes to the page: clean, redact (the dashboard's rules, then the e-mail rule), cap. The page's template escapes it last.
func (d *dash) transcriptText(s string, maxRunes int) (text string, redacted bool) {
	s = cleanTranscriptText(s)
	s, n := d.red.Redact(s)
	m := 0
	s = emailRule.ReplaceAllStringFunc(s, func(string) string { m++; return redactedText })
	return truncRunes(s, maxRunes), n+m > 0
}

// ---- the view ---------------------------------------------------------------------------------------------------

type trItem struct {
	Prose, Tool, Path, Label bool
	Text, Name, PathText     string
	Note                     string
	At, AtISO                string
}

type trRun struct {
	N                 int
	Anchor            string
	Collapsed         bool
	OnlyHref          string // the ?run=<n> link of a collapsed run
	State, StateText  string
	Started, StartedI string
	Duration, Cost    string
	Denials           string
	Source            string // "Claude Chat via CIRAK_MCP": the principal and the key-hash prefix
	Prompt            string
	Items             []trItem
	More              string
}

type trView struct {
	Harness, ID                string
	BackHref                   string
	TimelineHref               string
	AllHref                    string // set on a single-run view: the link back to every run
	State                      string
	Empty, NotReadable, Single bool
	ReasonText                 string
	Runs                       []trRun
	Older                      string
	Note                       string
	Partial                    string
}

// transcriptHref is the page's own path, built from escaped segments.
func transcriptHref(harness, id string) string {
	h := sessionHref(harness, id)
	if h == "" {
		return ""
	}
	return h + "/transcript"
}

func (d *dash) transcriptPage(w http.ResponseWriter, r *http.Request, harness, id string) {
	src, ok := d.src.(TranscriptModelSource)
	if !ok || harness != harnessClaudeCode {
		http.Error(w, notFoundText, http.StatusNotFound)
		return
	}
	only := 0
	if v := r.URL.Query().Get("run"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || len(v) > 3 {
			http.Error(w, notFoundText, http.StatusNotFound)
			return
		}
		only = n
	}
	ctx, cancel := context.WithTimeout(r.Context(), requestBound)
	defer cancel()
	m, err := src.TranscriptModel(ctx, harness, id)
	switch {
	case errors.Is(err, ErrNotFound):
		http.Error(w, notFoundText, http.StatusNotFound)
		return
	case err != nil:
		w.Header().Set("Retry-After", "5")
		http.Error(w, unavailableText, http.StatusServiceUnavailable)
		return
	}
	if only > len(m.Runs) || (only > 0 && only <= len(m.Runs)-trMaxRuns) { // beyond the last run, or a run the page trimmed away
		http.Error(w, notFoundText, http.StatusNotFound)
		return
	}
	v := d.transcriptView(m, harness, id, only)
	p := page{Title: "Transcript " + truncRunes(id, 128) + " - Cirak", Active: "sessions", Transcript: v}
	d.render(ctx, w, http.StatusOK, p)
}

func (d *dash) transcriptView(m TranscriptModel, harness, id string, only int) *trView {
	v := &trView{Harness: harness, ID: truncRunes(id, 128), BackHref: sessionHref(harness, id), TimelineHref: timelineHref(harness, id), State: m.State}
	switch m.State {
	case TranscriptNotReadable:
		v.NotReadable = true
		switch m.Reason {
		case ReasonTerminalRun:
			v.ReasonText = "This session was run in a terminal, not by Cirak, so Cirak holds no record of its conversation. The full transcript view is for sessions Cirak runs."
		default:
			v.ReasonText = "The history of this session could not be read."
		}
		return v
	case TranscriptEmpty:
		v.Empty = true
		return v
	case TranscriptOK:
	default: // a state outside the closed set is shown as not readable, never guessed
		v.NotReadable = true
		v.ReasonText = "The history of this session could not be read."
		return v
	}
	runs := m.Runs
	if len(runs) == 0 {
		v.Empty = true
		return v
	}
	if len(runs) > trMaxRuns {
		runs = runs[len(runs)-trMaxRuns:]
	}
	offset := len(m.Runs) - len(runs) // run numbers stay the source's
	base := transcriptHref(harness, id)
	if only > 0 {
		v.Single = true
		v.AllHref = base
	}
	for i, r := range runs {
		n := offset + i + 1
		full := only == n || (only == 0 && i >= len(runs)-trKeepRuns)
		if only > 0 && only != n {
			continue
		}
		v.Runs = append(v.Runs, d.transcriptRun(r, n, full, base))
	}
	if only == 0 && len(runs) > trKeepRuns {
		v.Older = plural(len(runs)-trKeepRuns, "older run", "older runs") + " collapsed to one line each"
	}
	if m.Partial {
		v.Partial = "Older history was not read (the stored history is larger than the read bound). Run numbers are relative to the history that was read, so a run keeps its number only while no older history is added or dropped."
	}
	v.Note = "Tool calls show the tool name and, for Read, Edit and Write, the path. Commands and tool output are not in this page. Tool outcomes and token counts are not recorded. Masking is best effort."
	return v
}

func (d *dash) transcriptRun(r TranscriptRun, n int, full bool, base string) trRun {
	state := ""
	if r.State != "" {
		state = normExecutionState(r.State)
	}
	out := trRun{N: n, Anchor: "run-" + strconv.Itoa(n), Collapsed: !full, State: state, StateText: state}
	if state == "" {
		out.StateText = "open"
	}
	out.Started, out.StartedI = fmtTime(r.Started), isoTime(r.Started)
	out.Duration = "-"
	if !r.Started.IsZero() && !r.Ended.IsZero() && !r.Ended.Before(r.Started) {
		out.Duration = durationText(r.Ended.Sub(r.Started))
	}
	out.Cost = "-"
	if r.CostUSD > 0 {
		out.Cost = "$" + strconv.FormatFloat(r.CostUSD, 'f', 4, 64)
	}
	if r.Denials > 0 {
		out.Denials = "denied ×" + strconv.Itoa(r.Denials)
	}
	if base != "" {
		out.OnlyHref = base + "?" + url.Values{"run": {strconv.Itoa(n)}}.Encode()
	}
	if !full {
		return out
	}
	budget := trMaxRunBytes
	take := func(s string, max int) (string, bool) {
		if budget <= 0 {
			return "", false
		}
		t, _ := d.transcriptText(s, max)
		if len(t) > budget {
			t = strings.ToValidUTF8(t[:budget], "") + "…"
		}
		budget -= len(t)
		return t, true
	}
	src := "source not recorded"
	if pw, _ := d.transcriptText(r.Principal, trMaxWordRunes); pw != "" {
		src = "sent by " + pw
		if kh, _ := d.transcriptText(r.KeyHash, 16); kh != "" {
			src += ", key hash " + kh
		}
	}
	out.Source = src
	out.Prompt, _ = take(r.Prompt, trMaxProse)
	shown := 0
	for _, it := range r.Items {
		if shown >= trMaxItems || budget <= 0 {
			out.More = plural(len(r.Items)-shown, "more entry", "more entries") + " not shown"
			break
		}
		row := trItem{At: fmtTime(it.At), AtISO: isoTime(it.At)}
		switch it.Kind {
		case ItemProse:
			row.Prose = true
			row.Text, _ = take(it.Text, trMaxProse)
		case ItemTool:
			row.Tool = true
			row.Name, _ = take(it.Tool, trMaxToolName)
			if fileTools[it.Tool] && it.Path != "" {
				row.PathText, _ = take(it.Path, trMaxPath)
			}
		case ItemSubagent:
			row.Label = true
			row.Note = "subagent thread collapsed: " + plural(clampItemCount(it.Count), "entry", "entries") + " not shown"
		case ItemUnknownThread:
			row.Label = true
			row.Note = "unknown thread: " + plural(clampItemCount(it.Count), "tool call", "tool calls") + " recorded before the thread was kept, not shown"
		default:
			continue
		}
		out.Items = append(out.Items, row)
		shown++
	}
	return out
}

func clampItemCount(n int) int {
	switch {
	case n < 0:
		return 0
	case n > 1000000:
		return 1000000
	}
	return n
}
