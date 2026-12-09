package dashboard

// ADR-023 A2 S3 / DQ6 (planner note 7399399185 on #948, R962-FIX-1): the sessions list, its JSON twin and the group headings derived from the root
// go through the same redactor and caps as the detail page. An OpenCode title comes from the first prompt, so a pasted secret must never reach the
// console front page. The tests plant secrets in the title, the root and the lifecycle root of live and archived sessions.

import (
	"strings"
	"testing"
	"time"
)

func v3PlantedList() []Session {
	at := time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)
	return []Session{
		{Harness: "opencode", ID: "ses_p1", Title: "fix " + plantedAnt, Root: "/srv/" + plantedAKIA + "/repo", LifecycleRoot: "/srv/" + plantedGhp + "/life",
			State: "idle", LastActivity: at},
		{Harness: "opencode", ID: "ses_p2", Title: "second " + plantedGhp, Root: "/srv/" + plantedAKIA + "/repo", State: "running", LastActivity: at.Add(-time.Hour)},
		{Harness: "opencode", ID: "ses_p3", Title: "archived " + plantedAnt, Root: "/srv/" + plantedGhp + "/old", LifecycleRoot: "/srv/" + plantedAnt, State: "idle", Archived: true,
			LastActivity: at.Add(-2 * time.Hour)},
	}
}

func TestV3S3PlantedSecretsNeverReachTheListHTMLOrJSON(t *testing.T) {
	h := v2Handler(v2Src{&fakeSource{rows: v3PlantedList()}})
	for _, p := range []string{"/", "/?archived=1", "/sessions", "/sessions?archived=1", "/api/state", "/api/state?archived=1", "/catalog", "/catalog?archived=1", "/api/state/catalog?archived=1"} {
		code, body, _ := v2Get(t, h, p)
		if code != 200 {
			t.Fatalf("GET %s = %d", p, code)
		}
		for _, s := range s4Planted {
			if strings.Contains(body, s) {
				t.Errorf("GET %s shows the planted value %q", p, s)
			}
		}
	}
}

// The group heading and its tooltip are built from the redacted root, and sessions whose roots differ only in the secret share one group.
func TestV3S3GroupHeadingIsBuiltFromTheRedactedRoot(t *testing.T) {
	_, body, _ := v2Get(t, v2Handler(v2Src{&fakeSource{rows: v3PlantedList()}}), "/sessions")
	groups := v3Groups(body)
	if len(groups) != 1 {
		t.Fatalf("%d groups, want 1 (the two live sessions share a redacted root)", len(groups))
	}
	if strings.Contains(groups[0].Heading, "AKIA") || !strings.Contains(groups[0].Heading, "/repo") {
		t.Errorf("the heading is not the redacted root: %s", groups[0].Heading)
	}
	if len(groups[0].Rows) != 2 {
		t.Errorf("%d rows in the group, want 2", len(groups[0].Rows))
	}
}

// The redaction does not change the 200-row cap, the order or the counts.
func TestV3S3RedactionKeepsTheCapAndTheOrder(t *testing.T) {
	var rows []Session
	for i := 0; i < 250; i++ {
		rows = append(rows, Session{Harness: "opencode", ID: "ses_r" + string(rune('a'+i%26)) + strings.Repeat("x", i%5) + time.Duration(i).String(), Title: "t " + plantedGhp, Root: "/srv/r" + string(rune('a'+i%7)),
			State: "idle", LastActivity: time.Date(2026, 11, 21, 8, 0, 0, 0, time.UTC).Add(time.Duration(i) * time.Minute)})
	}
	_, body, _ := v2Get(t, v2Handler(v2Src{&fakeSource{rows: rows}}), "/sessions")
	sum := 0
	for _, g := range v3Groups(body) {
		sum += len(g.Rows)
	}
	if sum != 200 || !strings.Contains(body, "Showing the first 200 of 250 sessions.") {
		t.Errorf("rows %d, note present %v", sum, strings.Contains(body, "Showing the first 200 of 250 sessions."))
	}
	if strings.Contains(body, plantedGhp) {
		t.Error("a title secret reached the capped list")
	}
}

// B #943 P3-1: an execution state outside the closed set is drawn with the unknown class, never an empty or foreign one.
func TestV3S3ChartDrawsAnOutOfSetStateAsUnknown(t *testing.T) {
	execs := v3Execs()
	execs[2].State = "exploded"
	c := v3Chart(t, execs, v2Now)
	found := false
	for _, b := range c.Bars {
		if b.ID == execs[2].ID {
			found = true
			if b.Class != "st-unknown" {
				t.Errorf("an out-of-set state has class %q, want st-unknown", b.Class)
			}
		}
	}
	if !found {
		t.Fatal("the bar of the out-of-set execution is missing")
	}
	body := v3Page(t, v3Source(execs, nil))
	if !strings.Contains(body, `class="st-unknown"`) {
		t.Error(`the page does not carry class="st-unknown" for the out-of-set state`)
	}
}

// The chart's own fallback, reached when a row carries a state that normalization did not map (defence in depth): the rows are normalized by execRows,
// so the test sets the state after it.
func TestV3S3ChartFallbackClassForAStateOutsideTheClosedSet(t *testing.T) {
	rows, _ := execRows(v3Execs(), DefaultRedactor())
	clockRows(rows, v2Now)
	id := rows[2].ID
	rows[2].State = "exploded"
	c := buildChart(rows, v2Now)
	if c == nil {
		t.Fatal("no chart")
	}
	for _, b := range c.Bars {
		if b.ID == id {
			if b.Class != "st-unknown" {
				t.Errorf("a state outside the closed set has class %q, want st-unknown", b.Class)
			}
			return
		}
	}
	t.Fatal("the bar is missing")
}

// A Claude Code session's title (the native label or the first prompt) is hostile: a planted secret, markup and control
// characters. The list, the detail page and the JSON twin redact the secret and escape the markup, like any other row.
func TestClaudeRowHostileTitleIsRedactedAndEscaped(t *testing.T) {
	evil := "fix " + plantedAnt + " <script>alert(1)</script>\x1b[31m" + plantedGhp + "\x00"
	row := Session{Harness: "claudecode", ID: "claudecode-4e59c1bd", Title: evil, Root: "/srv/proj", State: "unknown", LastActivity: v2Now}
	src := v2Src{&fakeSource{rows: []Session{row}, details: map[string]SessionDetail{"claudecode/claudecode-4e59c1bd": {Session: row}}}}
	h := v2Handler(src)
	for _, p := range []string{"/", "/sessions", "/session/claudecode/claudecode-4e59c1bd", "/api/state"} {
		code, body, _ := v2Get(t, h, p)
		if code != 200 {
			t.Fatalf("GET %s = %d", p, code)
		}
		for _, s := range s4Planted {
			if strings.Contains(body, s) {
				t.Errorf("GET %s shows the planted value %q", p, s)
			}
		}
		if strings.Contains(body, "<script>") || strings.Contains(body, "onerror=") {
			t.Errorf("GET %s shows raw markup from the Claude title", p)
		}
	}
}
