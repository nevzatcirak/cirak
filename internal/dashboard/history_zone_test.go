package dashboard

import (
	"bytes"
	"encoding/json"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/i18n"
)

// TRUTH-1 item 3 (#3176): the day of the History is the person's own day. The store's files are cut in UTC; the page cuts in the reader's zone (?tz=, a name the browser gives), and every address it
// makes carries the zone.

func zoneRead() HistoryRead {
	// 22:30 UTC on 28 Dec is 01:30 on 29 Dec in Istanbul (UTC+3), and 23:30 on 28 Dec in Lisbon-like UTC; 09:00 UTC on the 29th is 12:00 there
	at := func(day, h, m int) time.Time { return time.Date(2026, 12, day, h, m, 0, 0, time.UTC) }
	return HistoryRead{Since: time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC), Entries: []HistoryEntry{
		{T: at(28, 22, 30), Session: "opencode:ses_a", Title: "Late job", State: "running"},
		{T: at(28, 22, 50), Session: "opencode:ses_a", Title: "Late job", State: "completed"},
		{T: at(29, 9, 0), Session: "opencode:ses_b", Title: "Morning job", State: "running"},
		{T: at(29, 9, 20), Session: "opencode:ses_b", Title: "Morning job", State: "completed"},
	}}
}

func TestTheDayOfTheHistoryIsTheReadersOwnDay(t *testing.T) {
	f := &fakeHistory{read: zoneRead()}
	_, utc := histGet(t, f, histRows, "/history")
	i, j := strings.Index(utc, "Late job"), strings.Index(utc, "Morning job")
	if i < 0 || j < 0 || !strings.Contains(utc, "Yesterday") {
		t.Fatalf("in UTC the late job is yesterday's:\n%s", utc)
	}
	_, ist := histGet(t, &fakeHistory{read: zoneRead()}, histRows, "/history?tz=Europe/Istanbul")
	// in Istanbul both jobs are of the 29th: one section (Today), no "Yesterday" for the late job
	if strings.Count(ist, `class="days-day"`) != 1 || !strings.Contains(ist, "Late job") || !strings.Contains(ist, "Morning job") || strings.Contains(ist, "Yesterday</h2>") {
		t.Errorf("the reader's day:\n%s", ist)
	}
	// and the window asked of the store starts at the reader's midnight of the first day, not at UTC's
	g := &fakeHistory{read: zoneRead()}
	histGet(t, g, histRows, "/history?tz=Europe/Istanbul&day=2026-12-29")
	if want := time.Date(2026, 12, 23, 0, 0, 0, 0, time.FixedZone("x", 3*3600)); !g.from.Equal(want) {
		t.Errorf("the window starts %v, want %v", g.from, want)
	}
	if want := time.Date(2026, 12, 30, 0, 0, 0, 0, time.FixedZone("x", 3*3600)).Add(-time.Second); !g.to.Equal(want) {
		t.Errorf("the window ends %v, want %v", g.to, want)
	}
	// a day that is not today: the reader's midnights, whatever today is (the fallback to today must not hide a day read in UTC)
	h := &fakeHistory{read: zoneRead()}
	histGet(t, h, histRows, "/history?tz=Europe/Istanbul&day=2026-12-27")
	if want := time.Date(2026, 12, 21, 0, 0, 0, 0, time.FixedZone("x", 3*3600)); !h.from.Equal(want) {
		t.Errorf("day 27: the window starts %v, want %v", h.from, want)
	}
	if want := time.Date(2026, 12, 28, 0, 0, 0, 0, time.FixedZone("x", 3*3600)).Add(-time.Second); !h.to.Equal(want) {
		t.Errorf("day 27: the window ends %v, want %v", h.to, want)
	}
	// "today" is the reader's: at 10:00 UTC it is already the 30th on the island of Kiritimati (UTC+14)
	k := &fakeHistory{read: zoneRead()}
	histGet(t, k, histRows, "/history?tz=Pacific/Kiritimati")
	if want := time.Date(2026, 12, 31, 0, 0, 0, 0, time.FixedZone("x", 14*3600)).Add(-time.Second); !k.to.Equal(want) {
		t.Errorf("today for Kiritimati: the window ends %v, want %v", k.to, want)
	}
}

func TestEveryAddressOfTheHistoryCarriesTheZoneAndOnlyAZoneIsTaken(t *testing.T) {
	_, body := histGet(t, &fakeHistory{read: multiDay()}, histRows, "/history?tz=Europe/Istanbul&day=2026-12-20&project=login-keycloak")
	for _, want := range []string{"tz=Europe%2FIstanbul", `name="tz" value="Europe/Istanbul"`, `data-tz="Europe/Istanbul"`} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	// the older days' address keeps the project and the zone, in that order
	if !strings.Contains(body, "day=2026-12-13&amp;project=login-keycloak&amp;tz=Europe%2FIstanbul") {
		t.Errorf("the address of the older days:\n%s", body)
	}
	for _, bad := range []string{"Local", "Not/AZone", "../../etc", "Europe/Istanbul%0A", strings.Repeat("A", 100), "UTC+99", "a b", "Europe/Istanbul\nx"} {
		_, b := histGet(t, &fakeHistory{read: multiDay()}, histRows, "/history?tz="+url.QueryEscape(bad))
		if strings.Contains(b, "tz=") && !strings.Contains(b, `data-tz=""`) || strings.Contains(b, `name="tz"`) {
			t.Errorf("a zone that is none was taken: %q", bad)
		}
	}
	// no zone at all: the page as before, and its script asks once
	_, plain := histGet(t, &fakeHistory{read: multiDay()}, histRows, "/history")
	if !strings.Contains(plain, `data-hist data-tz=""`) || strings.Contains(plain, `name="tz"`) {
		t.Errorf("the page with no zone:\n%.600s", plain)
	}
}

func TestADayOfTheReadersZoneIsCountedInCalendarDaysAcrossAClockChange(t *testing.T) {
	loc, _ := historyZone("Europe/Berlin")
	// 2026-10-25 has 25 hours in Berlin: yesterday is still yesterday, and the day before is not "yesterday"
	today := time.Date(2026, 10, 26, 0, 0, 0, 0, loc)
	for d, want := range map[time.Time]string{time.Date(2026, 10, 26, 0, 0, 0, 0, loc): "Today", time.Date(2026, 10, 25, 0, 0, 0, 0, loc): "Yesterday"} {
		if got := histDayLabel(i18n.EN, d, today); got != want {
			t.Errorf("%v: %q, want %q", d, got, want)
		}
	}
	if got := histDayLabel(i18n.EN, time.Date(2026, 10, 24, 0, 0, 0, 0, loc), today); got == "Yesterday" || got == "Today" {
		t.Errorf("two days ago: %q", got)
	}
}

// the page's script asks for the reader's zone ONCE: a History page with no zone goes to the same address with ?tz=; a page that has one, or whose address has one (the server refused the name), stays, so that
// a zone the database does not know can never make a loop; no other page is touched.
func TestTheTimeScriptAsksForTheReadersZoneOnceAndNeverLoops(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node is not installed")
	}
	src, err := assets.ReadFile("assets/dashboard-time.js")
	if err != nil {
		t.Fatal(err)
	}
	run := func(tz, search string, hist bool, dataTZ string) []string {
		js := `const src=process.argv[1],search=process.argv[2],hist=process.argv[3]==='1',dataTZ=process.argv[4];
const calls=[];
const el={getAttribute:n=>n==='data-tz'?dataTZ:null,closest:()=>({lang:''})};
const document={getElementById:()=>null,querySelectorAll:()=>[],querySelector:s=>s==='[data-hist]'&&hist?el:null};
const location={search,replace(u){calls.push(u)}};
new Function('document','location',src)(document,location);
console.log(JSON.stringify(calls));`
		cmd := exec.Command("node", "-e", js, string(src), search, map[bool]string{true: "1", false: "0"}[hist], dataTZ)
		cmd.Env = append(os.Environ(), "TZ="+tz)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("node: %v\n%s", err, out)
		}
		var calls []string
		if err := json.Unmarshal(bytes.TrimSpace(out), &calls); err != nil {
			t.Fatalf("%s", out)
		}
		return calls
	}
	for name, c := range map[string]struct {
		tz, search, dataTZ string
		hist               bool
		want               []string
	}{
		"no zone in the address":      {"Europe/Istanbul", "", "", true, []string{"?tz=Europe%2FIstanbul"}},
		"the address has a day":       {"Europe/Istanbul", "?day=2026-12-29&project=x", "", true, []string{"?day=2026-12-29&project=x&tz=Europe%2FIstanbul"}},
		"the page has its zone":       {"Europe/Istanbul", "?tz=Europe%2FIstanbul", "Europe/Istanbul", true, nil},
		"the server refused the name": {"Europe/Istanbul", "?tz=Nope", "", true, nil},
		"the browser is in UTC":       {"UTC", "", "", true, nil},
		"another page":                {"Europe/Istanbul", "", "", false, nil},
	} {
		got := run(c.tz, c.search, c.hist, c.dataTZ)
		if strings.Join(got, "|") != strings.Join(c.want, "|") {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}
