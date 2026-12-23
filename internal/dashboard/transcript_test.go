package dashboard

import (
	"context"
	"fmt"
	"net/http"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"
)

// ADR-041 T1: the transcript model and page. Fake trees and fake models only.

const trSession = "claudecode-4e59c1bd"

// trSource is a fakeSource that also serves a TranscriptModel.
type trSource struct {
	*fakeSource
	model TranscriptModel
	err   error
	calls int
}

func (s *trSource) TranscriptModel(_ context.Context, harness, id string) (TranscriptModel, error) {
	s.calls++
	return s.model, s.err
}

func newTrSource(m TranscriptModel) *trSource {
	claude := Session{Harness: "claudecode", ID: trSession, Title: "Docs", Root: "/srv/demo/work/site/docs", State: "idle", LastActivity: v2Now.Add(-time.Hour)}
	return &trSource{fakeSource: &fakeSource{rows: []Session{claude}, details: map[string]SessionDetail{"claudecode/" + trSession: {Session: claude}}}, model: m}
}

func trGet(t *testing.T, src Source, target string) (int, string, http.Header) {
	t.Helper()
	return v2Get(t, v2Handler(src), target)
}

func trRunOf(n int, items ...TranscriptItem) TranscriptRun {
	at := v2Now.Add(-time.Duration(100-n) * time.Minute)
	return TranscriptRun{ExecutionID: fmt.Sprintf("exec-%d", n), State: "completed", Started: at, Ended: at.Add(41 * time.Second), CostUSD: 0.0123, Prompt: fmt.Sprintf("prompt %d", n),
		Principal: "operator", KeyHash: "ab12cd34", Items: items}
}

func prose(s string) TranscriptItem { return TranscriptItem{Kind: ItemProse, Text: s, At: v2Now} }
func tool(name, path string) TranscriptItem {
	return TranscriptItem{Kind: ItemTool, Tool: name, Path: path, At: v2Now}
}

// The model interface is one read-only method, separate from Source (ADR-023 T11 proof unchanged).
func TestTranscriptModelSourceIsAOneMethodReader(t *testing.T) {
	typ := reflect.TypeOf((*TranscriptModelSource)(nil)).Elem()
	if typ.NumMethod() != 1 || typ.Method(0).Name != "TranscriptModel" {
		t.Fatalf("TranscriptModelSource methods: %d", typ.NumMethod())
	}
	if _, ok := reflect.TypeOf((*Source)(nil)).Elem().MethodByName("TranscriptModel"); ok {
		t.Fatal("Source gained a TranscriptModel method")
	}
	if _, ok := Source(&fakeSource{}).(TranscriptModelSource); ok {
		t.Fatal("the plain fake source implements the capability")
	}
}

func TestTranscriptPageOKGolden(t *testing.T) {
	src := newTrSource(TranscriptModel{State: TranscriptOK, Runs: []TranscriptRun{
		trRunOf(1, prose("hello **there**"), tool("Read", "/r/a.go"), tool("Bash", "/should/not/show"),
			TranscriptItem{Kind: ItemSubagent, Count: 3}, TranscriptItem{Kind: ItemUnknownThread, Count: 2}),
	}})
	code, body, _ := trGet(t, src, "/session/claudecode/"+trSession+"/transcript")
	if code != http.StatusOK {
		t.Fatalf("GET = %d", code)
	}
	sec := between(t, body, `<section class="transcript cards"`, `</aside>`)
	for _, want := range []string{
		`<h1 id="h-main">Docs</h1>`,
		`<h2 id="run-1-h">Run 1</h2>`,
		`<span class="chip chip--ok">completed</span>`,
		`duration 41 s`, `cost $0.0123`,
		`Prompt, sent by operator, key hash ab12cd34`,
		`<div class="msg-text tr-md"><p>prompt 1</p></div>`,
		`<div class="msg-text tr-md"><p>hello <strong>there</strong></p></div>`,
		`<li class="tr-tool"><span class="badge">Read</span> <code>/r/a.go</code> <span class="tr-outcome label">outcome not recorded</span></li>`,
		`<li class="tr-tool"><span class="badge">Bash</span> <span class="tr-outcome label">outcome not recorded</span></li>`,
		`subagent thread collapsed: 3 entries not shown`,
		`unknown thread: 2 tool calls recorded before the thread was kept, not shown`,
		`Commands and tool output are not in this page.`,
		`href="/session/claudecode/` + trSession + `/timeline"`,
	} {
		if !strings.Contains(sec, want) {
			t.Errorf("the page lacks %q:\n%s", want, sec)
		}
	}
	if strings.Contains(body, "/should/not/show") {
		t.Errorf("a path of a non-file tool reached the page")
	}
}

func TestTranscriptPageStates(t *testing.T) {
	for _, c := range []struct {
		name  string
		model TranscriptModel
		want  []string
		not   string
	}{
		{"empty", TranscriptModel{State: TranscriptEmpty}, []string{`<h2>Empty</h2>`, `recorded no run`}, "Run 1"},
		{"no runs is empty", TranscriptModel{State: TranscriptOK}, []string{`<h2>Empty</h2>`}, "Run 1"},
		{"terminal", TranscriptModel{State: TranscriptNotReadable, Reason: ReasonTerminalRun}, []string{`<h2>Not readable</h2>`, `run in a terminal`}, "Run 1"},
		{"unreadable", TranscriptModel{State: TranscriptNotReadable, Reason: ReasonUnreadable}, []string{`<h2>Not readable</h2>`, `could not be read`}, "Run 1"},
		{"a state outside the set is not readable", TranscriptModel{State: "<b>x</b>", Runs: []TranscriptRun{trRunOf(1)}}, []string{`<h2>Not readable</h2>`}, "Run 1"},
	} {
		code, body, _ := trGet(t, newTrSource(c.model), "/session/claudecode/"+trSession+"/transcript")
		if code != http.StatusOK {
			t.Fatalf("%s: %d", c.name, code)
		}
		for _, w := range c.want {
			if !strings.Contains(body, w) {
				t.Errorf("%s lacks %q", c.name, w)
			}
		}
		if strings.Contains(body, c.not) || strings.Contains(body, "&lt;b&gt;x") {
			t.Errorf("%s shows runs or the raw state", c.name)
		}
	}
}

// Every element is escaped, cleaned, redacted and capped.
func TestTranscriptHostileStrings(t *testing.T) {
	hostile := []string{`<script>alert(1)</script>`, `"><img src=x onerror=alert(1)>`, `javascript:alert(1)`, "bidi \u202eevil\u202c here", "nul\x00byte", "ctl\x07\x1b[31m"}
	var items []TranscriptItem
	for _, h := range hostile {
		items = append(items, prose(h), tool(h, h))
	}
	items = append(items, prose(strings.Repeat("A", 100000)))
	run := trRunOf(1, items...)
	run.Prompt, run.Principal = hostile[0]+hostile[3], hostile[1]
	run.State = "<script>"
	code, body, _ := trGet(t, newTrSource(TranscriptModel{State: TranscriptOK, Runs: []TranscriptRun{run}}), "/session/claudecode/"+trSession+"/transcript")
	if code != http.StatusOK {
		t.Fatalf("GET = %d", code)
	}
	sec := between(t, body, `<section class="transcript cards"`, `</aside>`)
	for _, bad := range []string{"<script>alert", `"><img`, "<img src=x", "\u202e", "\u202c", "\x00", "\x07", "\x1b", strings.Repeat("A", trMaxProse+10), "<script>"} {
		if strings.Contains(sec, bad) {
			t.Errorf("the page holds %q", bad)
		}
	}
	for _, good := range []string{`&lt;script&gt;alert(1)&lt;/script&gt;`, `&#34;&gt;&lt;img src=x onerror=alert(1)&gt;`, `javascript:alert(1)`, "\uFFFD"} {
		if !strings.Contains(sec, good) {
			t.Errorf("the page lacks the escaped %q", good)
		}
	}
	if strings.Contains(sec, "href=\"javascript") {
		t.Errorf("a text became a link")
	}
	// the page's own links (the header, the run strip and the four filter links) are outside the transcript column; no transcript text is ever a link
	col := sec[strings.Index(sec, `<div class="tr-main">`):]
	col = col[:strings.Index(col, `<aside`)]
	if n := strings.Count(strings.ToLower(col), "<a ") - strings.Count(col, `<a class="tr-filter"`); n > 0 {
		t.Errorf("more links than the page's own: %d", n)
	}
}

func TestTranscriptRedactionAndEmailRule(t *testing.T) {
	run := trRunOf(1, prose("token "+plantedGhp+" mail Jane.Doe+x@Example.co.uk end"), tool("Read", "/home/u/"+plantedGhp), tool("Write", "/r/mail-me@example.org.txt"))
	run.Prompt = "use " + plantedGhp + " and a@b.io"
	_, body, _ := trGet(t, newTrSource(TranscriptModel{State: TranscriptOK, Runs: []TranscriptRun{run}}), "/session/claudecode/"+trSession+"/transcript")
	for _, secret := range []string{plantedGhp, "Jane.Doe", "example.co.uk", "a@b.io", "mail-me@example.org"} {
		if strings.Contains(body, secret) {
			t.Errorf("%q reached the page", secret)
		}
	}
	if !strings.Contains(body, "[redacted]") {
		t.Errorf("no redaction mark")
	}
}

// A tool row is a name and, for a file tool only, a path: no input, no command, no output (invariant 8, Q6).
func TestTranscriptToolRowsCarryNoCommandOrOutput(t *testing.T) {
	for _, f := range reflect.VisibleFields(reflect.TypeOf(TranscriptItem{})) {
		for _, bad := range []string{"input", "command", "output", "result", "content", "thinking"} {
			if strings.Contains(strings.ToLower(f.Name), bad) {
				t.Errorf("TranscriptItem has a %s field", f.Name)
			}
		}
	}
	items := []TranscriptItem{tool("Bash", "curl -u user:pw https://x"), tool("Grep", "/etc/passwd"), tool("WebFetch", "https://user:tok@host/"), tool("Read", "/r/ok.go"), tool("Edit", "/r/e.go"), tool("Write", "/r/w.go")}
	_, body, _ := trGet(t, newTrSource(TranscriptModel{State: TranscriptOK, Runs: []TranscriptRun{trRunOf(1, items...)}}), "/session/claudecode/"+trSession+"/transcript")
	for _, bad := range []string{"curl", "/etc/passwd", "user:tok", "user:pw"} {
		if strings.Contains(body, bad) {
			t.Errorf("a non-file tool's field %q reached the page", bad)
		}
	}
	for _, ok := range []string{"/r/ok.go", "/r/e.go", "/r/w.go"} {
		if !strings.Contains(body, ok) {
			t.Errorf("file tool path %q missing", ok)
		}
	}
}

func TestTranscriptOlderRunsCollapseAndOpenByLink(t *testing.T) {
	var runs []TranscriptRun
	for i := 1; i <= 6; i++ {
		runs = append(runs, trRunOf(i, prose(fmt.Sprintf("body of run %d", i))))
	}
	src := newTrSource(TranscriptModel{State: TranscriptOK, Runs: runs})
	_, body, _ := trGet(t, src, "/session/claudecode/"+trSession+"/transcript")
	for i := 1; i <= 3; i++ {
		if strings.Contains(body, fmt.Sprintf("body of run %d", i)) || strings.Contains(body, fmt.Sprintf("prompt %d<", i)) {
			t.Errorf("older run %d body is in the page", i)
		}
		if !strings.Contains(body, fmt.Sprintf(`Run %d:`, i)) || !strings.Contains(body, fmt.Sprintf(`/transcript?run=%d"`, i)) {
			t.Errorf("older run %d line or link missing", i)
		}
	}
	for i := 4; i <= 6; i++ {
		if !strings.Contains(body, fmt.Sprintf("body of run %d", i)) {
			t.Errorf("recent run %d body missing", i)
		}
	}
	if !strings.Contains(body, `<details class="tr-older"><summary>Runs 1-3 · 2 min 03 s · $0.04</summary>`) {
		t.Errorf("no one-line group of the older runs:\n%s", between(t, body, `class="tr-main"`, `<section class="card tr-run"`))
	}
	code, one, _ := trGet(t, src, "/session/claudecode/"+trSession+"/transcript?run=2")
	if code != http.StatusOK || !strings.Contains(one, "body of run 2") || strings.Contains(one, "body of run 5") || !strings.Contains(one, "All runs") {
		t.Errorf("?run=2: %d", code)
	}
	for _, bad := range []string{"?run=7", "?run=0", "?run=x", "?run=1000"} {
		if code, _, _ := trGet(t, src, "/session/claudecode/"+trSession+"/transcript"+bad); code != http.StatusNotFound {
			t.Errorf("%s = %d", bad, code)
		}
	}
}

func TestTranscriptCaps(t *testing.T) {
	var items []TranscriptItem
	for i := 0; i < trMaxItems+50; i++ {
		items = append(items, tool("Read", fmt.Sprintf("/r/f%03d", i)))
	}
	_, body, _ := trGet(t, newTrSource(TranscriptModel{State: TranscriptOK, Runs: []TranscriptRun{trRunOf(1, items...)}}), "/session/claudecode/"+trSession+"/transcript")
	if n := strings.Count(body, `class="tr-tool"`); n != trMaxItems {
		t.Errorf("tool rows = %d, want %d", n, trMaxItems)
	}
	if !strings.Contains(body, "50 more entries not shown") {
		t.Errorf("no more-note")
	}
	// the 64 KiB text budget
	var big []TranscriptItem
	for i := 0; i < 40; i++ {
		big = append(big, prose(strings.Repeat("x", trMaxProse)))
	}
	_, body, _ = trGet(t, newTrSource(TranscriptModel{State: TranscriptOK, Runs: []TranscriptRun{trRunOf(1, big...)}}), "/session/claudecode/"+trSession+"/transcript")
	if got := strings.Count(body, "x"); got > trMaxRunBytes+2000 {
		t.Errorf("run text = %d bytes, over the budget", got)
	}
	if !strings.Contains(body, "not shown") {
		t.Errorf("no budget note")
	}
}

func TestTranscriptRouteRefusals(t *testing.T) {
	src := newTrSource(TranscriptModel{State: TranscriptOK, Runs: []TranscriptRun{trRunOf(1)}})
	for target, want := range map[string]int{
		"/session/claudecode/" + trSession + "/transcript":        200,
		"/session/claudecode/" + trSession + "/transcript/":       404,
		"/session/claudecode/" + trSession + "/transcript/x":      404,
		"/session/opencode/ses_demo0001/transcript":               404,
		"/session/claudecode/bad%20id/transcript":                 404,
		"/session/claudecode/" + trSession + "/transcript/output": 404,
	} {
		if code, _, _ := trGet(t, src, target); code != want {
			t.Errorf("%s = %d, want %d", target, code, want)
		}
	}
	// a session the source does not list answers 404 with the unknown-session body; a source error is 503; no capability is 404
	nf := newTrSource(TranscriptModel{})
	nf.err = ErrNotFound
	code, body, _ := trGet(t, nf, "/session/claudecode/"+trSession+"/transcript")
	_, unknown, _ := trGet(t, newTrSource(TranscriptModel{}), "/session/claudecode/claudecode-ffffffff/x")
	_ = unknown
	if code != http.StatusNotFound || strings.TrimSpace(body) != notFoundText {
		t.Errorf("not found: %d %q", code, body)
	}
	bad := newTrSource(TranscriptModel{})
	bad.err = fmt.Errorf("boom secret")
	code, body, h := trGet(t, bad, "/session/claudecode/"+trSession+"/transcript")
	if code != http.StatusServiceUnavailable || h.Get("Retry-After") == "" || strings.Contains(body, "boom") {
		t.Errorf("source error: %d %q", code, body)
	}
	if code, _, _ := trGet(t, newTrSource(TranscriptModel{}).fakeSource, "/session/claudecode/"+trSession+"/transcript"); code != http.StatusNotFound {
		t.Errorf("no capability = %d", code)
	}
	// GET only
	rec := serve(v2Handler(src), http.MethodPost, "/session/claudecode/"+trSession+"/transcript", "")
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST = %d", rec.Code)
	}
}

var styleAttr = regexp.MustCompile(`(?i)\sstyle\s*=`)
var onAttr = regexp.MustCompile(`(?i)\son[a-z]+\s*=`)

func TestTranscriptResponseHeadersAndNoStyleOrScript(t *testing.T) {
	run := trRunOf(1, prose("x"), tool("Read", "/r/a"))
	run.Denials = 2
	code, body, h := trGet(t, newTrSource(TranscriptModel{State: TranscriptOK, Runs: []TranscriptRun{run}}), "/session/claudecode/"+trSession+"/transcript")
	if code != 200 {
		t.Fatal(code)
	}
	if h.Get("Content-Security-Policy") != contentSecurityPolicy || h.Get("Cache-Control") != "no-store" || h.Get("X-Frame-Options") != "DENY" || h.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("headers: %v", h)
	}
	sec := between(t, body, `<section class="transcript cards"`, `</aside>`)
	if styleAttr.MatchString(sec) || onAttr.MatchString(sec) || strings.Contains(sec, "<script") || strings.Contains(sec, "http://") || strings.Contains(sec, "https://") {
		t.Errorf("style attribute, handler, script or external URL in the transcript section:\n%s", sec)
	}
	if !strings.Contains(sec, "denied ×2") {
		t.Errorf("the denial count is not shown by label")
	}
	if strings.Contains(sec, "denied tool") {
		t.Errorf("a denied tool row is drawn although its shape is UNVERIFIED")
	}
}

// The detail page links to the transcript only when the source can serve it.
func TestDetailPageLinksToTheTranscriptOnlyWithTheCapability(t *testing.T) {
	_, with, _ := trGet(t, newTrSource(TranscriptModel{}), "/session/claudecode/"+trSession+"/details") // task #1455: the session URL IS the transcript page; the details page links to it
	if !strings.Contains(with, `href="/session/claudecode/`+trSession+`/transcript">Transcript</a>`) {
		t.Errorf("no transcript link")
	}
	_, without, _ := trGet(t, newTrSource(TranscriptModel{}).fakeSource, "/session/claudecode/"+trSession)
	if strings.Contains(without, "/transcript") {
		t.Errorf("a transcript link without the capability")
	}
}

func TestCleanTranscriptText(t *testing.T) {
	for in, want := range map[string]string{
		"a\x00b": "a\uFFFDb", "a\tb\nc": "a\tb\nc", "a\r\nb": "a\n\nb", "x\u202ey": "x\uFFFDy", "\u200bz": "\uFFFDz", "bad\xffutf": "bad\uFFFDutf", "\u0085": "\uFFFD",
	} {
		if got := cleanTranscriptText(in); got != want {
			t.Errorf("%q -> %q, want %q", in, got, want)
		}
	}
}

// F1 (review #1341): a partial read says so, and run numbers are relative to what was read.
func TestTranscriptPartialHistoryIsSaidOnThePage(t *testing.T) {
	m := TranscriptModel{State: TranscriptOK, Partial: true, Runs: []TranscriptRun{trRunOf(1, prose("newest"))}}
	_, body, _ := trGet(t, newTrSource(m), "/session/claudecode/"+trSession+"/transcript")
	if !strings.Contains(body, "Older history was not read") || !strings.Contains(body, "relative to the history that was read") {
		t.Errorf("a partial read is not said")
	}
	m.Partial = false
	_, body, _ = trGet(t, newTrSource(m), "/session/claudecode/"+trSession+"/transcript")
	if strings.Contains(body, "Older history was not read") {
		t.Errorf("the partial note is shown for a complete read")
	}
}

// F5: with more than trMaxRuns runs the page keeps the source's numbers (the newest run keeps its number, the trimmed ones are 404).
func TestTranscriptRunNumbersSurviveTrimming(t *testing.T) {
	var runs []TranscriptRun
	total := trMaxRuns + 5
	for i := 1; i <= total; i++ {
		runs = append(runs, trRunOf(i, prose(fmt.Sprintf("body-of-run-%d-end", i))))
	}
	src := newTrSource(TranscriptModel{State: TranscriptOK, Runs: runs})
	_, body, _ := trGet(t, src, "/session/claudecode/"+trSession+"/transcript")
	for _, want := range []string{fmt.Sprintf("<h2 id=\"run-%d-h\">Run %d</h2>", total, total), fmt.Sprintf("body-of-run-%d-end", total), fmt.Sprintf("Run %d:", total-trKeepRuns),
		fmt.Sprintf("/transcript?run=%d\"", total-trKeepRuns), "Run 6:", "/transcript?run=6\""} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	if strings.Contains(body, "Run 1:") || strings.Contains(body, "Run 5:") || strings.Contains(body, "?run=5\"") {
		t.Errorf("a trimmed run is listed")
	}
	code, one, _ := trGet(t, src, fmt.Sprintf("/session/claudecode/%s/transcript?run=%d", trSession, 6))
	if code != 200 || !strings.Contains(one, "body-of-run-6-end") || strings.Contains(one, "body-of-run-7-end") {
		t.Errorf("?run=6: %d", code)
	}
	for _, n := range []int{1, 5} {
		if code, _, _ := trGet(t, src, fmt.Sprintf("/session/claudecode/%s/transcript?run=%d", trSession, n)); code != http.StatusNotFound {
			t.Errorf("?run=%d (trimmed) = %d", n, code)
		}
	}
}

// F6: invisible format characters are replaced like the bidi ones.
func TestCleanTranscriptTextStripsInvisibleFormatCharacters(t *testing.T) {
	var rs []rune
	for r := rune(0x2060); r <= 0x2064; r++ {
		rs = append(rs, r)
	}
	rs = append(rs, 0x180e)
	for r := rune(0xfe00); r <= 0xfe0f; r++ {
		rs = append(rs, r)
	}
	for r := rune(0xe0000); r <= 0xe007f; r += 7 {
		rs = append(rs, r)
	}
	rs = append(rs, 0xe0041, 0xe007f, 0xe0000)
	for _, r := range rs {
		if got := cleanTranscriptText("a" + string(r) + "b"); got != "a\uFFFDb" {
			t.Errorf("U+%04X survived: %q", r, got)
		}
	}
	if got := cleanTranscriptText("plain text é 日本"); got != "plain text é 日本" {
		t.Errorf("ordinary text changed: %q", got)
	}
}

// P3 roll-up (#1393), review #1351 N1: the 500-run trim is said (the runs before the first listed one are neither listed nor silently gone), and a complete page says nothing of it.
func TestTranscriptSaysWhenEarlierRunsAreNotListed(t *testing.T) {
	var runs []TranscriptRun
	for i := 1; i <= trMaxRuns+5; i++ {
		runs = append(runs, trRunOf(i, prose(fmt.Sprintf("body-of-run-%d-end", i))))
	}
	_, body, _ := trGet(t, newTrSource(TranscriptModel{State: TranscriptOK, Runs: runs}), "/session/claudecode/"+trSession+"/transcript")
	if !strings.Contains(body, "5 earlier runs are not listed (the page shows at most 500)") {
		t.Errorf("the trim is not said")
	}
	_, body, _ = trGet(t, newTrSource(TranscriptModel{State: TranscriptOK, Runs: runs[:trMaxRuns]}), "/session/claudecode/"+trSession+"/transcript")
	if strings.Contains(body, "earlier runs are not listed") {
		t.Errorf("a complete page says runs are missing")
	}
}

// Review #1351 N3: blank-looking characters beyond the first list are replaced too: the soft hyphen, the Hangul fillers, the braille blank and the variation selector supplement.
func TestCleanTranscriptTextStripsMoreBlankCharacters(t *testing.T) {
	for _, r := range []rune{0x00ad, 0x115f, 0x1160, 0x3164, 0xffa0, 0x2800, 0xe0100, 0xe01ef} {
		if got := cleanTranscriptText("a" + string(r) + "b"); got != "a\uFFFDb" {
			t.Errorf("U+%04X survived: %q", r, got)
		}
	}
	for _, r := range []rune{0x00ac, 0x00ae, 0x1161, 0x2801, 0xe01f0, 'é', '漢'} { // neighbours stay
		if got := cleanTranscriptText("a" + string(r) + "b"); got != "a"+string(r)+"b" {
			t.Errorf("U+%04X was replaced: %q", r, got)
		}
	}
}

func TestTranscriptTrimNoteSingular(t *testing.T) {
	var runs []TranscriptRun
	for i := 1; i <= trMaxRuns+1; i++ {
		runs = append(runs, trRunOf(i, prose("x")))
	}
	_, body, _ := trGet(t, newTrSource(TranscriptModel{State: TranscriptOK, Runs: runs}), "/session/claudecode/"+trSession+"/transcript")
	if !strings.Contains(body, "1 earlier run is not listed") {
		t.Error("singular wording")
	}
}
