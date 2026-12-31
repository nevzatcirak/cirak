package dashboard

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
)

// HOME-FIT-2 (task #2702): the last differences of Home and the account page, and the tests R2679-B asked for.

func ruleBody(t *testing.T, sel string) string {
	t.Helper()
	b, err := os.ReadFile("assets/dashboard.css")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(sel) + ` \{([^}]*)\}`).FindStringSubmatch(string(b))
	if m == nil {
		t.Fatalf("no rule %q", sel)
	}
	return m[1]
}

func TestCopyThisSentenceHasTwelveAboveAndSixteenBelow(t *testing.T) {
	r := ruleBody(t, ".home-say .btn")
	if !strings.Contains(r, "margin: var(--space-3) 0 var(--space-4)") {
		t.Errorf(".home-say .btn: %s", r)
	}
	if strings.Contains(ruleBody(t, ".home-say"), "padding: var(--space-3) var(--space-4) var(--space-1)") {
		t.Error("the box keeps its old bottom padding")
	}
}

func TestThePersonsSquareIsLightWithDarkLetters(t *testing.T) {
	r := ruleBody(t, ".who-sq")
	if strings.Contains(r, "background: var(--primary)") || !strings.Contains(r, "background: var(--tint-info)") || !strings.Contains(r, "color: var(--text)") {
		t.Errorf(".who-sq is not light with dark letters: %s", r)
	}
	if r := ruleBody(t, ".account .who-sq"); !strings.Contains(r, "background: var(--surface)") {
		t.Errorf("on the account page's tinted head the square is white: %s", r)
	}
}

func TestTheAccountFactsAreNoLinks(t *testing.T) { // SETTINGS-FRAME (#2845): the rows that opened Appearance and What you did are the side menu's and the account's own sections now
	b := accountGet(t, quietHandler(), "ada")
	i := strings.Index(b, `<ul class="srows facts">`)
	j := i + strings.Index(b[max(i, 0):], "</ul>")
	if i < 0 || j < i {
		t.Fatalf("no facts list")
	}
	facts := b[i:j]
	if strings.Contains(facts, "<a ") || strings.Count(facts, `class="sname"`) != 4 {
		t.Errorf("the facts must be four rows and no link: %s", facts)
	}
	if strings.Contains(b, `class="srows acts"`) {
		t.Error("the rows that duplicated the menu are back")
	}
	r := ruleBody(t, ".facts .sname")
	if !strings.Contains(r, "font-weight: 400") || !strings.Contains(r, "color: var(--text-muted)") || !strings.Contains(ruleBody(t, ".facts .srow"), "min-height: 40px") {
		t.Error("the facts have a light, not bold, label and a row of 40px")
	}
	if !strings.Contains(ruleBody(t, ".acts"), "margin-top: var(--space-5)") {
		t.Error("no gap between the facts and the rows")
	}
}

// (TestOnHasNoPortWhenItIs443 is gone with hostWords: the "On" row is the host the gate accepted, which has no port by the gate's own rule; see account_test.go, RC29-EYES)

// LANG-ONTO-MAIN (task #2936): with AGENT-PAGE (D212) the kind of work stands beside the name on every row, so an agent that never said anything is never a bare name; the line under it
// is the job only, and empty for this one.
func TestAnAgentThatNeverSaidAnythingHasItsKindOfWorkAsSecondLine(t *testing.T) {
	b := fitGet(quietHandler(), "/")
	last := b[strings.Index(b, `id="h-last"`):strings.Index(b, `id="h-ready"`)]
	if !strings.Contains(last, `<span class="hrow-name">Popper</span><span class="akind" lang="en">Tests</span><span class="hrow-quiet"></span>`) {
		t.Errorf("Popper has no kind of work, or it twice: %s", last)
	}
}

// A question or a permission waits and no merge does: Home stays the busy page, none of the quiet blocks (R2679-B P2-1: the gate on needs).
func TestHomeStaysBusyWhenAQuestionOrAPermissionWaitsAndNoMergeDoes(t *testing.T) {
	for _, state := range []string{"waiting_for_input", "waiting_for_permission"} {
		m := s4Agents()
		body := s4Home(t, &fakeSource{rows: []Session{{Harness: "opencode", ID: "ses_x", Title: "T", Root: "/srv/a/x", State: state, LastActivity: v2Now}}}, &m, Options{})
		for _, quiet := range []string{"home--quiet", `id="h-last"`, `id="h-ready"`, "Start something from Chat"} {
			if strings.Contains(body, quiet) {
				t.Errorf("%s: a waiting session and Home is quiet (%s)", state, quiet)
			}
		}
		if !strings.Contains(body, `<h1 id="h-main">One thing waits for you</h1>`) || !strings.Contains(body, `class="need"`) {
			t.Errorf("%s: Home is not the busy page", state)
		}
	}
}

// The list of agents on Home is cut at 12 (R2679-B P3-1).
func TestHomeListsAtMostTwelveAgents(t *testing.T) {
	row := projectRow("api")
	var as []ProjectAgentRow
	for i := 0; i < 15; i++ {
		as = append(as, ProjectAgentRow{Name: fmt.Sprintf("hopper-%d", i+1), Directory: fmt.Sprintf("/work/h%d", i), Running: true, LastRun: v2Now})
	}
	row.Workspaces = []ProjectWorkspaceRow{{Name: "main", State: "running", Agents: as}}
	m := ProjectPagesModel{Rows: []ProjectPageRow{row}}
	b := s4Home(t, &fakeSource{}, &m, Options{})
	w := b[strings.Index(b, `id="h-working"`):]
	if n := strings.Count(w[:strings.Index(w, "</ul>")], `class="hrow"`); n != maxHomeAgents || maxHomeAgents != 12 {
		t.Errorf("%d agents listed, want 12", n)
	}
	_ = time.Now
}
