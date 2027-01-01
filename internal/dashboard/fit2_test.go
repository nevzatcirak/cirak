package dashboard

import (
	"os"
	"regexp"
	"strings"
	"testing"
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
		if !strings.Contains(body, "ne thing waits for you</h1>") || !strings.Contains(body, `class="wait"`) {
			t.Errorf("%s: Home is not the busy page", state)
		}
	}
}
