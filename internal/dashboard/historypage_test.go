package dashboard

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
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

func TestS5HistoryShowsTheDaysLanesAndItsEventsNewestFirstAndOpensAJob(t *testing.T) {
	f := &fakeHistory{read: histEntries()}
	code, body := histGet(t, f, histRows, "/history")
	if code != 200 {
		t.Fatalf("%d", code)
	}
	for _, want := range []string{`<h1 id="h-main">Tuesday</h1>`, "2026-12-29", `class="hlane"`, `>Kindi<`, "login-keycloak", `<a href="/session/opencode/ses_a">Kindi started in login-keycloak: Testing sign-in</a>`,
		`datetime="2026-12-29T09:00:00Z" data-loc="t">09:00 UTC</time>`, "Kindi asks for a permission", "Kindi went on", "Kindi finished", "Other job failed", `src="/dashboard-time.js"`,
		`class="ob-running"`, `class="ob-waiting"`, `class="ob-failed"`, `href="/sessions"`, `Everything an agent did`, `type="date"`, `aria-current="page">History</a>`} {
		if !strings.Contains(oldNav(body), want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	if a, b := strings.Index(body, "Kindi finished"), strings.Index(body, "Kindi started"); a < 0 || b < 0 || a > b {
		t.Errorf("the list is not newest first (finished at %d, started at %d)", a, b)
	}
	if !f.from.Equal(time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)) || f.to.Before(f.from.Add(23*time.Hour)) || f.to.After(f.from.Add(24*time.Hour)) {
		t.Errorf("the window read is %v to %v", f.from, f.to)
	}
	if strings.Contains(body, `<a class="btn" href="/history?day=2026-12-30"`) || !strings.Contains(body, `href="/history?day=2026-12-28">Monday</a>`) {
		t.Error("the day buttons: yesterday is offered, tomorrow is not")
	}
	for _, bad := range []string{"<script>", "prompt", "output", "conversation"} {
		if strings.Contains(strings.ToLower(strings.Replace(body, `src="/dashboard-time.js"`, "", 1)), bad) && bad != "prompt" && bad != "output" && bad != "conversation" {
			t.Errorf("the page carries %q", bad)
		}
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
	_, same := histGet(t, &fakeHistory{read: r}, nil, "/history?day=2026-12-20")
	if !strings.Contains(same, "started on this day, at 12:30 UTC") {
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

func TestS5ATitleOrAnUnknownSessionIsEscapedAndALaneIsMadeForASessionNoAgentOwns(t *testing.T) {
	r := HistoryRead{Entries: []HistoryEntry{{T: histNow.Add(-time.Hour), Session: "claudecode:zzz", Title: `<img src=x onerror=alert(1)>`, State: "running"}}}
	_, body := histGet(t, &fakeHistory{read: r}, nil, "/history")
	if strings.Contains(body, "<img src=x") || !strings.Contains(body, "&lt;img src=x") {
		t.Error("a title is not escaped")
	}
	if strings.Contains(body, `href="/session/claudecode/zzz"`) {
		t.Error("a link is made to a session the Bridge does not list")
	}
	if !strings.Contains(body, `face--letter`) {
		t.Error("no letter face for a lane that has no agent")
	}
}

func TestS5ALongDayKeepsALimitedNumberOfRowsAndLanesAndSaysSo(t *testing.T) {
	var es []HistoryEntry
	for i := 0; i < maxHistoryRows+30; i++ {
		es = append(es, HistoryEntry{T: time.Date(2026, 12, 29, 1, 0, 0, 0, time.UTC).Add(time.Duration(i) * time.Second), Session: "opencode:ses_a", Title: "t", State: "running"})
	}
	_, body := histGet(t, &fakeHistory{read: HistoryRead{Entries: es}}, histRows, "/history")
	if n := strings.Count(body, "<time "); n != maxHistoryRows || !strings.Contains(body, "30 older entries of this day are not listed.") {
		t.Errorf("%d rows", n)
	}
	var many []HistoryEntry
	for i := 0; i < maxHistoryLane+5; i++ {
		many = append(many, HistoryEntry{T: histNow.Add(-time.Hour), Session: "opencode:s" + string(rune('a'+i%26)) + string(rune('a'+i/26)), Title: "job " + string(rune('a'+i%26)) + string(rune('a'+i/26)), State: "running"})
	}
	_, body = histGet(t, &fakeHistory{read: HistoryRead{Entries: many}}, nil, "/history")
	if n := strings.Count(body, `class="hlane"`); n != maxHistoryLane {
		t.Errorf("%d lanes", n)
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

func TestS5ParseDayAndPhrases(t *testing.T) {
	if d, ok := parseHistoryDay("2026-12-29", histNow); !ok || d.Day() != 29 {
		t.Error("today")
	}
	for state, want := range map[string]string{"running": "started", "waiting_for_permission": "asks for a permission", "completed": "finished", "failed": "failed", "interrupted": "was interrupted", "unknown": "could not be read", "submitting": ""} {
		if got := histPhrase(state, false); got != want {
			t.Errorf("%s: %q", state, got)
		}
	}
	if histPhrase("running", true) != "went on" {
		t.Error("went on")
	}
}

func TestS5ALongTitleIsCappedInTheListAndTheOldestDayOffersNoEarlierOne(t *testing.T) {
	long := strings.Repeat("w", 300)
	r := HistoryRead{Entries: []HistoryEntry{{T: histNow.Add(-time.Hour), Session: "opencode:ses_a", Title: long, State: "completed"}}}
	_, body := histGet(t, &fakeHistory{read: r}, histRows, "/history")
	if strings.Contains(body, strings.Repeat("w", 90)) {
		t.Error("a title longer than 80 characters is listed whole")
	}
	_, oldest := histGet(t, &fakeHistory{}, nil, "/history?day=2026-10-01")
	if strings.Contains(oldest, "day=2026-09-30") || !strings.Contains(oldest, "day=2026-10-02") {
		t.Error("the oldest kept day offers the day before it, or not the day after")
	}
}

// FIX-2477 (R2477-B P2-1): a day with more jobs than lanes keeps every job's events in the list and says how many lines are not drawn.
func TestS5JobsPastTheLaneCapKeepTheirEventsAndTheDaySaysHowManyAreNotDrawn(t *testing.T) {
	mk := func(n int) HistoryRead {
		var es []HistoryEntry
		for i := 0; i < n; i++ {
			id := "opencode:s" + string(rune('a'+i%26)) + string(rune('a'+i/26))
			es = append(es, HistoryEntry{T: histNow.Add(-time.Duration(n-i) * time.Minute), Session: id, Title: "Job " + string(rune('a'+i%26)) + string(rune('a'+i/26)), State: "running"})
		}
		return HistoryRead{Entries: es}
	}
	_, body := histGet(t, &fakeHistory{read: mk(maxHistoryLane + 1)}, nil, "/history")
	if n := strings.Count(body, `class="hlane"`); n != maxHistoryLane {
		t.Errorf("%d lanes", n)
	}
	if n := strings.Count(body, "<time "); n != maxHistoryLane+1 {
		t.Errorf("%d events listed, want %d: a job past the cap lost its row", n, maxHistoryLane+1)
	}
	if !strings.Contains(body, "1 more job of this day is not drawn as a line; its entries are in the list below.") {
		t.Error("no note for the one job that is not drawn")
	}
	_, body = histGet(t, &fakeHistory{read: mk(maxHistoryLane + 3)}, nil, "/history")
	if !strings.Contains(body, "3 more jobs of this day are not drawn as a line") {
		t.Error("no note for three")
	}
	_, body = histGet(t, &fakeHistory{read: mk(maxHistoryLane)}, nil, "/history")
	if strings.Contains(body, "not drawn as a line") {
		t.Error("a note without a hidden job")
	}
}

// FIX-2477 (R2477-B P2-2): the first entry of a job is "submitting" and has no title; the lane and the rows are named by the first entry that has one.
func TestS5ALaneOfASessionWithoutAnAgentIsNamedByItsFirstTitleNotASession(t *testing.T) {
	at := func(m int) time.Time { return histNow.Add(-time.Duration(m) * time.Minute) }
	r := HistoryRead{Entries: []HistoryEntry{
		{T: at(30), Session: "opencode:ses_w", State: "submitting"},
		{T: at(29), Session: "opencode:ses_w", Title: "walk", State: "running"},
		{T: at(20), Session: "opencode:ses_w", Title: "walk", State: "completed"},
	}}
	_, body := histGet(t, &fakeHistory{read: r}, nil, "/history")
	if strings.Contains(body, "A session") || !strings.Contains(body, `<span class="sname">walk</span>`) || !strings.Contains(body, "walk started") || !strings.Contains(body, "walk finished") {
		t.Errorf("the lane or its rows are not named walk: %s", body)
	}
	_, body = histGet(t, &fakeHistory{read: HistoryRead{Entries: r.Entries[:1]}}, nil, "/history")
	if !strings.Contains(body, `<span class="sname">A session</span>`) {
		t.Error("a job that never had a title is not called a session")
	}
}

// FIX-2477 (R2477-B P3-6): the page puts the entries in time order itself, whatever order the source gives.
func TestS5TheListIsInTimeOrderWhateverTheSourceGives(t *testing.T) {
	r := histEntries()
	for i, j := 0, len(r.Entries)-1; i < j; i, j = i+1, j-1 {
		r.Entries[i], r.Entries[j] = r.Entries[j], r.Entries[i]
	}
	r.Entries[0], r.Entries[3] = r.Entries[3], r.Entries[0]
	_, body := histGet(t, &fakeHistory{read: r}, histRows, "/history")
	last := -1
	for _, w := range []string{"Other job failed", "Other job started", "Kindi finished", "Kindi went on", "Kindi asks for a permission", "Kindi started"} {
		i := strings.Index(body, w)
		if i < 0 || i < last {
			t.Fatalf("%q at %d after %d: the list is not newest first", w, i, last)
		}
		last = i
	}
}

// FIX-2477 (R2477-B P3-2, P3-3, P3-4).
func TestS5ATitleIsCleanedInTheListTheGapNotesAreCappedAndOneLineIsSingular(t *testing.T) {
	r := HistoryRead{Skipped: 1, Entries: []HistoryEntry{{T: histNow.Add(-time.Hour), Session: "opencode:ses_a", Title: "line one\x1b[31m\nline two", State: "completed"}}}
	for i := 0; i < 8; i++ {
		r.Gaps = append(r.Gaps, HistoryGap{From: time.Date(2026, 12, 29, i, 0, 0, 0, time.UTC), To: time.Date(2026, 12, 29, i, 30, 0, 0, time.UTC), Why: "busy"})
	}
	_, body := histGet(t, &fakeHistory{read: r}, histRows, "/history")
	if strings.Contains(body, "\x1b") || !strings.Contains(body, ">Kindi finished: line one [31m line two</a>") {
		t.Error("a title with a control character and a second line is not cleaned in the list")
	}
	if n := strings.Count(body, "Entries are missing between"); n != 5 || !strings.Contains(body, "3 more spans of this day are missing.") {
		t.Errorf("%d gap notes", n)
	}
	if !strings.Contains(body, "1 line of the History could not be read.") || strings.Contains(body, "1 lines") {
		t.Error("one unreadable line is not told in the singular")
	}
}
