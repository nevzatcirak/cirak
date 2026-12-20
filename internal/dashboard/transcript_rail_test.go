package dashboard

import (
	"fmt"
	"net/http"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

// ADR-041 T4 (section 2.5): the right rail of the transcript page. Tokens only where T0 observed them (it did not: "not recorded"), tool counts, the session's changes
// (paths and +/- counts, never a patch) and the start evidence of a run (closed words and counts). Escaped, capped, no new route, no script.

func railBody(t *testing.T, m TranscriptModel, q string) string {
	t.Helper()
	code, body, _ := trGet(t, newTrSource(m), "/session/claudecode/"+trSession+"/transcript"+q)
	if code != http.StatusOK {
		t.Fatalf("GET = %d", code)
	}
	i := strings.Index(body, `<aside class="tr-rail"`)
	if i < 0 {
		t.Fatalf("no rail in the page:\n%s", body)
	}
	j := strings.Index(body[i:], `</aside>`)
	if j < 0 {
		t.Fatal("rail not closed")
	}
	return body[i : i+j]
}

func goodEvidence() *StartEvidenceModel {
	return &StartEvidenceModel{Mode: "dontAsk", ModeOK: true, Login: "none", LoginOK: true, CwdOK: true, SessionOK: true, VersionOK: true, ListsKnown: true, ExtensionsChecked: true, Plugins: 2, MCP: 1, Tools: 9, ToolsOK: true, OK: true}
}

func railModel() TranscriptModel {
	r1 := trRunOf(1, prose("a"), tool("Read", "/r/a.go"))
	r2 := trRunOf(2, prose("b"))
	r2.Evidence = goodEvidence()
	return TranscriptModel{State: TranscriptOK, Runs: []TranscriptRun{r1, r2},
		ToolCounts:    []ToolCount{{Name: "Read", Count: 5}, {Name: "Bash", Count: 2}},
		SubagentCalls: 3, UnknownThreadCalls: 1,
		UnattributedEdits: 2,
		Changes:           []FileChange{{Path: "/r/a.go", Edits: 2, Added: 12, Removed: 3}, {Path: "/r/new.go", Writes: 1, Added: 40}, {Path: "/r/cut.go", Edits: 1, Unreadable: 1}}}
}

func TestRailTokensAreNotRecordedBecauseT0DidNotObserveThem(t *testing.T) {
	rail := railBody(t, railModel(), "")
	if !strings.Contains(rail, "Tokens: not recorded") {
		t.Errorf("tokens line missing:\n%s", rail)
	}
	for _, bad := range []string{"cache", "input tokens", "output tokens"} {
		if strings.Contains(rail, bad) {
			t.Errorf("the rail shows a token split (%q) that no source observed", bad)
		}
	}
	// the model has no token field at all
	if _, ok := reflectField(TranscriptRun{}, "Tokens"); ok {
		t.Error("TranscriptRun carries tokens")
	}
}

func TestRailShowsToolCountsAndTheThreadsNotCounted(t *testing.T) {
	rail := railBody(t, railModel(), "")
	for _, want := range []string{`<h2 id="rail-h">Session at a glance</h2>`, "Read ×5", "Bash ×2", "3 tool calls in subagent threads", "1 tool call of an unknown thread"} {
		if !strings.Contains(rail, want) {
			t.Errorf("rail lacks %q:\n%s", want, rail)
		}
	}
	if strings.Index(rail, "Read ×5") > strings.Index(rail, "Bash ×2") {
		t.Error("tool counts are not in the model's order")
	}
}

func TestRailShowsTheChangesAsCountsAndPathsOnly(t *testing.T) {
	rail := railBody(t, railModel(), "")
	for _, want := range []string{"<code>/r/a.go</code>", "+12 −3", "2 edits", "<code>/r/new.go</code>", "+40", "1 write", "<code>/r/cut.go</code>", "1 edit not counted", "2 edit calls could not be counted (their input was cut or unreadable)"} {
		if !strings.Contains(rail, want) {
			t.Errorf("rail lacks %q:\n%s", want, rail)
		}
	}
	// a bar is text, never a style attribute
	if strings.Contains(rail, "style=") || strings.Contains(rail, "<script") || strings.Contains(rail, "<svg") {
		t.Errorf("the rail carries a style, script or picture:\n%s", rail)
	}
	if !strings.Contains(rail, `aria-hidden="true"`) {
		t.Error("the +/- bar is not hidden from a screen reader (the counts are its text)")
	}
}

func TestRailCapsTheChangesAndSaysHowManyAreLeftOut(t *testing.T) {
	m := railModel()
	m.Changes = nil
	for i := 0; i < 80; i++ {
		m.Changes = append(m.Changes, FileChange{Path: fmt.Sprintf("/r/f%03d.go", i), Edits: 1, Added: 1})
	}
	m.ChangesMore = 7
	rail := railBody(t, m, "")
	if n := strings.Count(rail, "<code>/r/f"); n != maxRailFiles {
		t.Errorf("%d files shown, want the cap %d", n, maxRailFiles)
	}
	if !strings.Contains(rail, fmt.Sprintf("%d more files not shown", 80-maxRailFiles+7)) {
		t.Errorf("the left-out files are not counted:\n%s", rail)
	}
}

func TestRailEscapesEverythingAndRedactsPaths(t *testing.T) {
	m := railModel()
	m.ToolCounts = []ToolCount{{Name: `<img src=x onerror=1>`, Count: 2}}
	m.Changes = []FileChange{{Path: `"><script>alert(1)</script>/tmp/a@b.example.com`, Edits: 1, Added: 1},
		{Path: "/home/u/.config/tok=ghp_abcdefghijklmnopqrstuvwxyz0123456789", Edits: 1, Added: 1}, {Path: "/r/\u202ebidi\u2060x", Edits: 1, Added: 1}}
	rail := railBody(t, m, "")
	for _, bad := range []string{"<img", "<script", "a@b.example.com", "ghp_abcdef", "\u202e", "\u2060"} {
		if strings.Contains(rail, bad) {
			t.Errorf("the rail shows %q:\n%s", bad, rail)
		}
	}
	if !strings.Contains(rail, "&lt;img") || !strings.Contains(rail, "[redacted]") {
		t.Errorf("not escaped or redacted:\n%s", rail)
	}
	// negative and huge numbers are clamped, never printed raw
	m.ToolCounts = []ToolCount{{Name: "Read", Count: -4}, {Name: "Bash", Count: 1 << 40}}
	m.SubagentCalls, m.UnknownThreadCalls = -1, 1<<40
	m.Changes = []FileChange{{Path: "/r/a", Edits: -2, Added: -5, Removed: 1 << 40}}
	rail = railBody(t, m, "")
	if strings.Contains(rail, "-4") || strings.Contains(rail, "1099511627776") || strings.Contains(rail, "-5") {
		t.Errorf("an unclamped number:\n%s", rail)
	}
}

func TestRailStartEvidenceOfTheLatestRunInClosedWords(t *testing.T) {
	rail := railBody(t, railModel(), "")
	for _, want := range []string{"Start evidence, run 2", "Permission mode: dontAsk (as expected)", "Login: none (as expected)", "Plugins: 2 seen, 0 outside the approved set",
		"MCP servers: 1 seen, 0 outside the approved set, 0 denied", "Tools: 9 seen (as expected)"} {
		if !strings.Contains(rail, want) {
			t.Errorf("rail lacks %q:\n%s", want, rail)
		}
	}
	// ?run=1 shows run 1, which has none recorded
	rail = railBody(t, railModel(), "?run=1")
	if !strings.Contains(rail, "Start evidence, run 1") || !strings.Contains(rail, "not recorded for this run") {
		t.Errorf("run 1:\n%s", rail)
	}
}

// An unapproved plugin is never shown as approved; a wrong fact is never shown as expected; unknown lists are "not recorded".
func TestRailEvidenceNeverFlattersTheRun(t *testing.T) {
	m := railModel()
	ev := goodEvidence()
	ev.PluginsUnapproved, ev.MCPUnapproved, ev.MCPDenied = 1, 1, 1
	ev.Mode, ev.ModeOK, ev.LoginOK, ev.Login, ev.ToolsOK, ev.OK = "bypassPermissions", false, false, "other", false, false
	m.Runs[1].Evidence = ev
	rail := railBody(t, m, "")
	for _, want := range []string{"Plugins: 2 seen, 1 outside the approved set", "MCP servers: 1 seen, 1 outside the approved set, 1 denied", "Permission mode: bypassPermissions (not as expected)", "Login: other (not as expected)", "Tools: 9 seen (not as expected)"} {
		if !strings.Contains(rail, want) {
			t.Errorf("rail lacks %q:\n%s", want, rail)
		}
	}
	for _, bad := range []string{"0 outside the approved set", "(as expected)"} {
		if strings.Contains(rail, bad) {
			t.Errorf("a refused run is flattered (%q):\n%s", bad, rail)
		}
	}
	ev2 := goodEvidence()
	ev2.ListsKnown, ev2.Plugins, ev2.MCP = false, 0, 0
	m.Runs[1].Evidence = ev2
	rail = railBody(t, m, "")
	if !strings.Contains(rail, "Plugins and MCP servers: not recorded") || strings.Contains(rail, "0 seen") {
		t.Errorf("unknown lists are shown as zero:\n%s", rail)
	}
	ev3 := goodEvidence()
	ev3.ExtensionsChecked = false
	m.Runs[1].Evidence = ev3
	rail = railBody(t, m, "")
	if !strings.Contains(rail, "approved set not in use (account extensions off)") {
		t.Errorf("opt-in off not said:\n%s", rail)
	}
}

func TestRailWordsOutsideTheClosedSetAreNotShown(t *testing.T) {
	m := railModel()
	ev := goodEvidence()
	ev.Mode, ev.Login = `<b>SECRET-MODE</b>`, `SECRET-LOGIN`
	m.Runs[1].Evidence = ev
	rail := railBody(t, m, "")
	if strings.Contains(rail, "SECRET") || strings.Contains(rail, "<b>") {
		t.Errorf("an unknown word is shown:\n%s", rail)
	}
	if !strings.Contains(rail, "Permission mode: other") {
		t.Errorf("an unknown mode is not 'other':\n%s", rail)
	}
}

func TestRailIsOnTheSamePageWithNoNewRouteOrScript(t *testing.T) {
	code, body, h := trGet(t, newTrSource(railModel()), "/session/claudecode/"+trSession+"/transcript")
	if code != 200 {
		t.Fatalf("%d", code)
	}
	_, base, _ := trGet(t, newTrSource(TranscriptModel{State: TranscriptEmpty}), "/session/claudecode/"+trSession+"/transcript")
	// T5 (follow live) loads its script on a followable page and the empty page does not follow: discount it, so the count is the rail's alone.
	follow := `<script src="/` + scriptTranscript + `"`
	if !strings.Contains(body, follow) || strings.Contains(base, follow) {
		t.Errorf("the follow-live script is not where T5 puts it")
	}
	if n, want := strings.Count(body, `<script`)-strings.Count(body, follow), strings.Count(base, `<script`); n != want || !strings.Contains(body, `<script src="/dashboard.js">`) {
		t.Errorf("the page loads %d scripts besides follow-live, a page without a rail loads %d: the rail adds none", n, want)
	}
	if strings.Contains(body, " style=") {
		t.Error("a style attribute")
	}
	if !strings.Contains(h.Get("Content-Security-Policy"), "script-src 'self'") {
		t.Errorf("CSP changed: %q", h.Get("Content-Security-Policy"))
	}
	for _, r := range Routes(NullSource{}) {
		if strings.Contains(r.Path, "rail") {
			t.Errorf("a rail route %q", r.Path)
		}
	}
}

func TestRailAfterTheRunsAndOnlyForAReadablePage(t *testing.T) {
	_, body, _ := trGet(t, newTrSource(railModel()), "/session/claudecode/"+trSession+"/transcript")
	if strings.Index(body, `<aside class="tr-rail"`) < strings.Index(body, `id="run-2"`) {
		t.Error("the rail comes before the runs (the page order is header, strip, transcript, rail: section 2.7)")
	}
	for _, m := range []TranscriptModel{{State: TranscriptEmpty}, {State: TranscriptNotReadable, Reason: ReasonUnreadable}} {
		_, b, _ := trGet(t, newTrSource(m), "/session/claudecode/"+trSession+"/transcript")
		if strings.Contains(b, `class="tr-rail"`) {
			t.Errorf("a rail on a page with nothing to read (%s)", m.State)
		}
	}
}

var _ = regexp.MustCompile

func reflectField(v any, name string) (any, bool) {
	rv := reflect.ValueOf(v)
	f := rv.FieldByName(name)
	return f, f.IsValid()
}

func TestTheADRRecordsTheRailAsBuilt(t *testing.T) {
	b, err := os.ReadFile("../../docs/adr/ADR-041-console-transcript-view.md")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	i := strings.Index(s, "## As built: T4")
	if i < 0 {
		t.Fatal("ADR-041 has no 'As built: T4' section")
	}
	for _, want := range []string{"Tokens", "not recorded", "start evidence", "closed", "DESIGN-QUESTION", "file_path", "old_string"} {
		if !strings.Contains(s[i:], want) {
			t.Errorf("As built: T4 lacks %q", want)
		}
	}
}

func TestTheADRRecordsTheReviewFixesOfTheRail(t *testing.T) {
	b, err := os.ReadFile("../../docs/adr/ADR-041-console-transcript-view.md")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	i := strings.Index(s, "Review fixes of #1389")
	if i < 0 {
		t.Fatal("ADR-041 has no 'Review fixes of #1389' paragraph")
	}
	for _, want := range []string{"every init check held", "start evidence failed", "cwd_ok", "session_ok", "version_ok", "unreadable Write", "subagent", "partial"} {
		if !strings.Contains(strings.ToLower(s[i:]), strings.ToLower(want)) {
			t.Errorf("the paragraph lacks %q", want)
		}
	}
}

// Review #1389 P2-1: a refused init is never shown as clean evidence. One explicit line says every init check held, or that the start evidence failed and which closed checks did.
func TestRailSaysWhenTheStartEvidenceFailedAndWhichCheck(t *testing.T) {
	cases := map[string]struct {
		mutate func(*StartEvidenceModel)
		want   []string
	}{
		"only the directory":   {func(e *StartEvidenceModel) { e.CwdOK, e.OK = false, false }, []string{"directory"}},
		"only the session id":  {func(e *StartEvidenceModel) { e.SessionOK, e.OK = false, false }, []string{"session id"}},
		"only the version":     {func(e *StartEvidenceModel) { e.VersionOK, e.OK = false, false }, []string{"CLI version"}},
		"mode and login":       {func(e *StartEvidenceModel) { e.ModeOK, e.LoginOK, e.OK = false, false, false }, []string{"permission mode", "login"}},
		"the tool set":         {func(e *StartEvidenceModel) { e.ToolsOK, e.OK = false, false }, []string{"tool set"}},
		"an unapproved plugin": {func(e *StartEvidenceModel) { e.PluginsUnapproved, e.OK = 1, false }, []string{"extension set"}},
		"a denied connector":   {func(e *StartEvidenceModel) { e.MCPDenied, e.OK = 1, false }, []string{"extension set"}},
		"unknown lists":        {func(e *StartEvidenceModel) { e.ListsKnown, e.OK = false, false }, []string{"extension set"}},
		"nothing named":        {func(e *StartEvidenceModel) { e.OK = false }, []string{"an init check"}},
	}
	for name, c := range cases {
		m := railModel()
		ev := goodEvidence()
		c.mutate(ev)
		m.Runs[1].Evidence = ev
		rail := railBody(t, m, "")
		if !strings.Contains(rail, "Start evidence failed") {
			t.Errorf("%s: no failure line:\n%s", name, rail)
		}
		if strings.Contains(rail, "Every init check held") {
			t.Errorf("%s: a refused init is said to have held:\n%s", name, rail)
		}
		for _, w := range c.want {
			if !strings.Contains(rail, "Start evidence failed") || !strings.Contains(rail, w) {
				t.Errorf("%s: the failed check %q is not named:\n%s", name, w, rail)
			}
		}
	}
	// a clean run says so, once, and never the failure line
	rail := railBody(t, railModel(), "")
	if !strings.Contains(rail, "Every init check held") || strings.Contains(rail, "Start evidence failed") {
		t.Errorf("a clean run:\n%s", rail)
	}
	// the three checks that had no line before are named only when they failed
	if strings.Contains(rail, "directory") || strings.Contains(rail, "session id") || strings.Contains(rail, "CLI version") {
		t.Errorf("a clean run names a check that held:\n%s", rail)
	}
}

// Review #1389 P3-1: an unreadable Write is worded as a Write, and an unreadable Edit as an Edit; the counted figure of each is its own.
func TestRailWordsAnUnreadableWriteAsAWrite(t *testing.T) {
	m := railModel()
	m.Changes = []FileChange{
		{Path: "/r/w.go", Writes: 2, Unreadable: 1, UnreadableWrites: 1, Added: 4},
		{Path: "/r/mix.go", Edits: 1, Writes: 1, Unreadable: 1, UnreadableWrites: 1, Added: 1, Removed: 1},
		{Path: "/r/e.go", Edits: 2, Unreadable: 1, Added: 2},
	}
	rail := railBody(t, m, "")
	for _, want := range []string{"1 write, 1 write not counted", "1 edit, 1 write not counted", "1 edit, 1 edit not counted"} {
		if !strings.Contains(rail, want) {
			t.Errorf("rail lacks %q:\n%s", want, rail)
		}
	}
	if strings.Contains(rail, "2 writes, 1 edit not counted") {
		t.Errorf("an unreadable write is worded as an edit:\n%s", rail)
	}
}

// Review #1389 P3-2: a tool name goes the one path of the page: cleaned, redacted and capped, not only escaped.
func TestRailCleansAndRedactsAToolName(t *testing.T) {
	m := railModel()
	m.ToolCounts = []ToolCount{{Name: "<script>x</script> ghp_abcdefghijklmnopqrstuvwxyz0123456789 \u202ebidi\u2060x a@b.example.com", Count: 1}, {Name: strings.Repeat("N", 200), Count: 1}}
	rail := railBody(t, m, "")
	for _, bad := range []string{"<script", "ghp_abcdef", "\u202e", "\u2060", "a@b.example.com", strings.Repeat("N", 65)} {
		if strings.Contains(rail, bad) {
			t.Errorf("the rail shows %q:\n%s", bad, rail)
		}
	}
	if !strings.Contains(rail, "[redacted]") || !strings.Contains(rail, "&lt;script&gt;") {
		t.Errorf("not redacted and escaped:\n%s", rail)
	}
}

// Review #1389 P3-3 and P3-4: the rail says what its numbers cover.
func TestRailSaysWhenItsCountsCoverOnlyPartOfTheHistory(t *testing.T) {
	m := railModel()
	m.Partial = true
	rail := railBody(t, m, "")
	if !strings.Contains(rail, "These counts cover only the history that was read") {
		t.Errorf("a partial history is not said on the rail:\n%s", rail)
	}
	m.Partial = false
	if rail = railBody(t, m, ""); strings.Contains(rail, "These counts cover only") {
		t.Errorf("a complete history is called partial:\n%s", rail)
	}
	if !strings.Contains(rail, "subagent threads are not listed") {
		t.Errorf("the rail does not say that edits of subagent threads are not listed:\n%s", rail)
	}
}
