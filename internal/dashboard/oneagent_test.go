package dashboard

import (
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/crafts"
)

// ONE-AGENT (#3213, D267): what the maintainer saw on rc.33.

// 1. "Shannonopenwhoami / mainBitti": no two texts of a row touch. Between the end of one text and the start of the next the page's source holds a space or a line break; and the row's grid keeps a
// gap at the three widths (390, 820 and 1440 px: the phone, the tablet and the wide rule of v6.css).
func TestNoTwoTextsOfARowTouch(t *testing.T) {
	body := v6Home(t, &fakeSource{}, v6Model())
	rows := regexp.MustCompile(`(?s)<a class="row[^"]*" href="[^"]*">.*?</a>`).FindAllString(body, -1)
	if len(rows) < 5 {
		t.Fatalf("%d rows", len(rows))
	}
	tagless := regexp.MustCompile(`<[^>]*>`) // a space inside a tag ("class=") is no space between texts
	text := regexp.MustCompile(`>([^<>]*[^<>\s][^<>]*)<`)
	for _, r := range rows {
		ms := text.FindAllStringSubmatchIndex(r, -1)
		if len(ms) < 3 {
			t.Errorf("a row with %d texts: %s", len(ms), r)
		}
		for i := 1; i < len(ms); i++ {
			if gap := tagless.ReplaceAllString(r[ms[i-1][3]:ms[i][2]], ""); !strings.ContainsAny(gap, " \n\t") {
				t.Errorf("the texts %q and %q touch: %q", r[ms[i-1][2]:ms[i-1][3]], r[ms[i][2]:ms[i][3]], gap)
			}
		}
	}
	css, err := os.ReadFile("assets/v6.css")
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`\.v6 \.row\s*\{[^}]*gap:`).Match(css) {
		t.Error("the grid of a row has no gap")
	}
}

// 2. With nobody working the map is there, and it draws agents: a hundred agents in one project do not fit, and none of them works.
func TestTheMapIsNotEmptyWhenNobodyWorksAndManyAgentsAreThere(t *testing.T) {
	var as []mapAg
	for i := 0; i < 14; i++ {
		as = append(as, mapAgent("api", "agent"+string(rune('a'+i)), "idle", nil))
	}
	r := runLive(t, map[string]any{"steps": []any{map[string]any{"render": liveModel(as...)}}})
	if s := r[0]; s.RootHidden || s.MapHidden || s.SvgDisplay != "inline" || len(s.Links) == 0 {
		t.Errorf("hidden %v/%v, %d links", s.RootHidden, s.MapHidden, len(s.Links))
	}
}

// 3. "the last refresh failed" only after a request that failed: a page nobody works on asks every 30 s, and 24 s is no failure.
func TestTheNoticeOfAFailedRefreshIsNotSaidAfterQuietSeconds(t *testing.T) {
	m := liveModel(mapAgent("api", "hopper", "idle", nil))
	r := runLive(t, map[string]any{"steps": []any{map[string]any{"render": m}, map[string]any{"advance": 24000, "timer": true}, map[string]any{"advance": 90000, "timer": true},
		map[string]any{"advance": 5000, "failed": true, "timer": true}, map[string]any{"advance": 5000, "failed": false, "timer": true}}})
	if !r[1].AgeHidden || !r[2].AgeHidden {
		t.Errorf("a notice with no failure: %v %v %q", r[1].AgeHidden, r[2].AgeHidden, r[2].AgeText)
	}
	if r[3].AgeHidden || !strings.Contains(r[3].AgeText, "the last refresh failed") {
		t.Errorf("after a failure: %v %q", r[3].AgeHidden, r[3].AgeText)
	}
	if !r[4].AgeHidden {
		t.Error("the notice goes when the request works again")
	}
}

// D267 point 1: a session Cirak drives is an agent with a scientist's name and face, a place (the folder's name when no project), and the same name at every request, whatever the order the list comes in.
func TestASessionIsAnAgentWithANameOfTheListAndItsFolderAndNeverItsRawTitle(t *testing.T) {
	rows := []Session{
		{Harness: "opencode", ID: "ses_2", Title: "Fix the login", Root: "/srv/a/billing-api", State: "running", LastActivity: v6Clock},
		{Harness: "opencode", ID: "ses_1", Title: "kindi", Root: "/srv/a/web", State: "idle", LastActivity: v6Clock.Add(-time.Hour)},
		{Harness: "opencode", ID: "ses_3", Title: "Fix the build", Root: "/srv/a/billing-api", State: "idle", LastActivity: v6Clock.Add(-2 * time.Hour)},
		{Harness: "opencode", ID: "ses_4", Title: "popper", Root: "/srv/a/web", State: "idle", LastActivity: v6Clock.Add(-3 * time.Hour)}, // popper is a project agent of the page already
	}
	b := v6Home(t, &fakeSource{rows: rows}, v6Model())
	for _, want := range []string{`<b class="one">Kindi</b>`, `<small class="one">web</small>`, `<small class="one">billing-api</small>`, "/faces/kindi.svg"} {
		if !strings.Contains(b, want) {
			t.Errorf("Home lacks %q", want)
		}
	}
	names := regexp.MustCompile(`<b class="one">([^<]*)</b>`).FindAllStringSubmatch(b, -1)
	seen := map[string]bool{}
	for _, n := range names {
		if seen[n[1]] {
			t.Errorf("the name %q stands twice in one place", n[1])
		}
		seen[n[1]] = true
	}
	if !strings.Contains(b, `<b class="one">Popper</b>`) || strings.Count(b, `<b class="one">Popper</b>`) != 1 {
		t.Errorf("the project agent Popper is named once: %d", strings.Count(b, `<b class="one">Popper</b>`))
	}
	for _, n := range names {
		if n[1] == "OpenCode" || n[1] == "Claude Code" || strings.HasPrefix(n[1], "ses_") {
			t.Errorf("a raw word of the harness is a name: %q", n[1])
		}
	}
	// the same names whatever order the Bridge lists the sessions in, and after a restart (a new handler)
	rev := []Session{rows[3], rows[2], rows[1], rows[0]}
	if b2 := v6Home(t, &fakeSource{rows: rev}, v6Model()); nameSet(b2) != nameSet(b) || nameSet(b) == "" {
		t.Errorf("the names changed with the order:\n%s\n%s", nameSet(b), nameSet(b2))
	}
}

func nameSet(body string) string {
	var out []string
	for _, m := range regexp.MustCompile(`<b class="one">([^<]*)</b>\s*<small class="one">([^<]*)</small>`).FindAllStringSubmatch(body, -1) {
		out = append(out, m[1]+"@"+m[2])
	}
	sort.Strings(out)
	return strings.Join(out, ",")
}

func TestTheNameOfASessionIsAFunctionOfItsIdAndWhoIsThere(t *testing.T) {
	last := crafts.List[len(crafts.List)-1].Name
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	// the order is the time a session began (the younger id "a" is the older session), the id only breaks a tie, a session of no known time comes last
	got := sessionAgentNames([]nameIn{{ID: "b", Title: "x", Created: t0}, {ID: "a", Title: "x", Created: t0.Add(time.Hour)}, {ID: "z", Title: "x"}, {ID: "c", Title: strings.ToUpper(last[:1]) + last[1:], Created: t0}, {ID: ""}}, map[string]bool{"nightingale": true})
	start := func(id string, used map[string]bool) string { return startName(id, used) }
	if got["b"] != start("b", map[string]bool{"nightingale": true, last: true}) && got["b"] != start("b", map[string]bool{"nightingale": true}) || got["c"] != last || len(got) != 4 {
		t.Errorf("names %v", got)
	}
	if got["a"] == got["b"] || got["z"] == got["a"] || got["z"] == got["b"] || got["z"] == last {
		t.Errorf("a name stands twice: %v", got)
	}
	// a session that is new takes no name of an older one: the older names do not change when it comes
	more := sessionAgentNames([]nameIn{{ID: "b", Title: "x", Created: t0}, {ID: "a", Title: "x", Created: t0.Add(time.Hour)}, {ID: "z", Title: "x"}, {ID: "c", Title: strings.ToUpper(last[:1]) + last[1:], Created: t0}, {ID: "0", Title: "x", Created: t0.Add(2 * time.Hour)}}, map[string]bool{"nightingale": true})
	for _, id := range []string{"a", "b", "c"} {
		if more[id] != got[id] {
			t.Errorf("%s was %q and is %q when a newer session came", id, got[id], more[id])
		}
	}
	for _, n := range got {
		if n == "nightingale" {
			t.Error("a name taken in the place is given again")
		}
	}
	for root, want := range map[string]string{"": "", "relative/x": "", "/": "", "/a/b/": "b", "/a/b": "b", "/srv/a/billing-api": "billing-api"} {
		if got := sessionPlace(root); got != want {
			t.Errorf("place of %q: %q, want %q", root, got, want)
		}
	}
}
