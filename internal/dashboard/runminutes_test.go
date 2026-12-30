package dashboard

import (
	"github.com/nevzatcirak/cirak/internal/i18n"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// HOME-MINUTES (task #2643): a working agent says how long it has worked at the right of its row, on Home and on a project, when the source knows the start of its run;
// what is not known stays "Working".

func TestRunWords(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		start time.Time
		want  string
	}{
		{time.Time{}, ""}, {now.Add(10 * time.Second), ""}, {now.Add(-20 * time.Second), ""}, {now.Add(-14 * time.Minute), "14 min"}, {now.Add(-60 * time.Minute), "1 h 0 min"},
		{now.Add(-65 * time.Minute), "1 h 5 min"}, {now.Add(-23 * time.Hour), "23 h 0 min"}, {now.Add(-25 * time.Hour), ""},
	} {
		if got := runWords(i18n.EN, c.start, now); got != c.want {
			t.Errorf("runWords(now%+v) = %q, want %q", c.start.Sub(now), got, c.want)
		}
	}
}

func minutesModel(now time.Time) ProjectPagesModel {
	m := projectModel()
	m.Rows = []ProjectPageRow{projectRow("cirak")}
	m.Rows[0].Workspaces = []ProjectWorkspaceRow{{Name: "main", State: "running", Agents: []ProjectAgentRow{
		{Name: "kindi", Directory: "/work/kindi", Branch: "cirak/kindi", Running: true, RunStarted: now.Add(-14 * time.Minute)},
		{Name: "sinan", Directory: "/work/sinan", Branch: "cirak/sinan", Running: true},                            // a run with no known start
		{Name: "hopper", Directory: "/work/hopper", Branch: "cirak/hopper", RunStarted: now.Add(-5 * time.Minute)}, // not running: a start is never shown
	}}}
	return m
}

func getWith(t *testing.T, path string, now time.Time) string {
	t.Helper()
	h := NewHandlerOptions(&fakeSource{rows: fitSessions()}, nil, Options{Now: func() time.Time { return now }, Projects: fakeProjectPages{m: minutesModel(now)}})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	if rec.Code != 200 {
		t.Fatalf("%s: %d", path, rec.Code)
	}
	return rec.Body.String()
}

func TestAProjectSaysHowLongAnAgentHasWorked(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	b := getWith(t, "/projects/cirak", now)
	if !strings.Contains(b, `<span class="sname">Kindi</span>`) || !strings.Contains(b, `<span class="sval">14 min</span>`) {
		t.Errorf("Kindi's row has no 14 min: %s", b)
	}
	if n := strings.Count(b, `<span class="sval">Working</span>`); n != 1 {
		t.Errorf("%d rows say Working, want 1 (Sinan, whose start is not known)", n)
	}
	if strings.Contains(b, "5 min") {
		t.Error("an agent that does not run shows a time")
	}
}

func TestHomeSaysHowLongAnAgentHasWorked(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	b := getWith(t, "/", now)
	w := b[strings.Index(b, `id="h-working"`):]
	if !strings.Contains(w, `<span class="hrow-when">14 min</span>`) {
		t.Errorf("Home's Working now has no 14 min: %s", w)
	}
	if n := strings.Count(w, `class="hrow-when"`); n != 1 {
		t.Errorf("%d times at the right in Working now, want 1 (Sinan's start is not known)", n)
	}
}
