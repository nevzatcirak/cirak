package dashboard

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/i18n"
)

type fakeHistory struct {
	read       HistoryRead
	err        error
	from, to   time.Time
	calls      int
	lastWindow string
}

func (f *fakeHistory) ReadHistory(_ context.Context, from, to time.Time) (HistoryRead, error) {
	f.calls++
	f.from, f.to = from, to
	return f.read, f.err
}

var histNow = time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)

func histGet(t *testing.T, h HistorySource, rows []Session, path string) (int, string) {
	t.Helper()
	o := Options{History: h, Now: func() time.Time { return histNow }, AgentWorkspaces: []AgentWorkspace{{Path: "/work/kindi", Label: "kindi", Project: "login-keycloak"}}}
	w := httptest.NewRecorder()
	NewHandlerOptions(&fakeSource{rows: rows}, nil, o).ServeHTTP(w, httptest.NewRequest("GET", path, nil))
	return w.Code, w.Body.String()
}

func histEntries() HistoryRead {
	at := func(h, m int) time.Time { return time.Date(2026, 12, 29, h, m, 0, 0, time.UTC) }
	return HistoryRead{Since: time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC), Entries: []HistoryEntry{
		{T: at(8, 0), Session: "opencode:ses_a", Title: "Testing sign-in", State: "running"},
		{T: at(8, 30), Session: "opencode:ses_a", Title: "Testing sign-in", State: "waiting_for_permission"},
		{T: at(8, 40), Session: "opencode:ses_a", Title: "Testing sign-in", State: "running"},
		{T: at(9, 0), Session: "opencode:ses_a", Title: "Testing sign-in", State: "completed"},
		{T: at(9, 10), Session: "opencode:ses_b", Title: "Other job", State: "running"},
		{T: at(9, 20), Session: "opencode:ses_b", Title: "Other job", State: "failed"},
	}}
}

var histRows = []Session{
	{Harness: "opencode", ID: "ses_a", Title: "x", Root: "/work/kindi", State: "idle"},
	{Harness: "opencode", ID: "ses_b", Title: "y", Root: "/work/other", State: "idle"},
}

func multiDay() HistoryRead {
	r := histEntries()
	d := func(day, h, m int) time.Time { return time.Date(2026, 12, day, h, m, 0, 0, time.UTC) }
	r.Entries = append([]HistoryEntry{
		{T: d(26, 14, 0), Session: "opencode:ses_a", Title: "Old job", State: "running"},
		{T: d(26, 15, 5), Session: "opencode:ses_a", Title: "Old job", State: "completed"},
		{T: d(28, 9, 0), Session: "opencode:ses_a", Title: "Yesterday job", State: "running"},
		{T: d(28, 9, 42), Session: "opencode:ses_a", Title: "Yesterday job", State: "completed"},
	}, r.Entries...)
	return r
}

// LAYOUT-4 (#3131, D254 point 9): days one under the other, the newest first; a row is an agent, what it did, how it ended and how long it took.
func TestHistoryListsSeveralDaysUnderEachOtherWithAnOutcomeAndADuration(t *testing.T) {
	f := &fakeHistory{read: multiDay()}
	code, body := histGet(t, f, histRows, "/history")
	if code != 200 {
		t.Fatalf("%d", code)
	}
	last := -1
	for _, w := range []string{`<h1 id="h-main">History</h1>`, `<h2 class="days-h">Today</h2>`, `<h2 class="days-h">Yesterday</h2>`, `<h2 class="days-h">Saturday, 26 December</h2>`} {
		i := strings.Index(body, w)
		if i < 0 || i < last {
			t.Fatalf("%q at %d after %d", w, i, last)
		}
		last = i
	}
	for _, want := range []string{`<a class="days-row" href="/session/opencode/ses_a">`, `<span class="days-name">Kindi</span><span class="days-job">Testing sign-in</span>`, `<span class="days-out ">done</span><span class="days-took">1 h</span>`,
		`<span class="days-out ob-failed">failed</span><span class="days-took">10 min</span>`, `<span class="days-job">Yesterday job</span>`, `<span class="days-took">42 min</span>`, `<span class="days-took">1 h 5 min</span>`, `href="/sessions"`, `rel="stylesheet" href="/dashboard-days.css"`} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	if !f.from.Equal(time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)) || f.to.Before(time.Date(2026, 12, 29, 23, 0, 0, 0, time.UTC)) {
		t.Errorf("the window read is %v to %v: seven days", f.from, f.to)
	}
	for _, bad := range []string{"hlane", "went through the Bridge", "by the UTC day", "hevents"} {
		if strings.Contains(body, bad) {
			t.Errorf("the page still carries %q", bad)
		}
	}
	if strings.Contains(body, "<script>") {
		t.Error("an unescaped value")
	}
}

func TestHistoryOlderGoesSevenDaysBackKeepsTheProjectAndStopsAtTheOldestKeptDay(t *testing.T) {
	_, body := histGet(t, &fakeHistory{read: multiDay()}, histRows, "/history")
	if !strings.Contains(body, `<a class="btn" href="/history?day=2026-12-22">Older</a>`) {
		t.Error("no Older, or not the day before the seven")
	}
	_, body = histGet(t, &fakeHistory{read: multiDay()}, histRows, "/history?day=2026-12-20&project=login-keycloak")
	if !strings.Contains(body, `href="/history?day=2026-12-13&amp;project=login-keycloak">Older`) {
		t.Errorf("Older drops the project: %s", body)
	}
	f := &fakeHistory{}
	histGet(t, f, nil, "/history?day=2026-10-03")
	if !f.from.Equal(time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("the window starts %v: before the oldest kept day", f.from)
	}
	_, oldest := histGet(t, &fakeHistory{}, nil, "/history?day=2026-10-01")
	if strings.Contains(oldest, ">Older<") {
		t.Error("the oldest kept day offers an older one")
	}
}

func TestHistoryProjectSwitchKeepsOneProjectsRowsAndNamesAllOfThem(t *testing.T) {
	f := &fakeHistory{read: multiDay()}
	_, body := histGet(t, f, histRows, "/history?project=login-keycloak")
	for _, want := range []string{`<nav class="days-switch" aria-label="Projects">`, `<a href="/history">All</a>`, `<a href="/history?project=login-keycloak" aria-current="page">login-keycloak</a>`} {
		if !strings.Contains(body, want) {
			t.Errorf("lacks %q", want)
		}
	}
	if strings.Contains(body, "Other job") {
		t.Error("a row of another project is listed")
	}
	_, none := histGet(t, f, histRows, "/history?project=nothing")
	if strings.Contains(none, `class="days-row"`) || strings.Contains(none, "<script>") {
		t.Error("an unknown project lists rows")
	}
	_, all := histGet(t, f, histRows, "/history")
	if strings.Contains(all, `class="days-switch"`) {
		t.Error("a switch with one project")
	}
}

func TestS5ADayIsChosenByAClosedDateAndAnythingElseIsToday(t *testing.T) {
	f := &fakeHistory{read: HistoryRead{Since: histNow.AddDate(0, 0, -30)}}
	for _, c := range []struct {
		q       string
		day     string
		refused bool
	}{
		{"", "2026-12-29", false}, {"?day=2026-12-28", "2026-12-28", false}, {"?day=2026-10-01", "2026-10-01", false},
		{"?day=2026-09-30", "2026-12-29", true}, {"?day=2026-12-30", "2026-12-29", true}, {"?day=nonsense", "2026-12-29", true}, {"?day=2026-1-5", "2026-12-29", true},
		{"?day=2026-12-28%00", "2026-12-29", true}, {"?day=<script>", "2026-12-29", true},
	} {
		code, body := histGet(t, f, nil, "/history"+c.q)
		if code != 200 || !strings.Contains(body, `value="`+c.day+`"`) {
			t.Errorf("%q: %d, want day %s", c.q, code, c.day)
		}
		if got := strings.Contains(body, "outside the last 90 days"); got != c.refused {
			t.Errorf("%q: the refusal note is %v, want %v", c.q, got, c.refused)
		}
		if strings.Contains(body, "<script>") {
			t.Errorf("%q: an unescaped value", c.q)
		}
	}
}

func TestS5HistoryIsHonestAboutDaysBeforeItBeganGapsAndLinesItCouldNotRead(t *testing.T) {
	r := HistoryRead{Since: time.Date(2026, 12, 20, 12, 30, 0, 0, time.UTC), Skipped: 3, Truncated: true,
		Gaps: []HistoryGap{{From: time.Date(2026, 12, 29, 3, 0, 0, 0, time.UTC), To: time.Date(2026, 12, 29, 4, 0, 0, 0, time.UTC), Why: "full"}}}
	_, before := histGet(t, &fakeHistory{read: r}, nil, "/history?day=2026-12-10")
	if !strings.Contains(before, "The History was started on 20 December 2026. Nothing was kept before that day.") || !strings.Contains(before, "Nothing ran on this day.") {
		t.Errorf("a day before the History began is not said so: %s", before)
	}
	_, same := histGet(t, &fakeHistory{read: r}, nil, "/history?day=2026-12-14")
	if !strings.Contains(same, "started on this day, at 12:30 UTC") && !strings.Contains(same, "The History was started on 20 December 2026.") {
		t.Error("the day it began is not said so")
	}
	_, later := histGet(t, &fakeHistory{read: r}, nil, "/history")
	for _, want := range []string{"Entries are missing between 03:00 and 04:00 UTC: the History was full.", "3 lines of the History could not be read.", "more entries than the page reads"} {
		if !strings.Contains(later, want) {
			t.Errorf("lacks %q", want)
		}
	}
	if strings.Contains(later, "Nothing was kept before") {
		t.Error("a day after the start says it knows nothing")
	}
}

func TestS5WithoutAStoreOrWithAFailingOneThePageSaysSoAndNothingIsInvented(t *testing.T) {
	code, body := histGet(t, nil, histRows, "/history")
	if code != 200 || !strings.Contains(body, "The History is not kept on this Bridge") || strings.Contains(body, "hlane") {
		t.Errorf("no store: %d", code)
	}
	code, body = histGet(t, &fakeHistory{err: errors.New("disk /var/secret/x")}, histRows, "/history")
	if code != http.StatusServiceUnavailable || !strings.Contains(body, "could not be read just now") || strings.Contains(body, "/var/secret") {
		t.Errorf("failing store: %d", code)
	}
}

func TestS5RouteIsGetHeadOnlyAndTheOldListStaysWithItsFilters(t *testing.T) {
	h := NewHandlerOptions(&fakeSource{rows: histRows}, nil, Options{History: &fakeHistory{}, Now: func() time.Time { return histNow }})
	for _, m := range []string{"POST", "PUT", "DELETE", "PATCH"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(m, "/history", nil))
		if w.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s: %d", m, w.Code)
		}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/sessions?archived=1", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `<h1 id="h-main">Sessions</h1>`) {
		t.Errorf("the sessions list is gone: %d", w.Code)
	}
}

func TestHistoryATitleOrAnUnknownSessionIsEscapedAndGetsALetterFace(t *testing.T) {
	r := HistoryRead{Entries: []HistoryEntry{{T: histNow.Add(-time.Hour), Session: "claudecode:zzz", Title: `<img src=x onerror=alert(1)>`, State: "running"}}}
	_, body := histGet(t, &fakeHistory{read: r}, nil, "/history")
	if strings.Contains(body, "<img src=x") || !strings.Contains(body, "&lt;img src=x") {
		t.Error("a title is not escaped")
	}
	if strings.Contains(body, `href="/session/claudecode/zzz"`) || !strings.Contains(body, `face--letter`) {
		t.Error("a link to a session the Bridge does not list, or no letter face")
	}
}

func TestHistoryALongListKeepsALimitedNumberOfRows(t *testing.T) {
	var es []HistoryEntry
	for i := 0; i < maxHistoryRows+30; i++ {
		es = append(es, HistoryEntry{T: histNow.Add(-time.Hour + time.Duration(i)*time.Second), Session: "opencode:s" + strings.Repeat("a", 1+i/26) + string(rune('a'+i%26)), Title: "t", State: "running"})
	}
	_, body := histGet(t, &fakeHistory{read: HistoryRead{Entries: es}}, nil, "/history")
	if n := strings.Count(body, `class="days-row"`); n != maxHistoryRows {
		t.Errorf("%d rows", n)
	}
}

func TestHistoryALongTitleIsCappedAndAControlCharacterIsCleaned(t *testing.T) {
	long := strings.Repeat("w", 300)
	r := HistoryRead{Entries: []HistoryEntry{{T: histNow.Add(-time.Hour), Session: "opencode:ses_a", Title: long, State: "completed"}}}
	_, body := histGet(t, &fakeHistory{read: r}, histRows, "/history")
	if strings.Contains(body, strings.Repeat("w", 90)) {
		t.Error("a title longer than 80 characters is listed whole")
	}
	r = HistoryRead{Skipped: 1, Entries: []HistoryEntry{{T: histNow.Add(-time.Hour), Session: "opencode:ses_a", Title: "line one\x1b[31m\nline two", State: "completed"}}}
	for i := 0; i < 8; i++ {
		r.Gaps = append(r.Gaps, HistoryGap{From: time.Date(2026, 12, 29, i, 0, 0, 0, time.UTC), To: time.Date(2026, 12, 29, i, 30, 0, 0, time.UTC), Why: "busy"})
	}
	_, body = histGet(t, &fakeHistory{read: r}, histRows, "/history")
	if strings.Contains(body, "\x1b") || !strings.Contains(body, ">line one [31m line two<") {
		t.Error("a title with a control character and a second line is not cleaned")
	}
	if n := strings.Count(body, "Entries are missing between"); n != 5 || !strings.Contains(body, "3 more spans of this day are missing.") {
		t.Errorf("%d gap notes", n)
	}
	if !strings.Contains(body, "1 line of the History could not be read.") || strings.Contains(body, "1 lines") {
		t.Error("one unreadable line is not told in the singular")
	}
}

// FIX-2477 (R2477-B P2-2): the first entry of a job is "submitting" and has no title; the row is named by the first entry that has one.
func TestHistoryASessionWithoutAnAgentIsNamedByItsFirstTitleNotASession(t *testing.T) {
	at := func(m int) time.Time { return histNow.Add(-time.Duration(m) * time.Minute) }
	r := HistoryRead{Entries: []HistoryEntry{
		{T: at(30), Session: "opencode:ses_w", State: "submitting"},
		{T: at(29), Session: "opencode:ses_w", Title: "walk", State: "running"},
		{T: at(20), Session: "opencode:ses_w", Title: "walk", State: "completed"},
	}}
	_, body := histGet(t, &fakeHistory{read: r}, nil, "/history")
	if !strings.Contains(body, `<span class="days-name">walk</span>`) || strings.Count(body, `class="days-row"`) != 1 {
		t.Errorf("the row is not named walk: %s", body)
	}
	_, body = histGet(t, &fakeHistory{read: HistoryRead{Entries: r.Entries[:1]}}, nil, "/history")
	if strings.Contains(body, `class="days-row"`) {
		t.Error("a job that never left submitting is listed")
	}
}

// the rows of a day are in time order whatever order the source gives
func TestHistoryRowsAreNewestFirstWhateverTheSourceGives(t *testing.T) {
	r := histEntries()
	for i, j := 0, len(r.Entries)-1; i < j; i, j = i+1, j-1 {
		r.Entries[i], r.Entries[j] = r.Entries[j], r.Entries[i]
	}
	_, body := histGet(t, &fakeHistory{read: r}, histRows, "/history")
	if a, b := strings.Index(body, "Other job"), strings.Index(body, "Testing sign-in"); a < 0 || b < 0 || a > b {
		t.Errorf("the rows are not newest first (%d, %d)", a, b)
	}
}

func TestHistoryParseDayAndTheTimes(t *testing.T) {
	if d, ok := parseHistoryDay("2026-12-29", histNow); !ok || d.Day() != 29 {
		t.Error("today")
	}
	for d, want := range map[time.Duration]string{0: "1 min", time.Second: "1 min", 42 * time.Minute: "42 min", time.Hour: "1 h", 65 * time.Minute: "1 h 5 min", 125 * time.Minute: "2 h 5 min"} {
		if got := histTook(i18n.EN, d); got != want {
			t.Errorf("%v: %q, want %q", d, got, want)
		}
	}
}
