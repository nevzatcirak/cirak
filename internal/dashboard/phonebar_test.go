package dashboard

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// PHONE-BAR (#2867, D236, J-Bar-C): the bar at the bottom of a phone.

func barGet(t *testing.T, h http.Handler, path, lang string) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if lang != "" {
		req.Header.Set(langHeader, lang)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET %s = %d", path, w.Code)
	}
	return w.Body.String()
}

// the bar's own text: from its nav to the end of it
func barOf(t *testing.T, body string) string {
	t.Helper()
	i := strings.Index(body, `<nav aria-label="`)
	j := strings.Index(body, "</nav>")
	if i < 0 || j < i {
		t.Fatalf("no bar in %.300s", body)
	}
	return body[i : j+len("</nav>")]
}

func waitingRows(n int) []Session {
	rows := []Session{{Harness: "opencode", ID: "ses_run", Title: "Running", Root: "/srv/a/run", State: "running", LastActivity: v2Now},
		{Harness: "opencode", ID: "ses_arch", Title: "Old", Root: "/srv/a/old", State: "waiting_for_permission", Archived: true, LastActivity: v2Now}}
	for i := 0; i < n; i++ {
		st := "waiting_for_permission"
		if i%2 == 1 {
			st = "waiting_for_input"
		}
		rows = append(rows, Session{Harness: "opencode", ID: "ses_w" + string(rune('a'+i)), Title: "T", Root: "/srv/a/w" + string(rune('a'+i)), State: st, LastActivity: v2Now})
	}
	return rows
}

func TestTheBarHasFourOwnIconsHiddenFromAScreenReaderAndEveryPlaceKeepsItsNameInThePage(t *testing.T) {
	h := v2Handler(&fakeSource{rows: v2Rows()})
	for _, path := range []string{"/", "/history", "/settings", "/catalog"} {
		bar := barOf(t, barGet(t, h, path, ""))
		if n := strings.Count(bar, `<span class="nav-ico" aria-hidden="true"><svg `); n != 4 {
			t.Errorf("%s: %d icons hidden from a screen reader, want 4", path, n)
		}
		for _, name := range []string{"Home", "Projects", "History", "Settings"} {
			if !strings.Contains(bar, `<span class="nav-name">`+name+`</span>`) {
				t.Errorf("%s: the name %q is not in the page (a closed place keeps it for a screen reader)", path, name)
			}
		}
		// the paths of the design (J-Bar-C), one for each place
		for _, d := range []string{`d="M4 11.2 12 4l8 7.2V19a1.5 1.5 0 0 1-1.5 1.5h-13A1.5 1.5 0 0 1 4 19z"`, `d="M3.5 6.8A1.8 1.8 0 0 1 5.3 5h3.9l2.2 2.4h7.3a1.8 1.8 0 0 1 1.8 1.8v8a1.8 1.8 0 0 1-1.8 1.8H5.3a1.8 1.8 0 0 1-1.8-1.8z"`, `<circle cx="12" cy="12" r="8.3"/><path d="M12 7.4V12l3.2 2"/>`, `d="M4 7.5h7.2M16.8 7.5H20M4 16.5h3.2M12.8 16.5H20"`} {
			if !strings.Contains(bar, d) {
				t.Errorf("%s: the bar lacks the design's icon %s", path, d)
			}
		}
		if strings.Count(bar, ` aria-current="page"`) > 1 || strings.Contains(bar, "style=") || strings.Contains(bar, "<script") || strings.Contains(bar, " onclick") {
			t.Errorf("%s: more than one open place, or something inline in the bar", path)
		}
	}
}

func TestTheNumberThatWaitsStandsOnHomesIconOnEveryPageAndIsSaidInWords(t *testing.T) {
	for _, c := range []struct {
		waiting int
		lang    string
		badge   string
		say     string
	}{
		{1, "", "1", ", 1 waits for you"},
		{3, "", "3", ", 3 wait for you"},
		{9, "", "9", ", 9 wait for you"},
		{12, "", "9&#43;", ", 12 wait for you"},
		{2, "tr", "2", ", 2 iş sizi bekliyor"},
	} {
		// Home reads the sessions for its page; the other pages count them once and cache the count
		for _, path := range []string{"/", "/history", "/settings", "/catalog"} {
			h := v2Handler(&fakeSource{rows: waitingRows(c.waiting)})
			bar := barOf(t, barGet(t, h, path, c.lang))
			home := bar[strings.Index(bar, "<li>"):strings.Index(bar, "</li>")]
			if !strings.Contains(home, `<span class="nav-count">`+c.badge+`</span></span>`) || !strings.Contains(home, `<span class="visually-hidden">`+c.say+`</span>`) {
				t.Errorf("%s with %d waiting (%q): Home is %s", path, c.waiting, c.lang, home)
			}
			if strings.Count(bar, `nav-count`) != 1 {
				t.Errorf("%s: the number is on more than Home's icon", path)
			}
		}
	}
	// nothing waits (an archived session does not count, a running one does not wait): nothing is drawn
	for _, path := range []string{"/", "/history"} {
		bar := barOf(t, barGet(t, v2Handler(&fakeSource{rows: waitingRows(0)}), path, ""))
		if strings.Contains(bar, "nav-count") || strings.Contains(bar, "waits for you") {
			t.Errorf("%s: a number with nothing waiting: %s", path, bar)
		}
	}
}

// the pages other than Home do not read the sessions on each page: one read serves them for waitsTTL, and the first page says the right figure
func TestThePagesCountWhatWaitsFromOneCachedReadAndTheClockRefreshesIt(t *testing.T) {
	src := &fakeSource{rows: waitingRows(2)}
	var mu sync.Mutex
	now := v2Now
	clock := func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	h := NewHandlerOptions(src, nil, Options{Now: clock})
	reads := func() int { src.mu.Lock(); defer src.mu.Unlock(); return src.listCalls }
	// /audit and /settings do not read the sessions themselves (History and Home do)
	if bar := barOf(t, barGet(t, h, "/settings", "")); !strings.Contains(bar, `<span class="nav-count">2</span>`) {
		t.Fatalf("the first page does not say what waits: %s", bar)
	}
	for i := 0; i < 20; i++ {
		barGet(t, h, "/audit", "")
	}
	if n := reads(); n != 1 {
		t.Errorf("21 pages made %d reads of the sessions, want 1", n)
	}
	// a person answers one; inside the TTL the figure stands, after it the next page refreshes it
	src.mu.Lock()
	src.rows = waitingRows(1)
	src.mu.Unlock()
	mu.Lock()
	now = now.Add(waitsTTL / 2)
	mu.Unlock()
	if bar := barOf(t, barGet(t, h, "/settings", "")); !strings.Contains(bar, `<span class="nav-count">2</span>`) {
		t.Errorf("inside the TTL the figure changed: %s", bar)
	}
	mu.Lock()
	now = now.Add(waitsTTL)
	mu.Unlock()
	barGet(t, h, "/settings", "") // answers the cached figure, starts the refresh
	deadline := time.Now().Add(5 * time.Second)
	for reads() < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	var bar string
	for time.Now().Before(deadline) {
		if bar = barOf(t, barGet(t, h, "/settings", "")); strings.Contains(bar, `<span class="nav-count">1</span>`) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !strings.Contains(bar, `<span class="nav-count">1</span>`) || reads() != 2 {
		t.Errorf("after the TTL the figure is not refreshed (reads %d): %s", reads(), bar)
	}
}

// a slow Bridge never holds a page: the bar answers without the number after waitsWait, and the page is served
func TestASlowSourceNeverHoldsAPageForTheNumberOfTheBar(t *testing.T) {
	gate := make(chan struct{})
	src := &gateSource{fakeSource: &fakeSource{rows: waitingRows(2)}, gate: gate, entered: make(chan struct{}, 16)}
	h := NewHandlerOptions(src, nil, Options{Now: func() time.Time { return v2Now }})
	start := time.Now()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/audit", nil))
	took := time.Since(start)
	if w.Code != http.StatusOK || took > waitsWait+time.Second {
		t.Errorf("the page took %v (status %d) with a source that does not answer", took, w.Code)
	}
	if strings.Contains(w.Body.String(), "nav-count") {
		t.Error("a number for a read that has not come")
	}
	close(gate)
}

// Home's own figure is the page's: it counts what it lists, and the number on its icon is the heading's
func TestHomesIconSaysTheNumberOfItsOwnHeading(t *testing.T) {
	body := s4Home(t, &fakeSource{rows: waitingRows(3)}, nil, Options{})
	if !strings.Contains(body, "3 things wait for you") && !strings.Contains(body, "Three things wait for you") {
		t.Fatalf("Home's heading: %.400s", body)
	}
	if bar := barOf(t, body); !strings.Contains(bar, `<span class="nav-count">3</span>`) {
		t.Errorf("Home's icon: %s", bar)
	}
}

// the count's one rule: the two states that Home lists, an archived session left out
func TestWhatWaitsForAPersonIsAPermissionOrAQuestionOfASessionThatIsNotArchived(t *testing.T) {
	for _, c := range []struct {
		r    sessionRow
		want bool
	}{
		{sessionRow{State: "waiting_for_permission"}, true}, {sessionRow{State: "waiting_for_input"}, true},
		{sessionRow{State: "waiting_for_input", Archived: true}, false}, {sessionRow{State: "running"}, false}, {sessionRow{State: "idle"}, false}, {sessionRow{}, false},
	} {
		if got := waitsForYou(c.r); got != c.want {
			t.Errorf("waitsForYou(%+v) = %v", c.r, got)
		}
	}
	if n := countWaits([]sessionRow{{State: "waiting_for_input"}, {State: "running"}, {State: "waiting_for_permission"}}); n != 2 {
		t.Errorf("countWaits = %d", n)
	}
	var items []navItem = withWaits(langFrom(context.Background()), navPlaces(langFrom(context.Background()), "overview", true, true, true, true), 10)
	if items[0].Badge != "9+" || items[1].Badge != "" {
		t.Errorf("the badge of ten is %q (the others %q)", items[0].Badge, items[1].Badge)
	}
	if items = withWaits(langFrom(context.Background()), navPlaces(langFrom(context.Background()), "overview", true, true, true, true), 9); items[0].Badge != "9" {
		t.Errorf("the badge of nine is %q", items[0].Badge)
	}
}

// every page of the console carries viewport-fit=cover, or env(safe-area-inset-*) stays 0 on it
func TestEveryPageThatHasTheBarSaysViewportFitCover(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	n := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range regexp.MustCompile(`<meta name="viewport"[^>]*>`).FindAllString(string(b), -1) {
			n++
			if !strings.Contains(m, "viewport-fit=cover") {
				t.Errorf("%s: %s", f, m)
			}
		}
	}
	if n < 10 {
		t.Errorf("%d viewport lines found: the scan misses the templates", n)
	}
	for name, body := range v2Pages(t) {
		if !strings.Contains(body, `content="width=device-width, initial-scale=1, viewport-fit=cover"`) {
			t.Errorf("page %s lacks viewport-fit=cover", name)
		}
	}
}

func barRule(t *testing.T, media, sel string) string {
	t.Helper()
	var all string
	for _, r := range flatRules(cssComment.ReplaceAllString(v3CSS(t), "")) {
		if r.Sel == media+sel {
			all += r.Body + ";"
		}
	}
	if all == "" {
		t.Fatalf("no rule %s%s", media, sel)
	}
	return all
}

func TestTheBarOfAPhoneIsOneFloatingRoundedBarWithAPillForTheOpenPlace(t *testing.T) {
	phone := fit8Phone
	nav := barRule(t, phone, ".bar > nav")
	for _, want := range []string{"position: fixed", "border-radius: 30px", "env(safe-area-inset-bottom)", "env(safe-area-inset-left)", "env(safe-area-inset-right)", "z-index: 5", "background: var(--bg)"} {
		if !strings.Contains(nav, want) {
			t.Errorf("the bar lacks %q: %s", want, nav)
		}
	}
	a := barRule(t, phone, ".bar > nav a")
	for _, want := range []string{"min-width: 44px", "height: 48px", "align-items: center"} { // a touch area of at least 44 by 48
		if !strings.Contains(a, want) {
			t.Errorf("a place lacks %q: %s", want, a)
		}
	}
	pill := barRule(t, phone, `.bar > nav a[aria-current="page"]`)
	if !strings.Contains(pill, "background: var(--primary)") || !strings.Contains(pill, "color: var(--on-primary)") {
		t.Errorf("the open place is not a pill in the action colour: %s", pill)
	}
	// each closed place keeps its name in the page, hidden by ONE rule (delete it and the names show)
	css := cssComment.ReplaceAllString(v3CSS(t), "")
	if n := strings.Count(css, ".nav-name"); n != 1 {
		t.Errorf(".nav-name is in %d rules, want the one that hides it", n)
	}
	hide := barRule(t, phone, `.bar > nav a:not([aria-current="page"]) .nav-name`)
	if !strings.Contains(hide, "clip: rect(0 0 0 0)") || !strings.Contains(hide, "position: absolute") {
		t.Errorf("the hiding rule is not a visually-hidden one: %s", hide)
	}
	// the wide screen is the header it was: no icon, no number
	if b := barRule(t, "", ".nav-ico"); !strings.Contains(b, "display: none") {
		t.Errorf("the wide screen draws the icons: %s", b)
	}
	if b := barRule(t, phone, ".nav-ico"); !strings.Contains(b, "display: flex") {
		t.Errorf("the phone does not draw the icons: %s", b)
	}
	// the number: attention colour, the ring takes the ground of the bar (the pill's on Home itself)
	if b := barRule(t, phone, ".nav-count"); !strings.Contains(b, "background: var(--attention)") || !strings.Contains(b, "color: var(--on-attention)") {
		t.Errorf("the number: %s", b)
	}
	if b := barRule(t, phone, `.bar > nav a[aria-current="page"] .nav-count`); !strings.Contains(b, "var(--primary)") {
		t.Errorf("the number's ring on the pill: %s", b)
	}
}

func TestWhatIsFixedAboveTheBarFitsWithItAndTheEdgesAreSafeInLandscape(t *testing.T) {
	css := cssComment.ReplaceAllString(v3CSS(t), "")
	// the page's room, the scroll padding and the fixed footers read the bar's height and the inset
	const room = "calc(var(--bar-h) + env(safe-area-inset-bottom) + var(--space-3))"
	if b := barRule(t, fit8Phone, "body"); !strings.Contains(b, "--bar-h: 80px") || !strings.Contains(b, "padding-bottom: "+room) {
		t.Errorf("body: %s", b)
	}
	if b := barRule(t, fit8Phone, "html"); !strings.Contains(b, "--bar-h: 80px") || !strings.Contains(b, "scroll-padding-bottom: "+room) {
		t.Errorf("html reads --bar-h and so must have it (a variable of body is not seen from above): %s", b)
	}
	if !strings.Contains(css, "inset: auto 0 calc(var(--bar-h) + env(safe-area-inset-bottom)) 0") {
		t.Error("the Changes footer does not sit on the bar")
	}
	if !strings.Contains(css, "padding-bottom: calc(10rem + env(safe-area-inset-bottom))") {
		t.Error("the page under the Changes footer ignores the home indicator")
	}
	// landscape: header and page clear of a notch on either side
	if b := barRule(t, "", ".wrap"); !strings.Contains(b, "padding-left: max(var(--side), env(safe-area-inset-left))") || !strings.Contains(b, "padding-right: max(var(--side), env(safe-area-inset-right))") {
		t.Errorf(".wrap: %s", b)
	}
	// 320 px: the bar's sides come in
	if b := barRule(t, "@media (max-width: 23.99em) >> ", "body"); !strings.Contains(b, "--bar-gap: 12px") {
		t.Errorf("at 320px: %s", b)
	}
}

func TestTheBarHasASolidGroundWhereBlurIsMissingOrLessTransparencyIsAskedAndTheOpenPlaceShowsInForcedColours(t *testing.T) {
	css := cssComment.ReplaceAllString(v3CSS(t), "")
	// the solid ground is the base; the see-through one is only where the browser can blur
	if n := barRule(t, fit8Phone, ".bar > nav"); strings.Contains(n, "color-mix") || strings.Contains(n, "backdrop-filter") {
		t.Errorf("the base of the bar is not solid: %s", n)
	}
	re := regexp.MustCompile(`@supports \(\(backdrop-filter: blur\(1px\)\) or \(-webkit-backdrop-filter: blur\(1px\)\)\) \{\s*@media \(max-width: 59\.99rem\) \{ \.bar > nav \{[^}]*color-mix\(in srgb, var\(--bg\) 90%, transparent\)[^}]*backdrop-filter: blur\(18px\)`)
	if !re.MatchString(css) {
		t.Error("the see-through ground is not behind @supports (backdrop-filter)")
	}
	if !strings.Contains(css, "@media (max-width: 59.99rem) and (prefers-reduced-transparency: reduce) { .bar > nav { background: var(--bg); -webkit-backdrop-filter: none; backdrop-filter: none; } }") {
		t.Error("no solid ground for prefers-reduced-transparency")
	}
	if !strings.Contains(css, "@media (max-width: 59.99rem) and (forced-colors: active) {") || !strings.Contains(css, "background: Highlight; color: HighlightText;") {
		t.Error("the open place is not kept visible in forced colours")
	}
	// the glide: CSS alone, phone and motion-welcome only, the pill alone is named, the page itself swaps at once
	if !regexp.MustCompile(`@media \(max-width: 59\.99rem\) and \(prefers-reduced-motion: no-preference\) \{\s*@view-transition \{ navigation: auto; \}\s*\.bar > nav a\[aria-current="page"\] \{ view-transition-name: nav-pill; \}\s*::view-transition-old\(root\), ::view-transition-new\(root\) \{ animation: none; \}\s*\}`).MatchString(css) {
		t.Error("the glide is not inside the phone's no-preference block, or names more than the pill")
	}
	if strings.Count(css, "@view-transition") != 1 || strings.Count(css, "view-transition-name") != 1 {
		t.Error("a second place asks for a view transition")
	}
}

// the contrast of the bar's pairs in both themes (stated in the PR): the pill's words, the closed icons on the ground, the pill against it, the number
func TestTheBarsPairsMeetTheirContrastInBothThemes(t *testing.T) {
	src := readCSS(t, embeddedCSS)
	for theme, tok := range map[string]map[string]string{"dark": rootTokens(src), "light": lightTokens(src, lightMediaSel)} {
		col := func(n string) rgba { return parseColour(t, tok["--"+n]) }
		for _, p := range []struct {
			what   string
			a, b   string
			floor  float64
			isText bool
		}{
			{"the open place's words on the pill", "on-primary", "primary", 4.5, true},
			{"the closed places' icons on the ground", "text-muted", "bg", 4.5, true},
			{"the pill against the ground", "primary", "bg", 3, false},
			{"the number", "on-attention", "attention", 4.5, true},
			{"the number's ring on the ground", "attention", "bg", 1.0, false},
			{"the bar's edge", "hairline", "bg", 1.0, false},
		} {
			if r := ratio(col(p.a), col(p.b)); r < p.floor {
				t.Errorf("%s: %s: %s on %s is %.2f, want >= %.1f", theme, p.what, p.a, p.b, r, p.floor)
			}
		}
	}
}

// FIX-2921 (D241, E's P2-1 in #2926): the number on Home's icon is what Home shows as waiting, the sessions AND the requests to merge, the same on every page.
type flipPages struct {
	mu  sync.Mutex
	m   ProjectPagesModel
	err error
}

func (f *flipPages) ProjectPages(context.Context) (ProjectPagesModel, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.m, f.err
}

// liveRows is a fake source whose rows and error a test changes while a background read may run: it reads them under the source's own lock.
type liveRows struct{ *fakeSource }

func (l liveRows) Sessions(context.Context) ([]Session, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.listCalls++
	return append([]Session(nil), l.rows...), l.rowsErr
}

func (f *flipPages) set(err error) { f.mu.Lock(); f.err = err; f.mu.Unlock() }

func oneMergeWaiting(now time.Time) ProjectPagesModel {
	m := ProjectPagesModel{Rows: []ProjectPageRow{projectRow("cirak")}}
	m.Merges = []ProjectMergeAsk{{Project: "cirak", Request: "0123456789abcdef0123456789abcdef", Workspace: "stuck-worker", Agent: "hopper", Title: "Stop a second Cirak",
		Head: "0123456789abcdef", Org: "acme", Repo: "cirak", State: "pending", At: now.Add(-time.Minute).UTC().Format(time.RFC3339), Expires: now.Add(29 * time.Minute).UTC().Format(time.RFC3339), PR: 7, Files: 3}}
	return m
}

func waitNumber(t *testing.T, h http.Handler, path string) string {
	t.Helper()
	m := regexp.MustCompile(`<span class="nav-count">(\d+\+?)</span>`).FindStringSubmatch(barOf(t, barGet(t, h, path, "")))
	if m == nil {
		return ""
	}
	return m[1]
}

func TestARequestToMergeCountsOnHomesIconOnEveryPageAndAPartThatCannotBeReadKeepsItsLastNumber(t *testing.T) {
	src := &fakeSource{rows: waitingRows(2)}
	pages := &flipPages{m: oneMergeWaiting(v2Now)}
	var mu sync.Mutex
	now := v2Now
	clock := func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	h := NewHandlerOptions(liveRows{src}, nil, Options{Now: clock, Projects: pages})
	if got := waitNumber(t, h, "/settings"); got != "3" { // the first page of all: two sessions and one request to merge
		t.Errorf("/settings first: %q, want 3", got)
	}
	for _, path := range []string{"/", "/history", "/audit", "/settings", "/projects"} {
		if got := waitNumber(t, h, path); got != "3" {
			t.Errorf("%s: %q, want 3 (what Home shows)", path, got)
		}
	}
	// the Bridge cannot say the requests to merge, then the sessions: the last number of each part stands, the figure does not drop
	advance := func() {
		mu.Lock()
		now = now.Add(waitsTTL + time.Second)
		mu.Unlock()
		barGet(t, h, "/settings", "") // answers the cached figure and starts the refresh
		time.Sleep(150 * time.Millisecond)
	}
	pages.set(errors.New("projects: no answer"))
	advance()
	if got := waitNumber(t, h, "/audit"); got != "3" {
		t.Errorf("the requests to merge cannot be read: %q, want the last number 3", got)
	}
	if got := waitNumber(t, h, "/"); got != "2" { // Home itself, with the requests unreadable, says what it knows: the two sessions
		t.Errorf("Home with no requests to merge readable: %q, want its own 2", got)
	}
	if got := waitNumber(t, h, "/audit"); got != "3" { // and does not make the other pages forget the request
		t.Errorf("after Home read without the requests: %q, want the last number 3", got)
	}
	pages.set(nil)
	src.mu.Lock()
	src.rowsErr = errors.New("sessions: no answer")
	src.mu.Unlock()
	advance()
	if got := waitNumber(t, h, "/audit"); got != "3" {
		t.Errorf("the sessions cannot be read: %q, want the last number 3", got)
	}
	// both are read again and one request was answered: the part that could be read changes at once
	src.mu.Lock()
	src.rowsErr, src.rows = nil, waitingRows(2)
	src.mu.Unlock()
	pages.mu.Lock()
	pages.m.Merges = nil
	pages.mu.Unlock()
	advance()
	deadline := time.Now().Add(3 * time.Second)
	got := ""
	for time.Now().Before(deadline) {
		if got = waitNumber(t, h, "/audit"); got == "2" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got != "2" {
		t.Errorf("the request to merge is answered: %q, want 2", got)
	}
}

// FIX-2921 (E's P3-1): a figure older than three TTLs (the first page after an idle hour) is not shown: the page waits for the fresh one (waitsWait at most); between one and three TTLs the cached one answers at once
func TestAFigureOlderThanThreeTTLsIsRefreshedBeforeThePageSaysIt(t *testing.T) {
	src := &fakeSource{rows: waitingRows(2)}
	var mu sync.Mutex
	now := v2Now
	clock := func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	h := NewHandlerOptions(liveRows{src}, nil, Options{Now: clock})
	if got := waitNumber(t, h, "/settings"); got != "2" {
		t.Fatalf("first: %q", got)
	}
	src.mu.Lock()
	src.rows = waitingRows(1)
	src.mu.Unlock()
	mu.Lock()
	now = now.Add(2 * waitsTTL) // stale, not very stale: the old number at once
	mu.Unlock()
	if got := waitNumber(t, h, "/audit"); got != "2" {
		t.Errorf("a figure of two TTLs: %q, want the cached 2 at once", got)
	}
	time.Sleep(100 * time.Millisecond) // that page's refresh ends
	src.mu.Lock()
	src.rows = waitingRows(0)
	src.mu.Unlock()
	mu.Lock()
	now = now.Add(4 * waitsTTL) // an idle hour, short: older than three TTLs
	mu.Unlock()
	if got := waitNumber(t, h, "/audit"); got != "" {
		t.Errorf("a figure older than three TTLs: %q, want the fresh one (nothing waits now), not the old number", got)
	}
}

// FIX-2921 (E's P1-1 in #2926): the bar is ONE row at the normal text size, on every phone. The wrapping rule of FIX-2594 gave every place a base of 25% and a minimum of its own content, so the
// open place (a pill with its word) and three icons did not fit four quarters and the fourth place stood alone on a second row (measured 108 px instead of 60 px at 320, 360 and 390 px). The
// base is now the place's own content (it still wraps, onto the bands below, when the text is so large that the places cannot stand in one row), and under 22em (a narrow phone) the pill's
// gap and side padding are smaller before anything else.
func TestTheBarIsOneRowAtTheNormalTextSizeAndTheNarrowPhoneGetsSmallerGaps(t *testing.T) {
	css := v3CSS(t)
	// the phone's wrapping rule, up to its closing brace
	i := strings.Index(css, "@media (max-width: 59.99rem) {\n  .bar > nav ul { flex-wrap: wrap; }")
	if i < 0 {
		t.Fatal("the wrapping rule of FIX-2594 is not found")
	}
	rule := css[i : i+strings.Index(css[i:], "\n}\n")]
	if strings.Contains(rule, "flex: 1 1 25%") || !strings.Contains(rule, ".bar > nav li { flex: 1 1 auto; min-width: max-content; }") {
		t.Errorf("a place's base is not its own content: %s", rule)
	}
	// the bands of a large text keep their rows: 2 under 17em, 4 under 9.5em (the fallback of the one row)
	for _, want := range []string{"@media (max-width: 16.99em) { body { --bar-h: 128px; }", "@media (max-width: 9.49em) { body { --bar-h: 224px; }"} {
		if !strings.Contains(css, want) {
			t.Errorf("the band %q is gone", want)
		}
	}
	// under 22em the gap and the side padding of the pill are smaller (nothing else of the bar changes: the 44 px of a place and the 5 px of the bar stay)
	m := regexp.MustCompile(`@media \(max-width: 21\.99em\) \{ :root \{ --nav-gap: (\d+)px; --nav-side: (\d+)px; \} \}`).FindStringSubmatch(css)
	if m == nil {
		t.Fatal("no smaller gaps under 22em")
	}
	gap, side := atoi(t, m[1]), atoi(t, m[2])
	if gap >= 13 || side >= 20 || gap < 6 || side < 10 {
		t.Errorf("under 22em: gap %d (13 at the normal size), side %d (20): not smaller, or so small that the pill is cramped", gap, side)
	}
	// the budget of the narrowest phone, in the numbers of the stylesheet: a pill (2 sides, the icon, the gap, the word) and three places of 44 px must fit 320 px less the bar's two gaps of 12 px,
	// its border and padding; the word of the longest name ("Ana sayfa", 15 px, weight 600) is taken as 10 px a letter, which is wider than the product's font
	inner := 320 - 2*12 - 2 - 2*5
	if pill := 2*side + 24 + gap + 9*10; pill+3*44 > inner {
		t.Errorf("at 320 px the pill (%d) and three places (132) do not fit %d", pill, inner)
	}
}

func atoi(t *testing.T, s string) int {
	t.Helper()
	n := 0
	for _, c := range s {
		n = n*10 + int(c-'0')
	}
	return n
}
