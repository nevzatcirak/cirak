package dashboard

import (
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/i18n"
)

// V6-2c (#3236): a row of Step by step holds only the hour; a day that is not today is a small heading in the list above its steps.
func TestV62cARowHoldsOnlyTheHourAndAnotherDayIsAHeading(t *testing.T) {
	m := fit2Closed()
	run := &m.Runs[len(m.Runs)-1]
	run.Items = nil
	for i, at := range []time.Time{v2Now.Add(-40 * 24 * time.Hour), v2Now.Add(-26 * time.Hour), v2Now.Add(-25 * time.Hour), v2Now.Add(-3 * time.Hour)} {
		run.Items = append(run.Items, TranscriptItem{Kind: ItemTool, Tool: "Bash", Seq: int64(i + 1), At: at})
	}
	for _, c := range []struct {
		lang i18n.Lang
		want []string
	}{{i18n.EN, []string{"Yesterday"}}, {i18n.TR, []string{"Dün"}}} {
		h := NewHandlerOptions(fit2Source(m), nil, Options{Projects: fakeProjectPages{m: s4Agents()}, Now: func() time.Time { return v2Now }})
		var b string
		if c.lang == i18n.TR {
			b = turkishGet(t, h, "/projects/login-keycloak/main/kindi")
		} else {
			b = fitGet(h, "/projects/login-keycloak/main/kindi")
		}
		for _, tm := range regexp.MustCompile(`<li data-st=[^>]*><time[^>]*>([^<]*)</time>`).FindAllStringSubmatch(b, -1) {
			if !regexp.MustCompile(`^\d\d:\d\d$`).MatchString(tm[1]) {
				t.Errorf("%s: a row's time is %q, want the hour only", c.lang, tm[1])
			}
		}
		days := regexp.MustCompile(`<li class="as-day">([^<]*)</li>`).FindAllStringSubmatch(b, -1)
		if len(days) != 2 || days[0][1] != c.want[0] || strings.Contains(days[1][1], ":") {
			t.Errorf("%s: day headings %q", c.lang, days)
		}
		if i, j := strings.Index(b, `class="as-day"`), strings.Index(b, `data-item="s`); i < 0 || j < 0 {
			t.Error("no list")
		}
		// today's steps come first and have no heading above them
		if strings.Index(b, `<li data-st=`) > strings.Index(b, `class="as-day"`) {
			t.Errorf("%s: today's steps are not above the first day heading", c.lang)
		}
	}
}

// no time is wider than its column: the column is the hour's, the headings span the row, and the longest day word of both languages is a heading, never a time.
func TestV62cNoTimeIsWiderThanItsColumn(t *testing.T) {
	css, err := os.ReadFile("assets/dashboard.css")
	if err != nil {
		t.Fatal(err)
	}
	c := string(css)
	if m := regexp.MustCompile(`#as-list li \{ display: grid; grid-template-columns: ([0-9.]+)rem `).FindStringSubmatch(c); m == nil || m[1] > "4.5" || len(m[1]) > 3 {
		t.Errorf("the time column of the list: %v", m)
	}
	if !strings.Contains(c, "#as-list li.as-day { display: block; grid-column: 1 / -1;") {
		t.Error("a day heading does not span the row")
	}
	now := time.Date(2026, 12, 31, 18, 0, 0, 0, time.UTC)
	for _, l := range []i18n.Lang{i18n.EN, i18n.TR} {
		for mo := 1; mo <= 12; mo++ {
			w := dayWord(l, time.Date(2025, time.Month(mo), 28, 9, 0, 0, 0, time.UTC), now)
			if strings.Contains(stepWhen(l, time.Date(2025, time.Month(mo), 28, 9, 5, 0, 0, time.UTC), now), w) || len(stepWhen(l, now, now)) != 5 {
				t.Errorf("%s: a day word %q in a time", l, w)
			}
		}
	}
}

// the button of new steps stands at the top of the list, in the style of the page's buttons, and is not there while there is nothing new
func TestV62cTheNewStepsButtonStandsAtTheTopOfTheListAndIsHidden(t *testing.T) {
	b := storyPage(t)
	i, j := strings.Index(b, `id="as-new"`), strings.Index(b, `<ol id="as-list"`)
	if i < 0 || j < 0 || i > j {
		t.Fatalf("the button (%d) is not above the list (%d)", i, j)
	}
	if !regexp.MustCompile(`<button type="button" class="btn" id="as-new" role="status" hidden `).MatchString(b) {
		t.Error("the button is not the page's button, hidden")
	}
	css, _ := os.ReadFile("assets/dashboard.css")
	if !strings.Contains(string(css), "#as-new[hidden]") {
		t.Error("nothing keeps the hidden button from being drawn")
	}
}
