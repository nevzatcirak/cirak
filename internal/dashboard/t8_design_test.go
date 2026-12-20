package dashboard

import (
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
)

// Task #1455 (TV-DESIGN-GAP): the transcript page matches the approved design (ADR-041 section 2): the run strip is on the page, the session URL is the transcript page, and the
// look follows the design's Main page. Fake trees and fake models only. Every element has a test; the data the record does not carry is a DATA-GAP slot ("not recorded").

const t8UUID = "716f2b8a-1c3d-4e5f-8a9b-0c1d2e3f4a5b"

func t8Source(m TranscriptModel) *trSource {
	claude := Session{Harness: "claudecode", ID: t8UUID, Title: "Docs", Root: "/srv/demo/work/site/docs", State: "idle", LastActivity: v2Now.Add(-time.Hour)}
	return &trSource{fakeSource: &fakeSource{rows: []Session{claude}, details: map[string]SessionDetail{"claudecode/" + t8UUID: {Session: claude}}}, model: m}
}

func t8Model(runs ...TranscriptRun) TranscriptModel {
	return TranscriptModel{State: TranscriptOK, Runs: runs}
}

func t8Get(t *testing.T, m TranscriptModel, path string) string {
	t.Helper()
	code, body, _ := trGet(t, t8Source(m), path)
	if code != http.StatusOK {
		t.Fatalf("GET %s = %d", path, code)
	}
	return body
}

// ---- 1. the run strip is on the page ----

func TestTheTranscriptPageDrawsTheRunStripWhenRunsExist(t *testing.T) {
	denied := trRunOf(2, tool("Read", "/r/a.go"))
	denied.Denials = 2
	body := t8Get(t, t8Model(trRunOf(1, prose("hi")), denied), "/session/claudecode/"+t8UUID+"/transcript")
	for _, want := range []string{`class="run-strip"`, `<svg`, `href="#run-1"`, `href="#run-2"`, `denied ×2`, `<table`, `rs-totals`} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	if n := strings.Count(body, `<svg`); n < 1 {
		t.Errorf("svg elements: %d", n)
	}
	// the strip comes before the runs and the filters
	if i, j := strings.Index(body, `class="run-strip"`), strings.Index(body, `id="run-1"`); i < 0 || j < 0 || i > j {
		t.Errorf("the strip (%d) is not before the first run (%d)", i, j)
	}
	// no run, no strip
	empty := t8Get(t, TranscriptModel{State: TranscriptEmpty}, "/session/claudecode/"+t8UUID+"/transcript")
	if strings.Contains(empty, `class="run-strip"`) || strings.Contains(empty, `<svg`) {
		t.Error("an empty session draws a strip")
	}
}

func TestTheRunStripKindsFollowTheRunsAndCostIsTotalled(t *testing.T) {
	boot := trRunOf(1)
	boot.Prompt = "" // the create bootstrap carries no prompt
	open := trRunOf(3)
	open.State, open.Ended = "", time.Time{}
	failed := trRunOf(4)
	failed.State = "failed"
	body := t8Get(t, t8Model(boot, trRunOf(2), open, failed), "/session/claudecode/"+t8UUID+"/transcript")
	strip := between(t, body, `class="run-strip"`, `</section>`)
	for _, want := range []string{"bootstrap", "done", "unresolved", "$0.0492"} { // 4 runs of $0.0123
		if !strings.Contains(strip, want) {
			t.Errorf("the strip lacks %q", want)
		}
	}
	if !strings.Contains(strip, "not recorded") { // tokens: never guessed
		t.Error("the strip does not say that tokens are not recorded")
	}
}

// ---- 2. the session URL is the transcript page ----

func TestTheSessionURLRendersTheTranscriptPageWithTheDesignsHeader(t *testing.T) {
	body := t8Get(t, t8Model(trRunOf(1, prose("hello"))), "/session/claudecode/"+t8UUID)
	for _, want := range []string{
		`<nav class="breadcrumb"`, `href="/sessions"`, `<h1 id="h-main">Docs</h1>`,
		`class="tr-head-chips"`, `Claude Code`, `>Idle<`, `716f2b8a`, // state, harness, the short id
		`Worker profile: not recorded`, `Sandbox: not recorded`, `CLI version: not recorded`, // DATA-GAP slots
		`Open timeline`, `href="/session/claudecode/` + t8UUID + `/timeline"`,
		`Session details`, `href="/session/claudecode/` + t8UUID + `/details"`,
		`class="run-strip"`, `class="tr-layout"`, `<aside class="tr-rail"`, `Prompt, sent by operator`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the session page lacks %q", want)
		}
	}
	if strings.Contains(body, `<section class="session cards"`) {
		t.Error("the session URL still renders the old session page")
	}
	// the transcript URL is still served, as the same page
	if again := t8Get(t, t8Model(trRunOf(1, prose("hello"))), "/session/claudecode/"+t8UUID+"/transcript"); !strings.Contains(again, `class="tr-layout"`) {
		t.Error("the transcript route lost the page")
	}
}

func TestFollowLiveIsAButtonOnlyWhereTheFollowIsOn(t *testing.T) {
	m := t8Model(trRunOf(1, prose("hello")))
	if body := t8Get(t, m, "/session/claudecode/"+t8UUID); !strings.Contains(body, `Follow live`) || !strings.Contains(body, `id="tr-live"`) {
		t.Error("the unfiltered page has no Follow live control")
	}
	if body := t8Get(t, m, "/session/claudecode/"+t8UUID+"/transcript?view=tools"); strings.Contains(body, `Follow live`) {
		t.Error("a filtered page offers Follow live")
	}
}

func TestTheOldSessionPageIsReachableAsDetails(t *testing.T) {
	body := t8Get(t, t8Model(trRunOf(1)), "/session/claudecode/"+t8UUID+"/details")
	for _, want := range []string{`<section class="session cards"`, `Timeline`, `<details class="details">`} {
		if !strings.Contains(body, want) {
			t.Errorf("the details page lacks %q", want)
		}
	}
	// a harness without a transcript keeps the old page at the session URL
	op := Session{Harness: "opencode", ID: "ses_abc", Title: "OC", Root: "/srv/x", State: "idle", LastActivity: v2Now}
	src := &fakeSource{rows: []Session{op}, details: map[string]SessionDetail{"opencode/ses_abc": {Session: op}}}
	if code, b, _ := trGet(t, src, "/session/opencode/ses_abc"); code != 200 || !strings.Contains(b, `<section class="session cards"`) {
		t.Errorf("opencode session page: %d", code)
	}
	// an unknown session is 404 on every one of the three URLs
	for _, p := range []string{"", "/transcript", "/details"} { // the fake model source answers any id: the listing decides
		src := t8Source(t8Model(trRunOf(1)))
		if code, _, _ := trGet(t, src, "/session/claudecode/00000000-0000-4000-8000-000000000000"+p); code != 404 {
			t.Errorf("unknown session%s: %d", p, code)
		}
	}
}

// ---- 3. visual parity ----

func TestTheFiltersAreASegmentedControlWithAProblemCount(t *testing.T) {
	denied := trRunOf(2)
	denied.Denials = 1
	failed := trRunOf(3)
	failed.State = "failed"
	body := t8Get(t, t8Model(trRunOf(1), denied, failed), "/session/claudecode/"+t8UUID)
	seg := between(t, body, `<nav class="tr-filters tr-seg"`, `</nav>`)
	for _, want := range []string{`>All<`, `>Conversation<`, `>Tools<`, `Problems 2`, `aria-current="page"`} {
		if !strings.Contains(seg, want) {
			t.Errorf("the segmented control lacks %q: %s", want, seg)
		}
	}
	if strings.Contains(body, "Thinking") { // T0 observed no thinking blocks: the toggle is omitted
		t.Error("a Thinking toggle is on the page")
	}
}

func TestTheSearchIsAPillBox(t *testing.T) {
	body := t8Get(t, t8Model(trRunOf(1)), "/session/claudecode/"+t8UUID)
	form := between(t, body, `<form class="tr-search tr-pill"`, `</form>`)
	for _, want := range []string{`type="search"`, `name="q"`, `placeholder="Search the shown text"`, `class="visually-hidden"`} {
		if !strings.Contains(form, want) {
			t.Errorf("the search form lacks %q", want)
		}
	}
}

func TestARunCardHasHeaderChipsAndRightAlignedMeta(t *testing.T) {
	r := trRunOf(1, prose("hi"), tool("Read", "/r/a.go"))
	r.Denials = 2
	body := t8Get(t, t8Model(r), "/session/claudecode/"+t8UUID)
	card := between(t, body, `<section class="card tr-run"`, `</section>`)
	head := between(t, card, `<header class="tr-run-head">`, `</header>`)
	for _, want := range []string{`Run 1`, `class="badge"`, `denied ×2`, `class="tr-run-meta"`, `<time`, `41 s`, `$0.0123`} {
		if !strings.Contains(head, want) {
			t.Errorf("the run header lacks %q: %s", want, head)
		}
	}
	if !regexp.MustCompile(`tr-run-meta">.*41 s.*\$0\.0123`).MatchString(head) {
		t.Errorf("the meta is not time, duration, cost in order: %s", head)
	}
	// the denial is highlighted (as the design shows it) and a tool row is one compact row with its outcome slot
	if !strings.Contains(card, `class="tr-denied"`) {
		t.Error("a run with denials has no highlighted denial line")
	}
	if !strings.Contains(card, `<li class="tr-tool"><span class="badge">Read</span> <code>/r/a.go</code>`) || !strings.Contains(card, `class="tr-outcome label">outcome not recorded<`) {
		t.Errorf("the tool row is not the compact row with the outcome slot: %s", card)
	}
}

func TestTheRailSitsBesideTheTranscriptFrom1200px(t *testing.T) {
	body := t8Get(t, t8Model(trRunOf(1, tool("Read", "/r/a.go"))), "/session/claudecode/"+t8UUID)
	lay := body[strings.Index(body, `<div class="tr-layout">`):]
	if i, j := strings.Index(lay, `class="tr-main"`), strings.Index(lay, `<aside class="tr-rail"`); i < 0 || j < 0 || i > j {
		t.Errorf("the main column (%d) is not before the rail (%d) inside the layout", i, j)
	}
	css, err := os.ReadFile("assets/dashboard.css")
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`@media \(min-width: 75rem\) \{[^@]*\.tr-layout \{[^}]*grid-template-columns:[^}]*\}`)
	if !re.Match(css) {
		t.Error("no two-column layout from 75rem (1200 px) in the stylesheet")
	}
	for _, c := range []string{".tr-head-chips", ".tr-seg", ".tr-pill", ".tr-run-head", ".tr-run-meta", ".tr-denied", ".tr-tool", ".tr-outcome", ".breadcrumb"} {
		if !strings.Contains(string(css), c) {
			t.Errorf("the stylesheet has no %s", c)
		}
	}
	// no colour literal and no external asset in the new rules
	for _, bad := range []string{"http://", "https://", "url(http", "@import"} {
		if strings.Contains(string(css), bad) {
			t.Errorf("the stylesheet holds %q", bad)
		}
	}
}

// The states other than "ok" keep the header too: a session is always a page with its title, even when it has no run to draw.
func TestTheHeaderIsOnEveryStateOfTheSessionPage(t *testing.T) {
	for _, m := range []TranscriptModel{{State: TranscriptEmpty}, {State: TranscriptNotReadable, Reason: ReasonUnreadable}, {State: TranscriptNotReadable, Reason: ReasonTerminalRun}} {
		body := t8Get(t, m, "/session/claudecode/"+t8UUID)
		for _, want := range []string{`<nav class="breadcrumb"`, `<h1 id="h-main">Docs</h1>`, `Open timeline`, `Session details`} {
			if !strings.Contains(body, want) {
				t.Errorf("state %s: the page lacks %q", m.State, want)
			}
		}
	}
}

// The golden page of the session URL (task #1455): a Claude session with a bootstrap, a done run with tool rows, and a denied run, over a fake model. UPDATE_GOLDEN=1 rewrites it.
func TestTheSessionURLGolden(t *testing.T) {
	boot := trRunOf(1)
	boot.Prompt = ""
	done := trRunOf(2, prose("Reading the file."), tool("Read", "/r/a.go"), tool("Bash", ""), TranscriptItem{Kind: ItemSubagent, Count: 2})
	denied := trRunOf(3, tool("Edit", "/r/b.go"))
	denied.Denials = 1
	body := t8Get(t, t8Model(boot, done, denied), "/session/claudecode/"+t8UUID)
	const golden = "testdata/session_transcript.golden.html"
	if os.Getenv("UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(golden, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if body != string(want) {
		t.Errorf("the session page differs from %s (UPDATE_GOLDEN=1 rewrites it)", golden)
	}
}

// Only the FIRST run without a prompt is the create bootstrap: a later run without one is an ordinary run.
func TestOnlyTheFirstPromptlessRunIsTheBootstrap(t *testing.T) {
	later := trRunOf(2)
	later.Prompt = ""
	body := t8Get(t, t8Model(trRunOf(1), later), "/session/claudecode/"+t8UUID)
	strip := between(t, body, `class="run-strip"`, `</section>`)
	if strings.Contains(strip, "bootstrap") {
		t.Errorf("a later run without a prompt, or a run with one, is drawn as the bootstrap: %s", strip)
	}
}

// A source that cannot read the session: the session URL says so (503 with Retry-After, as every page), the transcript route still serves its page without the header.
func TestAnUnreadableSessionIs503OnTheSessionURLAndHeaderlessOnTheTranscriptRoute(t *testing.T) {
	src := t8Source(t8Model(trRunOf(1, prose("hi"))))
	src.fakeSource.detailErr = http.ErrHandlerTimeout
	code, _, h := trGet(t, src, "/session/claudecode/"+t8UUID)
	if code != http.StatusServiceUnavailable || h.Get("Retry-After") == "" {
		t.Errorf("the session URL: %d, Retry-After %q", code, h.Get("Retry-After"))
	}
	code, body, _ := trGet(t, src, "/session/claudecode/"+t8UUID+"/transcript")
	if code != 200 || strings.Contains(body, `<nav class="breadcrumb"`) || !strings.Contains(body, `<h1 id="h-main">Transcript <code>`) {
		t.Errorf("the transcript route without a header: %d", code)
	}
}
