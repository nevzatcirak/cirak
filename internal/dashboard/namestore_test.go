package dashboard

import (
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/crafts"
	"github.com/nevzatcirak/cirak/internal/i18n"
	"github.com/nevzatcirak/cirak/internal/steps"
)

// D270 (#3263): the name of a session is stored.

var storeNow = time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)

func storeAt(t *testing.T) (*nameStore, string) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "session-names.json")
	return newNameStore(p), p
}

// B's P2-1 of #3261: a terminal session (no time known) that is alone has a name; a new session with the same start name comes. Without the record the new one, whose time is known, comes before
// it and takes the name; with it the older keeps its name.
func TestANewTimedSessionNeverRenamesAnOlderTerminalSession(t *testing.T) {
	ids := collidingIDs(2)
	st, _ := storeAt(t)
	first := st.names([]nameIn{{ID: ids[0]}}, nil, storeNow)[ids[0]]
	got := st.names([]nameIn{{ID: ids[0]}, {ID: ids[1], Created: storeNow}}, nil, storeNow.Add(time.Minute))
	if got[ids[0]] != first || got[ids[1]] == first || got[ids[1]] == "" {
		t.Errorf("the older was %q, now %v", first, got)
	}
	// the same two without a record are the bug: the new one is first
	bare := sessionAgentNames([]nameIn{{ID: ids[0]}, {ID: ids[1], Created: storeNow}}, nil)
	if bare[ids[0]] == first {
		t.Fatal("the fixture does not show the fault it is for")
	}
}

// DQ-3255-1: a session that is archived or deleted does not free its name at once: a younger one whose start name is the same does not take it, for 30 days.
func TestAnUnlistedSessionKeepsItsNameForThirtyDays(t *testing.T) {
	ids := collidingIDs(4)
	st, _ := storeAt(t)
	a := st.names([]nameIn{{ID: ids[0], Created: storeNow.Add(-time.Hour)}}, nil, storeNow)[ids[0]]
	b := st.names([]nameIn{{ID: ids[1], Created: storeNow}}, nil, storeNow.Add(24*time.Hour))[ids[1]]
	if b == a {
		t.Fatalf("the name of an archived session was given away on the next day: %q", b)
	}
	if c := st.names([]nameIn{{ID: ids[2], Created: storeNow}}, nil, storeNow.Add(25*time.Hour))[ids[2]]; c == a || c == "" { // the next request, a day later still
		t.Fatalf("the name of a session unlisted for a day was given away: %q", c)
	}
	c := st.names([]nameIn{{ID: ids[3], Created: storeNow}}, nil, storeNow.Add(31*24*time.Hour))[ids[3]]
	if c == "" {
		t.Fatal("no name")
	}
	if _, ok := st.rows[ids[0]]; ok {
		t.Error("the row of a session unlisted for over 30 days is kept")
	}
	if got := st.names([]nameIn{{ID: ids[0]}}, nil, storeNow.Add(32*24*time.Hour))[ids[0]]; got == "" {
		t.Error("a session that is listed again has no name")
	}
}

func TestTheNamesAreTheSameAfterARestartAndTheFileIsPrivateAndHoldsNoText(t *testing.T) {
	st, p := storeAt(t)
	pool := []nameIn{{ID: "ses_a", Title: "Fix /home/secret/app token sk-123", Created: storeNow}, {ID: "ses_b", Title: "kindi", Created: storeNow.Add(time.Second)}}
	first := st.names(pool, nil, storeNow)
	again := newNameStore(p).names(append([]nameIn{{ID: "ses_z", Created: storeNow.Add(-time.Hour)}}, pool...), nil, storeNow.Add(time.Hour))
	if again["ses_a"] != first["ses_a"] || again["ses_b"] != first["ses_b"] || first["ses_b"] != "kindi" {
		t.Errorf("first %v, after a restart %v", first, again)
	}
	fi, err := os.Stat(p)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("the file: %v %v", fi, err)
	}
	b, _ := os.ReadFile(p)
	for _, bad := range []string{"secret", "sk-123", "Fix", "/home"} {
		if strings.Contains(string(b), bad) {
			t.Errorf("the file holds %q: %s", bad, b)
		}
	}
	if _, err := os.Stat(p + ".tmp"); err == nil {
		t.Error("a temporary file is left")
	}
}

func TestABrokenRecordIsNotWrittenOverAndTheNamesAreWorkedOutAsBefore(t *testing.T) {
	for name, content := range map[string]string{"garbage": "{not json", "big": strings.Repeat(" ", nameStoreBytes+1)} {
		st, p := storeAt(t)
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		pool := []nameIn{{ID: "ses_a", Created: storeNow}, {ID: "ses_b", Created: storeNow.Add(time.Second)}}
		got := st.names(pool, map[string]bool{"shannon": true}, storeNow)
		want := sessionAgentNames(pool, map[string]bool{"shannon": true})
		if got["ses_a"] != want["ses_a"] || got["ses_b"] != want["ses_b"] || got["ses_a"] == "" {
			t.Errorf("%s: %v, want %v", name, got, want)
		}
		if b, _ := os.ReadFile(p); string(b) != content {
			t.Errorf("%s: the broken file was written over", name)
		}
	}
	// no record at all (no path) is the same
	if got := newNameStore("").names([]nameIn{{ID: "ses_a"}}, nil, storeNow); got["ses_a"] == "" {
		t.Error("no store: no name")
	}
	if newNameStore("relative/names.json") != nil {
		t.Error("a relative path is a store")
	}
}

func TestTheRecordHoldsAtMostFiveHundredRowsAndTheOldestUnlistedGoFirst(t *testing.T) {
	st, _ := storeAt(t)
	var pool []nameIn
	for i := 0; i < nameStoreMax; i++ {
		pool = append(pool, nameIn{ID: "ses_" + strconv.Itoa(i), Created: storeNow.Add(time.Duration(i) * time.Second)})
	}
	st.names(pool, nil, storeNow)
	if len(st.rows) != nameStoreMax {
		t.Fatalf("%d rows", len(st.rows))
	}
	// ten days on, only the last 100 are listed; 5 new ones come: the oldest-seen unlisted go
	pool = pool[400:]
	st.names(pool, nil, storeNow.Add(10*24*time.Hour))
	for i := 0; i < 5; i++ {
		pool = append(pool, nameIn{ID: "new_" + strconv.Itoa(i), Created: storeNow.Add(11 * 24 * time.Hour)})
	}
	got := st.names(pool, nil, storeNow.Add(11*24*time.Hour))
	if len(st.rows) != nameStoreMax {
		t.Errorf("%d rows", len(st.rows))
	}
	for i := 0; i < 5; i++ {
		if _, ok := st.rows["new_"+strconv.Itoa(i)]; !ok || got["new_"+strconv.Itoa(i)] == "" {
			t.Errorf("new_%d not stored", i)
		}
	}
	for _, id := range []string{"ses_450", "ses_499"} { // listed: never dropped
		if _, ok := st.rows[id]; !ok {
			t.Errorf("a listed session %s was dropped", id)
		}
	}
	// every row a listed session: a new one is named, not stored
	full := make([]nameIn, 0, nameStoreMax+1)
	st2, _ := storeAt(t)
	for i := 0; i <= nameStoreMax; i++ {
		full = append(full, nameIn{ID: "all_" + strconv.Itoa(i), Created: storeNow.Add(time.Duration(i) * time.Second)})
	}
	out := st2.names(full, nil, storeNow)
	if len(st2.rows) != nameStoreMax || out["all_"+strconv.Itoa(nameStoreMax)] == "" {
		t.Errorf("%d rows, last named %q", len(st2.rows), out["all_"+strconv.Itoa(nameStoreMax)])
	}
}

// a stored name is not worked out again even when the session's title later becomes another name of the list
func TestAStoredNameIsNotChosenAgain(t *testing.T) {
	st, _ := storeAt(t)
	first := st.names([]nameIn{{ID: "ses_a", Title: "a job", Created: storeNow}}, nil, storeNow)["ses_a"]
	other := "kindi"
	if first == other {
		other = crafts.List[0].Name
	}
	if got := st.names([]nameIn{{ID: "ses_a", Title: other, Created: storeNow}}, nil, storeNow.Add(time.Hour))["ses_a"]; got != first {
		t.Errorf("%q became %q", first, got)
	}
}

// B's P3-2 of #3261: a list that could not be read names nobody and is not kept: the next request, in the same second, reads it again
type flakySessions struct {
	*fakeSource
	fail bool
}

func (f *flakySessions) Sessions(ctx context.Context) ([]Session, error) {
	if f.fail {
		return nil, errors.New("down")
	}
	return f.fakeSource.rows, nil
}

func TestAListThatCouldNotBeReadIsNotKeptAndNamesNobody(t *testing.T) {
	p := filepath.Join(t.TempDir(), "names.json")
	src := &flakySessions{fakeSource: &fakeSource{rows: []Session{{Harness: "opencode", ID: "ses_a", Title: "x", Root: "/srv/a", Created: storeNow}}}, fail: true}
	d := newDash(src, Options{Now: func() time.Time { return storeNow }, NamesFile: p})
	if got := d.sessionNames(context.Background(), nil); len(got) != 0 {
		t.Errorf("an unread list named %v", got)
	}
	if _, err := os.Stat(p); err == nil {
		t.Error("the record was written for a list that was not read")
	}
	src.fail = false
	if got := d.sessionNames(context.Background(), nil); got["ses_a"] == "" {
		t.Errorf("the failed read was kept for the next request: %v", got)
	}
	if _, err := os.Stat(p); err != nil {
		t.Errorf("the record was not written: %v", err)
	}
}

// B's P3-1 of #3261: a session that wants a project agent's name is given another, and the same on Home and on the map (the map gets the project agents' names as Home does)
func TestASessionWantingAProjectAgentsNameGetsAnotherOneOnHomeAndOnTheMap(t *testing.T) {
	old := personOf
	t.Cleanup(func() { personOf = old })
	personOf = func(op string) string { return op }
	m := v6Model()
	agent := m.Rows[0].Workspaces[0].Agents[0].Name
	if crafts.Gloss(agent) == "" {
		t.Fatalf("the fixture's agent %q is not a name of the list", agent)
	}
	t0 := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	b := steps.NewBoard()
	b.Begin(steps.OpenCodeKey("ses_a"), t0)
	rows := []Session{{Harness: "opencode", ID: "ses_a", Title: agent, Root: "/srv/a/x", State: "running", LastActivity: v6Clock, Created: t0}}
	src := personSessions{&fakeSource{}, map[string][]Session{"alice": rows}}
	h := NewHandlerOptions(src, nil, Options{Now: func() time.Time { return v6Clock }, Projects: quietPages{list: m, one: m}, Live: &stepsSource{board: steps.NewBoard()}, LiveOpenCode: ocLive{b}})
	mapB, _ := ocGet(t, h, "alice")
	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set(operatorHeader, "alice")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	hm := regexp.MustCompile(`<a class="row[^"]*" href="/session/opencode/ses_a">(?s:.*?)<b class="one">([^<]*)</b>`).FindStringSubmatch(w.Body.String())
	if hm == nil || strings.EqualFold(hm[1], agent) {
		t.Fatalf("Home: %v (the project agent is %q)", hm, agent)
	}
	found := false
	for _, a := range mapB.Agents {
		if a.Href == "/session/opencode/ses_a" {
			found = true
			if a.Agent != hm[1] {
				t.Errorf("Home %q, the map %q", hm[1], a.Agent)
			}
		}
	}
	if !found {
		t.Error("the session is not on the map")
	}
}

// FIX-3245-2 item 2: the words under the number in the ring of the map run out of the ring ("projelerde çalışıyor"): one short word, in both languages.
func TestTheWordsUnderTheNumberOfTheRingFitInIt(t *testing.T) {
	for _, l := range []i18n.Lang{i18n.EN, i18n.TR} {
		w := l.T("live.map.work")
		if n := len([]rune(w)); n == 0 || n > 11 || len(strings.Fields(w)) > 2 {
			t.Errorf("%s: %q is too long for the ring (%d letters)", l, w, n)
		}
	}
}

// the thirty days count from the last time a session was listed, not from the first
func TestTheThirtyDaysCountFromTheLastTimeASessionWasListed(t *testing.T) {
	st, _ := storeAt(t)
	st.names([]nameIn{{ID: "ses_a", Created: storeNow}}, nil, storeNow)
	st.names([]nameIn{{ID: "ses_a", Created: storeNow}}, nil, storeNow.Add(20*24*time.Hour))
	st.names([]nameIn{{ID: "ses_b", Created: storeNow}}, nil, storeNow.Add(40*24*time.Hour))
	if _, ok := st.rows["ses_a"]; !ok {
		t.Error("a session listed 20 days ago was dropped at day 40")
	}
}
