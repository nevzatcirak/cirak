package dashboard

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

// ADR-041 T5 (task #1374): follow live. The transcript's JSON tail GET /api/state/session/{harness}/{id}/transcript/tail?after=<execution_id>:<rows>
// answers the rows of the LATEST run after the cursor, through the same rendering path as the page (clean, redact, cap; never a tool input or output),
// at most trTailMax rows a response, with a run header when a newer run started; a cursor the history no longer matches is answered "reset" and nothing
// else, so a stale or crafted cursor never brings older content.

const t5Tail = "/api/state/session/claudecode/" + trSession + "/transcript/tail"

type t5Item struct {
	K string `json:"k"`
	T string `json:"t"`
	N string `json:"n"`
	P string `json:"p"`
	I string `json:"i"`
	O string `json:"o"`
}

type t5Resp struct {
	Cursor string `json:"cursor"`
	Run    *struct {
		N      int    `json:"n"`
		State  string `json:"state"`
		Prompt string `json:"prompt"`
		Source string `json:"source"`
	} `json:"run"`
	Items []t5Item `json:"items"`
	More  bool     `json:"more"`
	Skip  bool     `json:"skip"`
	Reset bool     `json:"reset"`
}

func t5Get(t *testing.T, src Source, target string, hdr ...string) (int, string, http.Header) {
	t.Helper()
	return t5Serve(v2Handler(src), target, hdr...)
}

func t5Serve(h http.Handler, target string, hdr ...string) (int, string, http.Header) {
	req := httptest.NewRequest(http.MethodGet, target, nil)
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code, rec.Body.String(), rec.Header()
}

func t5Decode(t *testing.T, body string) t5Resp {
	t.Helper()
	var r t5Resp
	if err := json.Unmarshal([]byte(body), &r); err != nil {
		t.Fatalf("not the tail's JSON: %v\n%s", err, body)
	}
	return r
}

func t5Model(runs ...TranscriptRun) TranscriptModel {
	return TranscriptModel{State: TranscriptOK, Runs: runs}
}

func t5Tool(name, path string, seq int64) TranscriptItem {
	it := tool(name, path)
	it.Seq = seq
	return it
}

func t5TwoRuns() TranscriptModel {
	return t5Model(
		trRunOf(1, prose("OLD-RUN-ONE first"), prose("OLD-RUN-ONE second")),
		trRunOf(2, prose("run two opens"), t5Tool("Bash", "", 7), prose("run two goes on")),
	)
}

func TestT5TailAnswersOnlyTheRowsAfterTheCursor(t *testing.T) {
	code, body, _ := t5Get(t, newTrSource(t5TwoRuns()), t5Tail+"?after=exec-2:1")
	if code != http.StatusOK {
		t.Fatalf("status %d: %s", code, body)
	}
	r := t5Decode(t, body)
	if r.Cursor != "exec-2:3" || r.Run != nil || r.Reset || r.Skip || r.More {
		t.Fatalf("cursor %q run %v reset %v skip %v more %v", r.Cursor, r.Run, r.Reset, r.Skip, r.More)
	}
	if len(r.Items) != 2 || r.Items[0].K != "t" || r.Items[0].N != "Bash" || r.Items[1].K != "p" || r.Items[1].T != "run two goes on" {
		t.Fatalf("items %+v", r.Items)
	}
	base := "/session/claudecode/" + trSession + "/transcript/output/exec-2:7/"
	if r.Items[0].I != base+"input" || r.Items[0].O != base+"output" {
		t.Errorf("tool row links %q %q", r.Items[0].I, r.Items[0].O)
	}
	for _, old := range []string{"OLD-RUN-ONE", "run two opens", "prompt 1", "prompt 2"} {
		if strings.Contains(body, old) {
			t.Errorf("the tail carries %q, which is at or before the cursor", old)
		}
	}
	// at the end: nothing new, the same cursor
	_, body, _ = t5Get(t, newTrSource(t5TwoRuns()), t5Tail+"?after=exec-2:3")
	if r := t5Decode(t, body); r.Cursor != "exec-2:3" || len(r.Items) != 0 || r.Reset || r.Run != nil {
		t.Errorf("at the end: %+v", r)
	}
}

func TestT5TailBringsANewRunWithItsHeader(t *testing.T) {
	_, body, _ := t5Get(t, newTrSource(t5TwoRuns()), t5Tail+"?after=exec-1:2")
	r := t5Decode(t, body)
	if r.Run == nil || r.Run.N != 2 || r.Run.Prompt != "prompt 2" || r.Run.State == "" || !strings.Contains(r.Run.Source, "operator") || r.Skip || r.Reset {
		t.Fatalf("new run: %+v run %+v", r, r.Run)
	}
	if r.Cursor != "exec-2:3" || len(r.Items) != 3 || r.Items[0].T != "run two opens" {
		t.Fatalf("new run items %+v cursor %q", r.Items, r.Cursor)
	}
	if strings.Contains(body, "OLD-RUN-ONE") || strings.Contains(body, "prompt 1") {
		t.Error("the tail carries the cursor's own (older) run")
	}
	// rows of the cursor's run that were never shown, or a run skipped in between: the tail says so (skip) and still carries only the latest run
	for _, c := range []struct {
		m     TranscriptModel
		after string
	}{
		{t5TwoRuns(), "exec-1:1"},
		{t5Model(trRunOf(1, prose("OLD-RUN-ONE a")), trRunOf(2, prose("OLD-RUN-TWO b")), trRunOf(3, prose("run three"))), "exec-1:1"},
	} {
		_, body, _ := t5Get(t, newTrSource(c.m), t5Tail+"?after="+c.after)
		r := t5Decode(t, body)
		if !r.Skip || r.Run == nil || r.Reset {
			t.Errorf("after=%s: skip %v run %v reset %v", c.after, r.Skip, r.Run, r.Reset)
		}
		if strings.Contains(body, "OLD-RUN-ONE") || strings.Contains(body, "OLD-RUN-TWO") {
			t.Errorf("after=%s: older rows in the tail: %s", c.after, body)
		}
	}
}

// A stale or crafted cursor is answered "reset" with no row and no run: never older content.
func TestT5StaleCursorIsAnsweredWithoutContent(t *testing.T) {
	for _, after := range []string{"exec-2:4", "exec-2:999999999", "exec-99:0", "nope:0", "exec-2:x", "exec-2", "exec-2:1:1", "../x:1", ""} {
		code, body, _ := t5Get(t, newTrSource(t5TwoRuns()), t5Tail+"?after="+after)
		if code != http.StatusOK {
			t.Fatalf("after=%q: status %d", after, code)
		}
		r := t5Decode(t, body)
		if len(r.Items) != 0 || r.Run != nil {
			t.Errorf("after=%q: content in a stale answer: %s", after, body)
		}
		for _, s := range []string{"OLD-RUN-ONE", "run two", "prompt"} {
			if strings.Contains(body, s) {
				t.Errorf("after=%q: %q in a stale answer", after, s)
			}
		}
		if !r.Reset {
			t.Errorf("after=%q: not reset: %s", after, body)
		}
	}
	// no cursor at all (the gate dropped a bad one): the current cursor, nothing else
	_, body, _ := t5Get(t, newTrSource(t5TwoRuns()), t5Tail)
	if r := t5Decode(t, body); r.Cursor != "exec-2:3" || len(r.Items) != 0 || r.Run != nil || r.Reset {
		t.Errorf("no cursor: %s", body)
	}
	// a history that is not readable or empty: reset, nothing else
	for _, m := range []TranscriptModel{{State: TranscriptNotReadable, Reason: ReasonUnreadable}, {State: TranscriptEmpty}} {
		_, body, _ := t5Get(t, newTrSource(m), t5Tail+"?after=exec-2:1")
		if r := t5Decode(t, body); !r.Reset || len(r.Items) != 0 || r.Cursor != "" {
			t.Errorf("state %s: %s", m.State, body)
		}
	}
}

// The rows go through the page's path: redaction, the e-mail rule, the prose cap, no tool input or output, a closed key set; at most trTailMax a
// response, the rest on the next poll.
func TestT5TailRowsAreThePageRowsBoundedAndRedacted(t *testing.T) {
	var items []TranscriptItem
	items = append(items, prose("key ghp_"+strings.Repeat("A", 30)+" mail someone@example.org <script>alert(1)</script>"), t5Tool("Read", "/srv/x/a.go", 3), t5Tool("Bash", "rm -rf /", 4))
	for i := 0; i < 150; i++ {
		items = append(items, prose(fmt.Sprintf("row %03d", i)))
	}
	src := newTrSource(t5Model(trRunOf(1, items...)))
	_, body, _ := t5Get(t, src, t5Tail+"?after=exec-1:0")
	r := t5Decode(t, body)
	if len(r.Items) != trTailMax || !r.More || r.Cursor != fmt.Sprintf("exec-1:%d", trTailMax) {
		t.Fatalf("first page: %d items more %v cursor %q", len(r.Items), r.More, r.Cursor)
	}
	if strings.Contains(body, "ghp_") || strings.Contains(body, "someone@example.org") || !strings.Contains(r.Items[0].T, redactedText) {
		t.Errorf("not redacted: %q", r.Items[0].T)
	}
	if strings.Contains(body, "<script>") {
		t.Error("raw markup in the JSON body")
	}
	if r.Items[1].N != "Read" || r.Items[1].P != "/srv/x/a.go" || r.Items[2].N != "Bash" || r.Items[2].P != "" || strings.Contains(body, "rm -rf") {
		t.Errorf("tool rows: %+v %+v", r.Items[1], r.Items[2])
	}
	var raw struct {
		Items []map[string]any `json:"items"`
	}
	_ = json.Unmarshal([]byte(body), &raw)
	for _, it := range raw.Items {
		for k := range it {
			if !strings.Contains("k t n p i o", k) || len(k) != 1 {
				t.Errorf("a key outside the closed set: %q", k)
			}
		}
	}
	_, body, _ = t5Get(t, src, t5Tail+"?after="+r.Cursor)
	r2 := t5Decode(t, body)
	if len(r2.Items) != 153-trTailMax || r2.More || r2.Cursor != "exec-1:153" {
		t.Errorf("second page: %d items more %v cursor %q", len(r2.Items), r2.More, r2.Cursor)
	}
	// the run's own caps (trMaxItems rows) still hold: a run past them adds nothing after the cap
	var many []TranscriptItem
	for i := 0; i < trMaxItems+50; i++ {
		many = append(many, prose("p"))
	}
	_, body, _ = t5Get(t, newTrSource(t5Model(trRunOf(1, many...))), fmt.Sprintf("%s?after=exec-1:%d", t5Tail, trMaxItems))
	if r := t5Decode(t, body); len(r.Items) != 0 || r.Reset {
		t.Errorf("past the run cap: %d items reset %v", len(r.Items), r.Reset)
	}
}

// 304 when unchanged, no-store, JSON, one source read a second for the same cursor (single-flight), GET and HEAD only, claudecode only.
func TestT5TailIsCachedConditionalAndReadOnly(t *testing.T) {
	src := newTrSource(t5TwoRuns())
	hd := v2Handler(src) // one dashboard: its cache is the single-flight
	code, _, h := t5Serve(hd, t5Tail+"?after=exec-2:3")
	etag := h.Get("ETag")
	if code != http.StatusOK || etag == "" || h.Get("Cache-Control") != "no-store" || !strings.HasPrefix(h.Get("Content-Type"), "application/json") {
		t.Fatalf("status %d etag %q cache %q type %q", code, etag, h.Get("Cache-Control"), h.Get("Content-Type"))
	}
	if code, body, _ := t5Serve(hd, t5Tail+"?after=exec-2:3", "If-None-Match", etag); code != http.StatusNotModified || body != "" {
		t.Errorf("unchanged: status %d body %q", code, body)
	}
	if src.calls != 1 {
		t.Errorf("%d source reads for two polls within a second", src.calls)
	}
	if code, _, _ := t5Serve(hd, t5Tail+"?after=exec-2:1", "If-None-Match", etag); code != http.StatusOK {
		t.Errorf("a different answer under the old tag: %d", code)
	}
	for _, m := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		rec := httptest.NewRecorder()
		v2Handler(src).ServeHTTP(rec, httptest.NewRequest(m, t5Tail, nil))
		if rec.Code == http.StatusOK {
			t.Errorf("%s answered 200", m)
		}
	}
	for _, p := range []string{
		"/api/state/session/opencode/" + trSession + "/transcript/tail",
		"/api/state/session/claudecode/" + trSession + "/transcript/tails",
		"/api/state/session/claudecode/" + trSession + "/transcript",
		"/api/state/session/claudecode/" + trSession + "/transcript/tail/x",
	} {
		if code, _, _ := t5Get(t, src, p); code != http.StatusNotFound {
			t.Errorf("%s: %d, want 404", p, code)
		}
	}
	// a Source without the transcript capability: 404
	if code, _, _ := t5Get(t, &fakeSource{}, t5Tail); code != http.StatusNotFound {
		t.Errorf("without the capability: %d", code)
	}
}

var t5LiveAttr = regexp.MustCompile(`aria-live="([a-z]+)"`)

// The page: only the unfiltered, every-run page follows; it carries the tail and the cursor of its own last rendered row, the list the script appends
// to, and exactly ONE polite live region; the script is loaded on that page only.
func TestT5PageCarriesTheFollowHooksOnlyWhenUnfiltered(t *testing.T) {
	src := newTrSource(t5TwoRuns())
	_, body, _ := trGet(t, src, trPage)
	for _, want := range []string{`id="tr-live"`, `data-tail="` + t5Tail + `"`, `data-after="exec-2:3"`, `id="tr-live-items"`, `id="tr-live-runs"`, `<script src="/dashboard-transcript.js"></script>`} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %s", want)
		}
	}
	lives := t5LiveAttr.FindAllStringSubmatch(body, -1)
	if len(lives) != 1 || lives[0][1] != "polite" || !strings.Contains(body, `id="tr-live-say"`) {
		t.Errorf("live regions %v, want exactly one polite", lives)
	}
	if strings.Count(body, `id="tr-live-items"`) != 1 {
		t.Error("the appended list is not exactly the last run's")
	}
	for _, q := range []string{"?view=tools", "?view=problems", "?q=run", "?run=1", "?run=2"} {
		_, body, _ := trGet(t, src, trPage+q)
		if strings.Contains(body, "data-tail") || strings.Contains(body, "dashboard-transcript.js") || strings.Contains(body, "aria-live") {
			t.Errorf("%s: a filtered page follows", q)
		}
	}
	for _, m := range []TranscriptModel{{State: TranscriptNotReadable, Reason: ReasonUnreadable}, {State: TranscriptEmpty}} {
		_, body, _ := trGet(t, newTrSource(m), trPage)
		if strings.Contains(body, "data-tail") || strings.Contains(body, "dashboard-transcript.js") {
			t.Errorf("state %s follows", m.State)
		}
	}
	if (page{}).Scripts()[0] != "/"+scriptCore {
		t.Error("the core is not first")
	}
}
