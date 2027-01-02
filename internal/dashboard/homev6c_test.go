package dashboard

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/i18n"
	"github.com/nevzatcirak/cirak/internal/steps"
)

// V6-1c (#3210): five small things of Home.

// 1 (B's #3205 P3-1): a step's file name goes through the redaction of the diff names; no name when it matches.
func TestV61cAStepsFileNameIsRedactedAndLeftOutWhenItMatches(t *testing.T) {
	d := fit2Dash(t)
	secret := "sk-ant-api03-abcdefghijklmnopqrstuvwxyz0123456789ABCD.txt"
	if got := d.liveStepOf(steps.Step{Kind: "read", Name: secret}); got.Name != "" {
		t.Errorf("a name that matches a rule is given: %q", got.Name)
	}
	if got := d.liveStepOf(steps.Step{Kind: "read", Name: "main.go"}); got.Name != "main.go" {
		t.Errorf("a plain name is kept: %q", got.Name)
	}
}

// 2 (B's #3205 P3-2): "no answer since" stands under "Finished today".
func TestV61cTheNoAnswerSinceRowIsUnderDone(t *testing.T) {
	src := &fakeSource{rows: []Session{{Harness: "opencode", ID: "ses_bad", Title: "Broke it", Root: "/srv/a/four", State: "unknown", LastActivity: v6Clock.Add(-time.Hour)}}}
	b := v6Home(t, src, v6Model())
	i, j := strings.Index(b, `<h2>Finished today</h2>`), strings.Index(b, "No answer since")
	if i < 0 || j < i {
		t.Fatalf("the row is not under Done (%d, %d)", i, j)
	}
	if k := strings.Index(b[i:], "</ul>"); k < 0 || j-i > k {
		t.Error("the row is outside the list of Done")
	}
}

// 3: the ring says what it counts.
func TestV61cTheRingSaysItCountsAgentsOfProjects(t *testing.T) {
	if w := liveWordsOf(i18n.Lang("en"))["map.work"]; !strings.Contains(w, "project") {
		t.Errorf("en ring caption %q", w)
	}
	if w := liveWordsOf(i18n.Lang("tr"))["map.work"]; !strings.Contains(w, "proje") {
		t.Errorf("tr ring caption %q", w)
	}
}

// 4: the numbers of one title are written one way.
func TestV61cTheNumbersOfOneTitleAreWrittenOneWay(t *testing.T) {
	for _, c := range []struct {
		l            string
		works, waits int
		want         string
	}{
		{"en", 3, 2, "Three agents work, two things wait for you"},
		{"en", 1, 0, "One agent works"},
		{"en", 12, 2, "12 agents work, two things wait for you"},
		{"tr", 6, 2, "Altı ajan çalışıyor, iki iş sizi bekliyor"},
		{"tr", 12, 0, "12 ajan çalışıyor"},
	} {
		if got := v6Title(i18n.Lang(c.l), c.works, c.waits); got != c.want {
			t.Errorf("%s %d/%d = %q, want %q", c.l, c.works, c.waits, got, c.want)
		}
	}
}

// 5: the empty Home says "No data source" in the page's language.
func TestV61cTheEmptyHomeSpeaksTurkishOnATurkishPage(t *testing.T) {
	for _, path := range []string{"/", "/sessions", "/executions", "/catalog"} {
		req := httptest.NewRequest("GET", path, nil)
		req.Header.Set(langHeader, "tr")
		w := httptest.NewRecorder()
		NewHandlerOptions(NullSource{}, nil, Options{}).ServeHTTP(w, req)
		if b := w.Body.String(); strings.Contains(b, "No data source") || !strings.Contains(b, "Veri kaynağı yok") {
			t.Errorf("%s: the empty page is not Turkish", path)
		}
	}
}
