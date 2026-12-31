package dashboard

// ADR-023 Amendment A2 (console v3), slice S4: the Overview at / and its JSON twin /api/state/overview. The hero figure
// and its stacked state bar, the fleet timeline of the last 24 hours, and the repositories table. The five bar buckets
// are a complete partition of the execution states, so they always sum to the executions in the window; the bar is a
// zero-based stack of rectangles (never a donut); the legend carries every state as text; and the "since the Bridge
// started, newest 200" caption appears when the executions are capped.

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

func ov4Sessions() []Session {
	ago := func(d time.Duration) time.Time { return v2Now.Add(-d) }
	return []Session{
		{Harness: "opencode", ID: "ses_ov1", Title: "Fix retry", Root: "/srv/demo/work/payments-api/services/billing", LifecycleRoot: "/srv/demo/work", State: "running", LastActivity: ago(53 * time.Second)},
		{Harness: "opencode", ID: "ses_ov2", Title: "Config loader", Root: "/srv/demo/work/tools/config-loader", LifecycleRoot: "/srv/demo/work", State: "waiting_for_permission", LastActivity: ago(6 * time.Minute)},
		{Harness: "opencode", ID: "ses_ov3", Title: "Docs", Root: "/srv/demo/work/site/docs", LifecycleRoot: "/srv/demo/work", State: "idle", LastActivity: ago(2 * time.Hour)},
	}
}

// ov4Execs is the overview fixture: six executions in the last 24 hours across three sessions, every bucket filled.
func ov4Execs() []Execution {
	ago := func(d time.Duration) time.Time { return v2Now.Add(-d) }
	endAt := func(d time.Duration) *time.Time { t := ago(d); return &t }
	return []Execution{
		{ID: "e-run-1", State: "running", Started: ago(2 * time.Hour), Updated: ago(time.Minute), SessionID: "opencode:ses_ov1", Current: true},
		{ID: "e-stall-1", State: "running", Started: ago(5 * time.Hour), Updated: ago(3 * time.Minute), SessionID: "opencode:ses_ov1",
			Liveness: &Liveness{StallReason: "NO_PROGRESS", ObservedAt: ago(3 * time.Minute)}},
		{ID: "e-wait-1", State: "waiting_for_permission", Started: ago(10 * time.Hour), Updated: ago(9 * time.Hour), SessionID: "opencode:ses_ov2", Current: true},
		{ID: "e-done-1", State: "completed", Started: ago(20 * time.Hour), Updated: ago(19 * time.Hour), Ended: endAt(19 * time.Hour), SessionID: "opencode:ses_ov1"},
		{ID: "e-done-2", State: "completed", Started: ago(22 * time.Hour), Updated: ago(21 * time.Hour), Ended: endAt(21 * time.Hour), SessionID: "opencode:ses_ov3"},
		{ID: "e-fail-1", State: "failed", Started: ago(23 * time.Hour), Updated: ago(22 * time.Hour), Ended: endAt(22 * time.Hour), SessionID: "opencode:ses_ov3"},
	}
}

func ov4Source() *fakeSource {
	return &fakeSource{rows: ov4Sessions(), execs: ov4Execs()}
}

// ov4GoldenRows is the Overview golden fixture: five sessions, one per repository, covering the five states the D50
// view must pin as execution states (running, waiting_for_permission, unknown, completed, failed).
func ov4GoldenRows() []Session {
	ago := func(d time.Duration) time.Time { return v2Now.Add(-d) }
	return []Session{
		{Harness: "opencode", ID: "ses_g_run", Title: "Billing retry", Root: "/srv/demo/work/payments-api/services/billing", LifecycleRoot: "/srv/demo/work", State: "running", LastActivity: ago(time.Minute)},
		{Harness: "opencode", ID: "ses_g_wait", Title: "Config loader", Root: "/srv/demo/work/tools/config-loader", LifecycleRoot: "/srv/demo/work", State: "waiting_for_permission", LastActivity: ago(6 * time.Minute)},
		{Harness: "opencode", ID: "ses_g_unk", Title: "Docs pass", Root: "/srv/demo/work/site/docs", LifecycleRoot: "/srv/demo/work", State: "unknown", LastActivity: ago(2 * time.Hour)},
		{Harness: "opencode", ID: "ses_g_done", Title: "Cache spike", Root: "/srv/demo/work/spikes/cache", LifecycleRoot: "/srv/demo/work", State: "idle", LastActivity: ago(20 * time.Hour)},
		{Harness: "opencode", ID: "ses_g_fail", Title: "Old prototype", Root: "/srv/demo/work/prototypes/old", LifecycleRoot: "/srv/demo/work", State: "idle", LastActivity: ago(22 * time.Hour)},
	}
}

// ov4GoldenExecs is the Overview golden fixture's executions: one per state the D50 view must pin, plus a stalled
// running so the stacked bar's stalled bucket is non-empty. All are inside the last 24 hours.
func ov4GoldenExecs() []Execution {
	ago := func(d time.Duration) time.Time { return v2Now.Add(-d) }
	endAt := func(d time.Duration) *time.Time { t := ago(d); return &t }
	return []Execution{
		{ID: "e-run-1", State: "running", Started: ago(2 * time.Hour), Updated: ago(time.Minute), SessionID: "opencode:ses_g_run", Current: true},
		{ID: "e-stall-1", State: "running", Started: ago(5 * time.Hour), Updated: ago(3 * time.Minute), SessionID: "opencode:ses_g_run",
			Liveness: &Liveness{StallReason: "NO_PROGRESS", ObservedAt: ago(3 * time.Minute)}},
		{ID: "e-wait-1", State: "waiting_for_permission", Started: ago(10 * time.Hour), Updated: ago(9 * time.Hour), SessionID: "opencode:ses_g_wait", Current: true},
		{ID: "e-unk-1", State: "unknown", Started: ago(12 * time.Hour), Updated: ago(11 * time.Hour), Ended: endAt(11 * time.Hour), SessionID: "opencode:ses_g_unk"},
		{ID: "e-done-1", State: "completed", Started: ago(20 * time.Hour), Updated: ago(19 * time.Hour), Ended: endAt(19 * time.Hour), SessionID: "opencode:ses_g_done"},
		{ID: "e-fail-1", State: "failed", Started: ago(23 * time.Hour), Updated: ago(22 * time.Hour), Ended: endAt(22 * time.Hour), SessionID: "opencode:ses_g_fail"},
	}
}

func ov4GoldenSource() *fakeSource {
	return &fakeSource{rows: ov4GoldenRows(), execs: ov4GoldenExecs()}
}

func ov4Page(t *testing.T, path string) string {
	t.Helper()
	code, body, _ := v2Get(t, v2Handler(ov4Source()), path)
	if code != http.StatusOK {
		t.Fatalf("GET %s = %d", path, code)
	}
	return body
}

// ---- routes and nav --------------------------------------------------------------------------------------------

func TestV3S4OverviewAnswersAtRootAndHasAJSONTwin(t *testing.T) {
	body := ov4Page(t, "/history")
	for _, want := range []string{`<h1 id="h-main">`, `running now`, `State of the last 24 h`, `Last 24 h by session`, `Repositories`} {
		if !strings.Contains(body, want) {
			t.Errorf("the Overview lacks %q", want)
		}
	}
	if strings.Contains(body, `<h1 id="h-main">Sessions</h1>`) {
		t.Error("the Overview still renders the sessions list")
	}
	code, js, _ := v2Get(t, v2Handler(ov4Source()), "/api/state/overview")
	if code != http.StatusOK {
		t.Fatalf("GET /api/state/overview = %d", code)
	}
	var m struct {
		Kind string `json:"kind"`
	}
	if err := json.Unmarshal([]byte(js), &m); err != nil || m.Kind != "overview" {
		t.Fatalf("the overview twin is %q: %v", js, err)
	}
	// the twin is GET and HEAD only
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		if rec := doRequest(v2Handler(ov4Source()), method, "/api/state/overview"); rec != http.StatusMethodNotAllowed {
			t.Errorf("%s /api/state/overview = %d, want 405", method, rec)
		}
	}
}

func TestV3S4NavMarksOverviewAndSessionsCurrent(t *testing.T) {
	// an old / bookmark lands on the Overview, which marks Overview; /sessions marks Sessions (the S3 desk check).
	overview := ov4Page(t, "/")
	if !strings.Contains(oldNav(overview), `<a href="/" aria-current="page">Home</a>`) {
		t.Error("on / the nav does not mark Home current")
	}
	sessions := ov4Page(t, "/sessions")
	if !strings.Contains(oldNav(sessions), `<a href="/history" aria-current="page">History</a>`) {
		t.Error("on /sessions the nav does not mark History current")
	}
	if strings.Contains(oldNav(sessions), `<a href="/" aria-current="page">Home</a>`) {
		t.Error("on /sessions the nav still marks Home current")
	}
}

// ---- the hero and the stacked bar -----------------------------------------------------------------------------

func TestV3S4FiveCountsSumToTheExecutionsInTheWindow(t *testing.T) {
	ago := func(d time.Duration) time.Time { return v2Now.Add(-d) }
	endAt := func(d time.Duration) *time.Time { t := ago(d); return &t }
	// all seven execution states: submitting folds into running, interrupted and unknown fold into failed, so the five
	// counts remain a complete partition.
	execs := append(ov4Execs(),
		Execution{ID: "e-submit-1", State: "submitting", Started: ago(3 * time.Hour), Updated: ago(2 * time.Hour), SessionID: "opencode:ses_ov2"},
		Execution{ID: "e-intr-1", State: "interrupted", Started: ago(4 * time.Hour), Updated: ago(3 * time.Hour), Ended: endAt(3 * time.Hour), SessionID: "opencode:ses_ov3"},
		Execution{ID: "e-unk-1", State: "unknown", Started: ago(12 * time.Hour), Updated: ago(11 * time.Hour), Ended: endAt(11 * time.Hour), SessionID: "opencode:ses_ov1"},
	)
	buckets := overviewBuckets(execs, v2Now)
	total := 0
	byKey := map[string]int{}
	for _, b := range buckets {
		total += b.Count
		byKey[b.Key] = b.Count
	}
	if total != 9 {
		t.Fatalf("the five counts sum to %d, want 9", total)
	}
	if byKey["running"] != 2 || byKey["waiting"] != 1 || byKey["stalled"] != 1 || byKey["completed"] != 2 || byKey["failed"] != 3 {
		t.Errorf("the buckets are %v", byKey)
	}
	// a partition: the sum equals the number of executions with Updated in the last 24 h
	inWindow := 0
	for _, e := range execs {
		tt := e.Updated
		if tt.IsZero() {
			tt = e.Started
		}
		if !tt.IsZero() && !tt.Before(v2Now.Add(-overviewWindow)) && !tt.After(v2Now) {
			inWindow++
		}
	}
	if total != inWindow {
		t.Errorf("the five counts sum to %d but %d executions are in the window", total, inWindow)
	}
}

func TestV3S4StateBarIsZeroBasedAndFillsTheWholeAxis(t *testing.T) {
	buckets := overviewBuckets(ov4Execs(), v2Now)
	sb := buildStateBar(buckets)
	if sb == nil || sb.Total != 6 {
		t.Fatalf("bar = %+v", sb)
	}
	x := 0
	sum := 0
	for i, seg := range sb.Segments {
		if seg.X != x {
			t.Errorf("segment %d starts at %d, want %d (zero-based, contiguous)", i, seg.X, x)
		}
		x += seg.W
		sum += seg.W
		if seg.Class != "ob-"+seg.Key {
			t.Errorf("segment %d class %q", i, seg.Class)
		}
	}
	if x != 1000 {
		t.Errorf("the segments end at %d, want 1000 (they fill the whole)", x)
	}
	if sum != 1000 {
		t.Errorf("the segment widths sum to %d", sum)
	}
}

func TestV3S4HeroFigureAndQualifier(t *testing.T) {
	h := buildHero(ov4Execs())
	if h.Running != 1 || h.Waiting != 1 || h.Stalled != 1 {
		t.Errorf("hero = %+v, want 1 running, 1 waiting, 1 stalled", h)
	}
	if h.Qualifier != "1 waiting for a permission, 1 stalled" {
		t.Errorf("qualifier = %q", h.Qualifier)
	}
	body := ov4Page(t, "/history")
	// the combined shape of #1060 (the comma inside hero-text) and the rc.6 hotfix (the figure is the link to the running sessions)
	if !strings.Contains(body, `<a class="hero-link" href="/sessions?state=running" aria-label="1 running now: show the sessions"><span class="hero-num">1</span></a> <span class="hero-text">running now`) {
		t.Errorf("the hero figure is wrong:\n%s", body)
	}
	if !strings.Contains(body, `running now, <span class="hero-qual">1 waiting for a permission, 1 stalled</span>`) {
		t.Error("the qualifier is missing or the hero comma is not joined")
	}
}

func TestV3S4EmptyStateSaysNoExecutionsSinceTheBridgeStarted(t *testing.T) {
	body := ov4PageWith(t, &fakeSource{rows: []Session{}, execs: []Execution{}}, "/history")
	// CONSOLE-FIT-8 (D194): with nothing to say the fold at the foot of History is not there at all (it was a heading with an empty page under it); the sentence stays in the piece for a page that shows it.
	if strings.Contains(body, "Everything since the Bridge started") {
		t.Error("an empty Bridge has the fold")
	}
	if strings.Contains(body, "hero-num") || strings.Contains(body, "ob-bar") {
		t.Error("an empty overview still draws the figure or the bar")
	}
}

// Executions exist, but none in the last 24 h: the hero still says "0 running now", and both the state-bar and the fleet
// regions draw a worded empty state instead of a blank bar and an empty list (ADR §2: every region draws its states).
func TestV3S4EmptyWindowSaysNoExecutionsInTheLast24Hours(t *testing.T) {
	ago := func(d time.Duration) time.Time { return v2Now.Add(-d) }
	endAt := func(d time.Duration) *time.Time { t := ago(d); return &t }
	src := &fakeSource{
		rows: ov4Sessions(),
		execs: []Execution{{ID: "e-old-1", State: "completed", Started: ago(30 * time.Hour), Updated: ago(29 * time.Hour),
			Ended: endAt(29 * time.Hour), SessionID: "opencode:ses_ov1"}},
	}
	body := ov4PageWith(t, src, "/history")
	if !strings.Contains(body, `<span class="hero-num">0</span> <span class="hero-text">running now`) {
		t.Errorf("the hero does not say 0 running now:\n%s", body)
	}
	// review #1065 P3-2: a figure of zero has no running session to open, so it is not a link
	if strings.Contains(body, `class="hero-link"`) {
		t.Errorf("the zero hero is a link:\n%s", body)
	}
	if got := strings.Count(body, "No executions in the last 24 hours."); got != 2 {
		t.Errorf("the two window regions do not both say so (%d):\n%s", got, body)
	}
	if strings.Contains(body, "ob-bar") || strings.Contains(body, "fleet-rows") {
		t.Error("an empty window still draws the bar or the fleet")
	}
}

// A terminal execution that began before the window and ended inside it is a clipped bar at the window start (ADR §3).
func TestV3S4FleetClipsATerminalExecutionCrossingTheWindowStart(t *testing.T) {
	ago := func(d time.Duration) time.Time { return v2Now.Add(-d) }
	endAt := func(d time.Duration) *time.Time { t := ago(d); return &t }
	execs := []Execution{
		{ID: "e-cross-1", State: "completed", Started: ago(25 * time.Hour), Updated: ago(23 * time.Hour), Ended: endAt(23 * time.Hour), SessionID: "opencode:ses_ov1"},
		{ID: "e-old-1", State: "completed", Started: ago(30 * time.Hour), Updated: ago(29 * time.Hour), Ended: endAt(29 * time.Hour), SessionID: "opencode:ses_ov2"},
	}
	rows, _ := listRows(ov4Sessions(), DefaultRedactor())
	f := buildFleet(execs, rows, v2Now)
	if f == nil || len(f.Lanes) != 1 || len(f.Lanes[0].Bars) != 1 {
		t.Fatalf("fleet: %+v", f)
	}
	bar := f.Lanes[0].Bars[0]
	if !bar.Clipped || bar.X != 0 {
		t.Errorf("the crossing execution is not a clipped bar at the window start: %+v", bar)
	}
}

func ov4PageWith(t *testing.T, src Source, path string) string {
	t.Helper()
	code, body, _ := v2Get(t, v2Handler(src), path)
	if code != http.StatusOK {
		t.Fatalf("GET %s = %d", path, code)
	}
	return body
}

// ---- the fleet timeline ----------------------------------------------------------------------------------------

func TestV3S4FleetGroupsByRepositoryAndOneBarPerExecution(t *testing.T) {
	rows, _ := listRows(ov4Sessions(), DefaultRedactor())
	f := buildFleet(ov4Execs(), rows, v2Now)
	if f == nil {
		t.Fatal("no fleet chart")
	}
	if len(f.Lanes) != 3 {
		t.Fatalf("%d lanes, want 3", len(f.Lanes))
	}
	bars := 0
	for _, l := range f.Lanes {
		bars += len(l.Bars)
		if l.Repo == "" || l.Title == "" || l.StateLabel == "" {
			t.Errorf("a lane is missing its label, title or state word: %+v", l)
		}
		for _, b := range l.Bars {
			if b.X < 0 || b.W < tlMinW || b.X+b.W > tlAxis {
				t.Errorf("a bar leaves the axis: %+v", b)
			}
			if b.Class == "" {
				t.Errorf("a bar has no state class (colour must not be the only signal): %+v", b)
			}
		}
	}
	if bars != 6 {
		t.Errorf("%d bars, want 6 (one per execution)", bars)
	}
	// the lane labels are the repository-relative names
	names := []string{f.Lanes[0].Repo, f.Lanes[1].Repo, f.Lanes[2].Repo}
	if strings.Join(names, "|") != "payments-api/services/billing|site/docs|tools/config-loader" {
		t.Errorf("the lanes are %v, want the repositories in order", names)
	}
}

func TestV3S4FleetIsBoundedAtTwelveLanesAndTwoHundredBars(t *testing.T) {
	var sessions []Session
	var execs []Execution
	for i := 0; i < 20; i++ {
		sessions = append(sessions, Session{Harness: "opencode", ID: "ses_f" + strconv.Itoa(i), Title: "s" + strconv.Itoa(i), Root: "/srv/f" + strconv.Itoa(i), State: "idle"})
		for j := 0; j < 15; j++ {
			execs = append(execs, Execution{ID: "e" + strconv.Itoa(i) + "_" + strconv.Itoa(j), State: "completed",
				Started: v2Now.Add(-time.Duration(j+1) * time.Minute), Updated: v2Now.Add(-time.Duration(j+1) * time.Minute),
				SessionID: "opencode:ses_f" + strconv.Itoa(i)})
		}
	}
	rows, _ := listRows(sessions, DefaultRedactor())
	f := buildFleet(execs, rows, v2Now)
	if f == nil {
		t.Fatal("no fleet")
	}
	if len(f.Lanes) > fleetMaxLanes {
		t.Errorf("%d lanes, want at most %d", len(f.Lanes), fleetMaxLanes)
	}
	bars := 0
	for _, l := range f.Lanes {
		bars += len(l.Bars)
	}
	if bars > fleetMaxBars {
		t.Errorf("%d bars, want at most %d", bars, fleetMaxBars)
	}
	if f.MoreSessions == "" {
		t.Error("the lane cap is not counted in a line")
	}
}

// ---- the repositories table -----------------------------------------------------------------------------------

func TestV3S4RepositoriesTableListsTheSessionsAsStateLabels(t *testing.T) {
	body := ov4Page(t, "/history")
	// three repository rows, each with a session state label and a last activity
	if strings.Count(body, `<th scope="col">Repository</th>`) != 1 {
		t.Error("the repositories table has no header")
	}
	for _, want := range []string{"payments-api/services/billing", "tools/config-loader", "site/docs", "Running", "Waiting for permission", "Idle"} {
		if !strings.Contains(body, want) {
			t.Errorf("the repositories table lacks %q", want)
		}
	}
}

// ---- the caption and the byte budget --------------------------------------------------------------------------

func TestV3S4CaptionSaysSinceTheBridgeStartedAndNewestTwoHundred(t *testing.T) {
	body := ov4Page(t, "/history")
	if !strings.Contains(body, "since the Bridge started") {
		t.Error("the caption does not say since the Bridge started")
	}
	if strings.Contains(body, "newest 200") {
		t.Error("an uncapped list must not say newest 200")
	}
	// 250 executions: the cap applies and the caption names it
	var execs []Execution
	for i := 0; i < 250; i++ {
		execs = append(execs, Execution{ID: "cap" + strconv.Itoa(i), State: "completed", Started: v2Now.Add(-time.Duration(i+1) * time.Minute),
			Updated: v2Now.Add(-time.Duration(i+1) * time.Minute), SessionID: "opencode:ses_ov1"})
	}
	capped := ov4PageWith(t, &fakeSource{rows: ov4Sessions(), execs: execs}, "/history")
	if !strings.Contains(capped, "newest 200") {
		t.Error("the cap note is dropped from the caption")
	}
}

func TestV3S4OverviewStaysUnderTheByteBudget(t *testing.T) {
	var execs []Execution
	for i := 0; i < 250; i++ {
		execs = append(execs, Execution{ID: "bb" + strconv.Itoa(i), State: "completed", Started: v2Now.Add(-time.Duration(i+1) * time.Minute),
			Updated: v2Now.Add(-time.Duration(i+1) * time.Minute), SessionID: "opencode:ses_ov1"})
	}
	body := ov4PageWith(t, &fakeSource{rows: ov4Sessions(), execs: execs}, "/history")
	if len(body) > 64<<10 {
		t.Errorf("the Overview is %d bytes, over the 64 KiB budget", len(body))
	}
}

// ---- the mutants (each killed by a named assertion) -----------------------------------------------------------

// The bar is a stack of rectangles, never a donut path: no path element in the state bar, and no arc command.
func TestV3S4StateBarIsNotADonut(t *testing.T) {
	body := ov4Page(t, "/history")
	bar := tailFrom(body, `class="ob-bar"`)
	if strings.Contains(bar, "<path") || regexp.MustCompile(`\sd=["']M`).MatchString(bar) {
		t.Error("the state bar is drawn as a donut path")
	}
	if !strings.Contains(bar, "<rect") {
		t.Error("the state bar has no rectangle segments")
	}
}

// Every state appears in the legend as text (a state dropped from the legend is the mutant).
func TestV3S4LegendListsEveryState(t *testing.T) {
	body := ov4Page(t, "/history")
	legend := tailFrom(body, `class="ob-legend"`)
	for _, word := range []string{"running", "waiting", "stalled", "completed", "failed"} {
		if !regexp.MustCompile(`ob-word">` + word + `<`).MatchString(legend) {
			t.Errorf("the legend lacks the state %q", word)
		}
	}
}

// A non-terminal execution (a stuck unknown) that began more than 24 h ago still runs to now: the fleet draws it as
// a clipped lane, and the fleet region does not claim the window is empty. This is the #993 BUG-UNKNOWN-BUSY live
// case — the most important thing the Overview must show. Only the state-bar region keeps its own empty state (no
// execution was observed in the window by Updated/Started).
func TestV3S4NonTerminalExecutionOlderThanTheWindowIsDrawnInTheFleet(t *testing.T) {
	ago := func(d time.Duration) time.Time { return v2Now.Add(-d) }
	src := &fakeSource{
		rows: ov4Sessions(),
		execs: []Execution{{ID: "e-unk-old", State: "unknown", Started: ago(30 * time.Hour), Updated: ago(30 * time.Hour),
			SessionID: "opencode:ses_ov1"}},
	}
	body := ov4PageWith(t, src, "/history")
	if !strings.Contains(body, "fleet-rows") {
		t.Error("the stuck non-terminal execution is not drawn in the fleet")
	}
	if got := strings.Count(body, "No executions in the last 24 hours."); got != 1 {
		t.Errorf("the window-empty message appears %d times, want exactly 1 (state-bar region only):\n%s", got, body)
	}
}

// A terminal execution with no Ended whose Updated falls outside the window must not be drawn: the Updated fallback
// pins its end so the fleet excludes it. The mutant that removes the fallback draws it running to now.
func TestV3S4FleetExcludesATerminalExecutionWithoutEndedOutsideTheWindow(t *testing.T) {
	ago := func(d time.Duration) time.Time { return v2Now.Add(-d) }
	execs := []Execution{
		{ID: "e-term-old", State: "failed", Started: ago(30 * time.Hour), Updated: ago(29 * time.Hour), SessionID: "opencode:ses_ov1"},
	}
	rows, _ := listRows(ov4Sessions(), DefaultRedactor())
	f := buildFleet(execs, rows, v2Now)
	if f == nil || len(f.Lanes) != 0 {
		t.Errorf("a terminal execution with no Ended and Updated outside the window is drawn: %+v", f)
	}
}

// A terminal execution with no Ended that began before the window and was Updated inside it is a clipped bar whose
// end is the Updated time, not now. The mutant that drops the Updated fallback in fleetBarFor draws it to now.
func TestV3S4FleetClipsATerminalExecutionWithoutEndedUpdatedInsideTheWindow(t *testing.T) {
	ago := func(d time.Duration) time.Time { return v2Now.Add(-d) }
	execs := []Execution{
		{ID: "e-term-cross", State: "failed", Started: ago(25 * time.Hour), Updated: ago(23 * time.Hour), SessionID: "opencode:ses_ov1"},
	}
	rows, _ := listRows(ov4Sessions(), DefaultRedactor())
	f := buildFleet(execs, rows, v2Now)
	if f == nil || len(f.Lanes) != 1 || len(f.Lanes[0].Bars) != 1 {
		t.Fatalf("fleet: %+v", f)
	}
	bar := f.Lanes[0].Bars[0]
	if !bar.Clipped || bar.X != 0 {
		t.Errorf("the terminal execution without Ended is not clipped at the window start: %+v", bar)
	}
	if bar.W > 500 {
		t.Errorf("the terminal execution without Ended is drawn to now (W=%d), want it to end at Updated", bar.W)
	}
}

// The fleet figure keeps its group role (the mutant changes it to role="img"; the role must stay a group landmark).
func TestV3S4FleetFigureHasGroupRole(t *testing.T) {
	body := ov4Page(t, "/history")
	if !strings.Contains(body, `<figure class="fleet" role="group"`) {
		t.Error("the fleet figure lost its group role")
	}
}

// Two roots whose shortened headings collide are disambiguated on the Overview with the same 6-hex suffix the
// sessions list uses (rootLabels), not left identical.
func TestV3S4OverviewDisambiguatesCollidingRoots(t *testing.T) {
	ago := func(d time.Duration) time.Time { return v2Now.Add(-d) }
	sessions := []Session{
		{Harness: "opencode", ID: "ses_a", Title: "A", Root: "/srv/a/spikes/cache", State: "idle", LastActivity: ago(time.Hour)},
		{Harness: "opencode", ID: "ses_b", Title: "B", Root: "/home/op/spikes/cache", State: "idle", LastActivity: ago(2 * time.Hour)},
	}
	execs := []Execution{
		{ID: "e-a", State: "completed", Started: ago(2 * time.Hour), Updated: ago(time.Hour), SessionID: "opencode:ses_a"},
		{ID: "e-b", State: "completed", Started: ago(3 * time.Hour), Updated: ago(2 * time.Hour), SessionID: "opencode:ses_b"},
	}
	body := ov4PageWith(t, &fakeSource{rows: sessions, execs: execs}, "/history")
	a := "…/spikes/cache (" + pathSuffix("/srv/a/spikes/cache") + ")"
	b := "…/spikes/cache (" + pathSuffix("/home/op/spikes/cache") + ")"
	if !strings.Contains(body, a) || !strings.Contains(body, b) {
		t.Errorf("the Overview does not disambiguate the colliding roots (want %q and %q):\n%s", a, b, body)
	}
	if strings.Contains(body, "…/spikes/cache</span>") {
		t.Errorf("an undisambiguated colliding label still appears:\n%s", body)
	}
}

// A planted secret in a session title or root never reaches the Overview HTML or its JSON twin.
func TestV3S4PlantedSecretsNeverReachTheOverview(t *testing.T) {
	rows := ov4Sessions()
	rows[0].Title = "t " + plantedAnt
	rows[1].Root = "/srv/" + plantedGhp + "/repo"
	src := &fakeSource{rows: rows, execs: ov4Execs()}
	h := v2Handler(src)
	_, html, _ := v2Get(t, h, "/")
	_, js, _ := v2Get(t, h, "/api/state/overview")
	for _, s := range s4Planted {
		if strings.Contains(html, s) {
			t.Errorf("the Overview HTML shows the planted value %q", s)
		}
		if strings.Contains(js, s) {
			t.Errorf("the Overview JSON shows the planted value %q", s)
		}
	}
}

// ---- desk item (4): per-repository state chips count by state --------------------------------------------------

// A repository that holds several sessions in mixed states is counted per state ("2 idle · 1 running"), never one chip
// per session. The counts use the canonical state order.
func TestV3S4RepositoriesTableCountsSessionsPerState(t *testing.T) {
	ago := func(d time.Duration) time.Time { return v2Now.Add(-d) }
	rows := []Session{
		{Harness: "opencode", ID: "ses_mix1", Title: "one", Root: "/srv/mix", LifecycleRoot: "/srv/mix", State: "idle", LastActivity: ago(time.Hour)},
		{Harness: "opencode", ID: "ses_mix2", Title: "two", Root: "/srv/mix", LifecycleRoot: "/srv/mix", State: "idle", LastActivity: ago(2 * time.Hour)},
		{Harness: "opencode", ID: "ses_mix3", Title: "three", Root: "/srv/mix", LifecycleRoot: "/srv/mix", State: "running", LastActivity: ago(3 * time.Minute)},
	}
	execs := []Execution{
		{ID: "e-mix1", State: "running", Started: ago(time.Hour), Updated: ago(3 * time.Minute), SessionID: "opencode:ses_mix3", Current: true},
	}
	body := ov4PageWith(t, &fakeSource{rows: rows, execs: execs}, "/history")
	// one chip per state, with the count, in the canonical order (running before idle)
	if !strings.Contains(body, `>1 Running</a> <a class="chip chip-link" href="/sessions?repo=`+RepoKey("/srv/mix")+`&amp;state=idle" title="idle">2 Idle</a>`) {
		t.Errorf("the repositories table does not count the mixed states:\n%s", tailFrom(body, `class="repos"`))
	}
	// no per-session chip survived (a session ID never becomes a chip)
	if strings.Contains(body, "ses_mix1") {
		t.Errorf("a per-session chip is still drawn:\n%s", tailFrom(body, `class="repos"`))
	}
}

// ---- desk item (2): the Editor column exists only when the deep link is configured ------------------------------

func TestV3S4EditorColumnIsHiddenWithoutCodeLink(t *testing.T) {
	body := ov4Page(t, "/history")
	if strings.Contains(body, `<th scope="col">Editor</th>`) || strings.Contains(body, "Open in VS Code") {
		t.Errorf("the Editor column is drawn without a configured deep link:\n%s", tailFrom(body, `class="repos"`))
	}
}

// The Editor column header is right-aligned with its "Open in VS Code" links (desk item 6): the header no longer sits
// left-aligned above right-aligned cells.
func TestV3S4EditorColumnHeaderAlignsWithItsLinks(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("assets", "dashboard.css"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(src), ".repos th:last-child { text-align: right; }") {
		t.Errorf("the Editor column header is not right-aligned with its links:\n%s", tailFrom(string(src), ".repos td:last-child"))
	}
}

// With a configured deep link, the Editor column is drawn and a repository gets the link only when the builder admits
// its root (the allowlist is the builder's, exactly as on the session page).
func TestV3S4EditorColumnShowsOnlyForAnAdmittedRoot(t *testing.T) {
	admitted := map[string]bool{"/srv/demo/work/payments-api/services/billing": true}
	link := func(roots []string, root string) (string, bool) {
		if admitted[root] {
			return "https://code.example.test/?folder=" + root, true
		}
		return "", false
	}
	h := NewHandlerOptions(ov4Source(), nil, Options{Now: func() time.Time { return v2Now }, CodeLink: link})
	code, body, _ := v2Get(t, h, "/history")
	if code != http.StatusOK {
		t.Fatalf("GET / = %d", code)
	}
	if !strings.Contains(body, `<th scope="col">Editor</th>`) {
		t.Error("the Editor column is missing with a configured deep link")
	}
	if !strings.Contains(body, `href="https://code.example.test/?folder=/srv/demo/work/payments-api/services/billing"`) {
		t.Errorf("the admitted root's link is missing:\n%s", tailFrom(body, `class="repos"`))
	}
	if strings.Contains(body, "code.example.test/?folder=/srv/demo/work/tools/config-loader") {
		t.Errorf("a refused root got a link:\n%s", tailFrom(body, `class="repos"`))
	}
}

// A hostile root that the builder admits is still HTML-escaped in the href, so it cannot break out of the attribute.
func TestV3S4EditorLinkIsEscaped(t *testing.T) {
	root := `/srv/demo/work/a"b&c<d>e`
	rows := []Session{{Harness: "opencode", ID: "ses_esc", Title: "Esc", Root: root, LifecycleRoot: "/srv/demo/work", State: "idle", LastActivity: v2Now.Add(-time.Hour)}}
	link := func(roots []string, r string) (string, bool) {
		if r == root {
			return "https://code.example.test/?folder=" + r, true
		}
		return "", false
	}
	h := NewHandlerOptions(&fakeSource{rows: rows, execs: []Execution{}}, nil, Options{Now: func() time.Time { return v2Now }, CodeLink: link})
	code, body, _ := v2Get(t, h, "/history")
	if code != http.StatusOK {
		t.Fatalf("GET / = %d", code)
	}
	if !strings.Contains(body, "code.example.test/?folder=") {
		t.Fatalf("the deep link is missing:\n%s", tailFrom(body, `class="repos"`))
	}
	if strings.Contains(body, `?folder=/srv/demo/work/a"b`) {
		t.Errorf("the deep link was not HTML-escaped:\n%s", tailFrom(body, `class="repos"`))
	}
}

// ---- desk item (1): the executions golden pins the D50 view -----------------------------------------------------

// The overview-executions golden renders the hero figure, the stacked state bar with its legend and the fleet timeline CONSOLE-FIT-4: the page is History now (it was Home).
// with all five execution states; a state dropped from the bar changes the golden and fails both this test and
// TestV2S1GoldenSnapshots.
func TestV3S4OverviewExecutionsGoldenPinsTheD50View(t *testing.T) {
	golden, err := os.ReadFile(filepath.Join("testdata", "golden", "overview-executions.html"))
	if err != nil {
		t.Fatalf("no overview-executions golden (run with -update-golden): %v", err)
	}
	body := string(golden)
	for _, want := range []string{
		`<span class="hero-num">1</span></a> <span class="hero-text">running now`, // the hero figure (a link to the running sessions)
		`class="ob-bar"`, // the stacked state bar
		`<h2 id="h-fleet">Last 24 h by session</h2>`,                          // the fleet timeline region
		`class="fleet-rows"`,                                                  // the fleet lanes
		`st-running`, `st-waiting`, `st-unknown`, `st-completed`, `st-failed`, // the five execution states as bar classes
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the overview-executions golden lacks %q", want)
		}
	}
	legend := tailFrom(body, `class="ob-legend"`)
	for _, word := range []string{"running", "waiting", "stalled", "completed", "failed"} {
		if !regexp.MustCompile(`ob-word">` + word + `<`).MatchString(legend) {
			t.Errorf("the overview-executions golden's legend lacks the state %q", word)
		}
	}
}
