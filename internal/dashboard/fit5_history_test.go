package dashboard

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// CONSOLE-FIT-5 (C-History): the workspace under the agent's name, the job's words on the bars on a desktop, "Another day" behind a quiet link, the sentences not
// underlined, and "by the UTC day" said only to a reader whose zone is not UTC.

func TestFit5HistoryNamesTheWorkspaceAndWritesTheJobsOnTheBars(t *testing.T) {
	code, body := settingsGet(t, fitHandler(), "/history")
	if code != 200 {
		t.Fatal(code)
	}
	for _, want := range []string{
		`<span class="sname">Kindi</span><span class="akind" lang="en">Security</span><span class="label">login-keycloak</span>`,
		`<span class="sname">Hopper</span><span class="akind" lang="en">Fixes</span><span class="label">stuck-worker</span>`,
		`<span class="sname">Popper</span><span class="akind" lang="en">Tests</span><span class="label">stuck-worker</span>`,
		`Kindi started in login-keycloak: Read the sign-in code`,
		`<text class="hseg-words" visibility="hidden" x="6" y="50%">Read the sign-in code</text>`,
		`<text class="hseg-words" visibility="hidden" x="6" y="50%">Testing with Keycloak</text>`,
		`<text class="hseg-words" visibility="hidden" x="6" y="50%">Found the cause and fixed it</text>`,
		`<details class="hist-pick"><summary>Another day</summary><form method="get" action="/history">`,
		`<p class="label hist-date" data-utc-day="2026-12-29T00:00:00Z" data-date="2026-12-29">2026-12-29, by the UTC day</p>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %s", want)
		}
	}
	if strings.Contains(body, `<span class="label">cirak</span>`) || strings.Contains(body, "started in cirak") {
		t.Error("the project is said where the workspace belongs")
	}
	if strings.Contains(body, `<label for="hday">Another day</label>`) {
		t.Error("the day picker is still open on the page")
	}
	// the bars are in percent of the day, inside it, never squeezed by a viewBox (the words would be)
	if strings.Contains(noHeader(body), "viewBox") || strings.Contains(body, `preserveAspectRatio="none"`) {
		t.Error("the bars are drawn in a stretched viewBox")
	}
	for _, m := range regexp.MustCompile(`<svg x="([0-9.]+)%" width="([0-9.]+)%"`).FindAllStringSubmatch(body, -1) {
		x, _ := strconv.ParseFloat(m[1], 64)
		w, _ := strconv.ParseFloat(m[2], 64)
		if x < 0 || w < 0.4 || x+w > 100.001 {
			t.Errorf("a bar outside the day: x %v w %v", x, w)
		}
	}
	// the window is 18:00 to now (21:00): 18:10 is 5.56% of it, the hours are marked, the right end says Now; Kindi runs now, Hopper waits now
	for _, want := range []string{`<svg x="5.56%"`, `<text x="0.00%" y="70%" data-at="2026-12-29T18:00:00Z">18:00</text><text x="33.33%" y="70%" data-at="2026-12-29T19:00:00Z">19:00</text><text x="66.67%" y="70%" data-at="2026-12-29T20:00:00Z">20:00</text><text x="100%" y="70%" text-anchor="end">Now</text>`,
		`<line class="tl-base" x1="33.33%" y1="0" x2="33.33%" y2="100%"/>`, `<span><span class="label" data-utc>UTC</span></span><svg class="hlane-ticks">`} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %s", want)
		}
	}
	if n := strings.Count(body, `class="hseg-now"`); n != 2 {
		t.Errorf("%d bars drawn as now, want Kindi's and Hopper's", n)
	}
}

func TestFit5HistoryWritesNoWordsForAWaitOrASessionNoAgentOwns(t *testing.T) {
	_, body := histGet(t, &fakeHistory{read: histEntries()}, histRows, "/history")
	lanes := between(t, body, `<ul class="hlanes"`, `</ul>`)
	other := lanes[strings.LastIndex(lanes, `<li class="hlane">`):]
	if !strings.Contains(other, "Other") || strings.Contains(other, "hseg-words") {
		t.Errorf("a session no agent owns has words on its bar: %s", other)
	}
	kindi := lanes[:strings.LastIndex(lanes, `<li class="hlane">`)]
	if !strings.Contains(kindi, `<rect class="ob-waiting" width="100%" height="100%" rx="4"/><text class="hseg-words" visibility="hidden" x="6" y="50%">Asked for a permission</text>`) {
		t.Errorf("the wait does not say it waits: %s", kindi)
	}
}

func TestFit5TheWorkspaceOfARootIsNeverGuessed(t *testing.T) {
	id1, id2 := "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa", "ws_bbbbbbbbbbbbbbbbbbbbbbbbbb"
	l := agentPlaceList{{id1, "/work/kindi", "one"}, {id2, "/work/kindi", "two"}, {id2, "/work/hopper", "two"}, {id1, "work/rel", "rel"}}
	for root, want := range map[string]string{
		"/srv/" + id2 + "/work/kindi": "two", // the ID says which
		"/srv/" + id1 + "/work/kindi": "one", // the ID says which, though another entry came first
		"/work/kindi":                 "",    // two workspaces could have it
		"/work/hopper":                "two", // one could
		"/x/work/hopper":              "two", // one could
		"/work/xhopper":               "",    // not the directory, only its end
		"/x/work/rel":                 "",    // a directory that is not absolute is never matched
		"work/hopper":                 "",    // a root that is not absolute
		"/a/../work/hopper":           "",    // nor one that is not clean
		"/work/hopper/":               "",    // nor this
		"/work/popper":                "",    // nobody's
	} {
		if got := l.of(root); got != want {
			t.Errorf("%s: %q, want %q", root, got, want)
		}
	}
	if (agentPlaceList{{id1, "/work/a", "x"}, {id2, "/work/a", "x"}}).of("/work/a") != "x" {
		t.Error("two entries of the same workspace name are one answer")
	}
	if (histWho{project: "p"}).where() != "p" || (histWho{project: "p", workspace: "w"}).where() != "w" {
		t.Error("where: the workspace first, else the project")
	}
}

func TestFit5HistorySentencesAreNotUnderlinedAndTheWordsAreForADesktop(t *testing.T) {
	css := mustAsset(t, "assets/dashboard.css")
	for _, want := range []string{".hevents a { color: inherit; }", "a { color: var(--text); text-decoration: none;", "a:hover, a:focus-visible, .label a, .soon a { text-decoration: underline; }", ".hseg-words { display: none; }"} {
		if !strings.Contains(css, want) {
			t.Errorf("dashboard.css lacks %s", want)
		}
	}
}

// CONSOLE-FIT-6: with the script the reader's zone is known: every time is written in it, 24 hours, "UTC" goes, and the day line says when the UTC day starts in the reader's time
// (nothing more for a reader in UTC).
func TestFit6TheScriptWritesTheReadersTimeAndDropsUTC(t *testing.T) {
	dom := withID(node("main", nil,
		withID(node("p", map[string]string{"data-utc-day": "2026-12-29T00:00:00Z", "data-date": "2026-12-29"}), "day"),
		withID(withText(node("span", map[string]string{"data-utc": ""}), "UTC"), "utc"),
		withID(withText(node("text", map[string]string{"data-at": "2026-12-29T18:00:00Z"}), "18:00"), "tick"),
		withID(withText(node("time", map[string]string{"datetime": "2026-12-29T20:41:00Z", "data-loc": "t"}), "20:41 UTC"), "t"),
		withID(withText(node("time", map[string]string{"datetime": "2026-12-29T20:41:00Z", "data-loc": "dt"}), "x"), "dt"),
	), "content")
	read := []string{"day", "utc", "tick", "t", "dt"}
	for _, c := range []struct{ tz, day, tick, tm, dt string }{
		{"UTC", "2026-12-29", "18:00", "20:41", "Dec 29, 20:41"},
		{"Europe/Istanbul", "2026-12-29, from 03:00 to 03:00 your time", "21:00", "23:41", "Dec 29, 23:41"},
		{"America/New_York", "2026-12-29, from 19:00 to 19:00 your time", "13:00", "15:41", "Dec 29, 15:41"},
	} {
		res := runJS(t, map[string]any{"dom": dom, "scripts": []string{scriptTime}, "tz": c.tz, "steps": []any{map[string]any{"read": read}}})
		if got := res.el(t, 0, "day").Text; got != c.day {
			t.Errorf("%s: the day line says %q, want %q", c.tz, got, c.day)
		}
		if !res.el(t, 0, "utc").Hidden {
			t.Errorf("%s: UTC is still said", c.tz)
		}
		for id, want := range map[string]string{"tick": c.tick, "t": c.tm, "dt": c.dt} {
			if got := res.el(t, 0, id).Text; got != want {
				t.Errorf("%s: %s says %q, want %q (24 hours, the reader's zone)", c.tz, id, got, want)
			}
		}
	}
	// a time the script cannot read keeps the server's words
	bad := withID(node("main", nil, withID(withText(node("time", map[string]string{"datetime": "soon", "data-loc": "t"}), "20:41 UTC"), "t")), "content")
	if res := runJS(t, map[string]any{"dom": bad, "scripts": []string{scriptTime}, "steps": []any{map[string]any{"read": []string{"t"}}}}); res.el(t, 0, "t").Text != "20:41 UTC" {
		t.Error("an unreadable time was rewritten")
	}
}

// A mark at the very end of the day stays inside it: its least width is taken from before it, not after.
func TestFit5AMarkAtTheEndOfTheDayStaysInIt(t *testing.T) {
	end := time.Date(2026, 12, 28, 23, 59, 50, 0, time.UTC)
	r := HistoryRead{Entries: []HistoryEntry{{T: end.Add(-time.Second), Session: "opencode:ses_a", Title: "Late", State: "running"}, {T: end, Session: "opencode:ses_a", Title: "Late", State: "failed"}}}
	_, body := histGet(t, &fakeHistory{read: r}, histRows, "/history?day=2026-12-28")
	n := 0
	for _, m := range regexp.MustCompile(`<svg x="([0-9.]+)%" width="([0-9.]+)%"`).FindAllStringSubmatch(body, -1) {
		x, _ := strconv.ParseFloat(m[1], 64)
		w, _ := strconv.ParseFloat(m[2], 64)
		if n++; x+w > 100.001 || x < 99 {
			t.Errorf("x %v w %v", x, w)
		}
	}
	if n != 2 {
		t.Errorf("%d bars", n)
	}
	// CONSOLE-FIT-6: the right end of another day is an hour, which the script writes in the reader's zone
	if !strings.Contains(body, `<text x="100%" y="70%" text-anchor="end" data-at="2026-12-29T00:00:00Z">24:00</text>`) {
		t.Error("the end of the day carries no time for the script")
	}
}

func TestFit5TheWindowIsTheBusyPartOfTheDay(t *testing.T) {
	day := time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)
	end := day.AddDate(0, 0, 1)
	at := func(h, m int) time.Time { return day.Add(time.Duration(h)*time.Hour + time.Duration(m)*time.Minute) }
	later := end.Add(48 * time.Hour)
	for _, c := range []struct {
		name                  string
		lo, hi, now, wlo, whi time.Time
		label                 string
	}{
		{"another day: whole hours around", at(9, 40), at(13, 5), later, at(9, 0), at(14, 0), "14:00"},
		{"on the hour stays", at(9, 0), at(13, 0), later, at(9, 0), at(13, 0), "13:00"},
		{"to the end of the day", at(22, 10), end, later, at(22, 0), end, "24:00"},
		{"today: to now", at(9, 40), at(10, 5), at(15, 30), at(9, 0), at(15, 30), "Now"},
		{"at least an hour", at(9, 10), at(9, 20), later, at(9, 0), at(10, 0), "10:00"},
		{"at least an hour, at now", at(0, 0), at(0, 20), at(0, 30), day, at(1, 0), "Now"},
		{"nothing drawn", end, day, later, day, end, "24:00"},
		{"before the day", day.Add(-time.Hour), at(3, 0), later, day, at(3, 0), "03:00"},
	} {
		lo, hi, label := histWindow(c.lo, c.hi, day, end, c.now)
		if !lo.Equal(c.wlo) || !hi.Equal(c.whi) || label != c.label {
			t.Errorf("%s: %v to %v %q", c.name, lo.Format("15:04"), hi.Format("15:04"), label)
		}
	}
	hours := func(ts []time.Time) string {
		var out []string
		for _, x := range ts {
			out = append(out, x.Format("15"))
		}
		return strings.Join(out, " ")
	}
	for _, c := range []struct {
		lo, hi time.Time
		want   string
	}{
		{at(18, 0), at(21, 0), "18 19 20"},
		{at(18, 30), at(21, 0), "19 20"},
		{at(9, 0), at(19, 0), "10 12 14 16"},
		{at(3, 0), at(19, 0), "03 06 09 12 15"},
		{day, end, "00 06 12 18"},
		{at(20, 0), at(20, 50), "20"},
	} {
		if got := hours(histTicks(c.lo, c.hi)); got != c.want {
			t.Errorf("%s to %s: %q, want %q", c.lo.Format("15:04"), c.hi.Format("15:04"), got, c.want)
		}
	}
}
