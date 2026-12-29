package dashboard

// Task #1616 (ADR-041 section 2.7, D86): the console on a phone. The browser check is phone_serve_test.go plus scripts/ui/phone-check.js (a headless
// browser measures scrollWidth, the rectangles of every element and the size of every control at 390 and 320 px). These tests need no browser: they pin
// the structure that check found necessary, so a change that brings the overflow back fails here too.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"
)

const menuOpen = `<details class="menu" id="menu" open data-narrow="60rem"><summary>More</summary><div class="menu-body"><div class="menu-extra">`

// topbar returns the header of a page and its three parts: what sits in the row (outside the menu), and the menu's extra block.
func topbarParts(t *testing.T, name, body string) (row, extra string) {
	t.Helper()
	bar := between(t, body, `<header class="topbar">`, `</header>`)
	i := strings.Index(bar, `<details class="menu"`)
	j := strings.Index(bar, `</details>`)
	if i < 0 || j < i {
		t.Fatalf("%s: no menu in the header:\n%s", name, bar)
	}
	k := strings.Index(bar[i:j], `<div class="menu-extra">`)
	if k < 0 {
		t.Fatalf("%s: no menu-extra block in the menu:\n%s", name, bar)
	}
	return bar[:i] + bar[j:], bar[i+k : j]
}

func TestPhoneTheHeaderRowHoldsTheNameTheMenuAndNothingElse(t *testing.T) {
	n := 0
	for name, body := range s3Pages(t) {
		if !strings.Contains(body, `<header class="topbar">`) {
			continue
		}
		n++
		if strings.Count(body, `<details class="menu"`) != 1 || !strings.Contains(body, menuOpen) {
			t.Errorf("%s: want exactly one menu, open without script and narrowing at 60rem", name)
		}
		row, extra := topbarParts(t, name, body)
		for _, moved := range []string{`id="theme"`, `id="instance"`, `id="operator"`} {
			if strings.Contains(row, moved) {
				t.Errorf("%s: %s is in the 48 px row, it belongs in the menu", name, moved)
			}
		}
		if !strings.Contains(extra, `id="theme"`) || strings.Contains(extra, "Read-only") { // CONSOLE-S2 (D174): the word is gone from every page
			t.Errorf("%s: the menu lacks the theme button, or still says Read-only:\n%s", name, extra)
		}
		if !strings.Contains(row, `<span class="brand">cirak</span>`) {
			t.Errorf("%s: the name is not in the row", name)
		}
		if strings.Count(body, `id="theme"`) != 1 {
			t.Errorf("%s: %d theme buttons", name, strings.Count(body, `id="theme"`))
		}
	}
	if n < 20 {
		t.Errorf("only %d pages checked", n)
	}
}

// A token that expires within 7 days (or has) stays in the row as well; a later one is only in the menu.
func TestPhoneATokenThatExpiresWithinAWeekStaysInTheRow(t *testing.T) {
	for _, c := range []struct {
		left time.Duration
		soon bool
	}{{52 * time.Minute, true}, {-time.Minute, true}, {6*24*time.Hour + 23*time.Hour, true}, {7*24*time.Hour - time.Second, true}, {7 * 24 * time.Hour, false}, {30 * 24 * time.Hour, false}} {
		if got := expiryBadge(v2Now, v2Now.Add(c.left)).Soon; got != c.soon {
			t.Errorf("left %v: Soon = %v, want %v", c.left, got, c.soon)
		}
		src := newS3Src()
		exp := v2Now.Add(c.left)
		src.health = s3Health(&exp)
		_, body, _ := getBody(t, s3Handler(src, "bridge-a"), "/health")
		row, extra := topbarParts(t, "health", body)
		if got := strings.Contains(row, `tok-row`); got != c.soon {
			t.Errorf("left %v: token in the row = %v, want %v:\n%s", c.left, got, c.soon, row)
		}
		if strings.Count(row, "Token ex") > 1 || !strings.Contains(extra, "Token ex") {
			t.Errorf("left %v: the menu must always carry the token, the row at most once:\n%s\n%s", c.left, row, extra)
		}
	}
	// local mode has no token at all
	_, body, _ := getBody(t, s3Handler(&s3Src{fakeSource: &fakeSource{rows: s3Catalog(), health: s3Health(nil)}}, ""), "/health")
	if strings.Contains(between(t, body, `<header class="topbar">`, `</header>`), "Token ex") {
		t.Error("local mode shows a token")
	}
}

func TestPhoneTheOtherPagesHaveTheSameHeader(t *testing.T) {
	pf := pfGet(t, &fakeProfiles{model: pfModel()}, "/profiles").Body.String()
	ext := extPage(t, &fakeExt{model: approvableModel()}, "/workers/a/extensions", "nevzat").Body.String()
	add := addPage(t, &fakeAdd{}, "/workers/add").Body.String()
	for name, body := range map[string]string{"profiles": pf, "extensions": ext, "worker-add": add} {
		if !strings.Contains(body, menuOpen) {
			t.Errorf("%s: the header is not the menu of the other pages", name)
		}
		row, extra := topbarParts(t, name, body)
		if strings.Contains(row, `id="theme"`) || !strings.Contains(extra, `id="theme"`) {
			t.Errorf("%s: the theme button is not in the menu", name)
		}
		// the core script closes the menu on a phone: the page must load it
		if !strings.Contains(body, `<script src="/dashboard.js"></script>`) {
			t.Errorf("%s: the core script (it closes the menu on a phone) is not loaded", name)
		}
	}
}

// ---- the stylesheet ----

// mediaBlock returns the bodies of every @media block whose query is exactly q, joined.
func mediaBlock(t *testing.T, css, q string) string {
	t.Helper()
	var out strings.Builder
	for from := 0; ; {
		i := strings.Index(css[from:], "@media "+q+" {")
		if i < 0 {
			break
		}
		i += from
		depth, start, end := 0, strings.Index(css[i:], "{")+i, -1
		for j := start; j < len(css) && end < 0; j++ {
			switch css[j] {
			case '{':
				depth++
			case '}':
				depth--
				if depth == 0 {
					end = j
				}
			}
		}
		if end < 0 {
			t.Fatalf("@media %s is not closed", q)
		}
		out.WriteString(css[start+1 : end])
		from = end
	}
	if out.Len() == 0 {
		t.Fatalf("no @media %s block", q)
	}
	return out.String()
}

func TestPhoneTheCardsGridHasAColumnThatCanShrink(t *testing.T) {
	// The cause of the 1121 px session page: a grid with the default auto column grows to the 1000 px run strip drawing.
	if !strings.Contains(v3CSS(t), ".cards { display: grid; grid-template-columns: minmax(0, 1fr);") {
		t.Error(".cards must have grid-template-columns: minmax(0, 1fr)")
	}
}

// #1637 P3-1 (task #1694): the text above is not enough, a later rule could undo it in the cascade (a mutant appending `.cards{grid-template-columns:auto}` passed). No other rule,
// in or out of a media block, sets the grid of an element with the class cards.
func TestPhoneNoOtherRuleChangesTheCardsGrid(t *testing.T) {
	css := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(v3CSS(t), "")
	if n := cardsGridRules(css); n != 1 {
		t.Errorf("%d rules set the grid of .cards, want exactly the one pinned above", n)
	}
	for _, extra := range []string{".cards{grid-template-columns:auto}", "@media (max-width: 30rem) { main .cards, .x { grid: auto / 1fr 1fr } }", ".cards.wide { display: block }"} {
		if n := cardsGridRules(css + extra); n != 2 {
			t.Errorf("an overriding rule %q is not seen (%d)", extra, n)
		}
	}
	if n := cardsGridRules(css + ".cards-x { grid-template-columns: auto } .mycards { display: block }"); n != 1 {
		t.Errorf("another class counted as .cards (%d)", n)
	}
}

// cardsGridRules counts the innermost rules whose selector names the class cards and that set display or any grid template.
func cardsGridRules(css string) int {
	rule := regexp.MustCompile(`([^{}]*)\{([^{}]*)\}`)
	class := regexp.MustCompile(`\.cards(?:[^\w-]|$)`)
	grid := regexp.MustCompile(`(?:^|[;\s])(?:display|grid|grid-template|grid-template-columns)\s*:`)
	n := 0
	for _, m := range rule.FindAllStringSubmatch(css, -1) {
		if class.MatchString(m[1]) && grid.MatchString(m[2]) {
			n++
		}
	}
	return n
}

func TestPhoneOnlyTheRunStripMayBeWiderThanAPhone(t *testing.T) {
	css := v3CSS(t)
	wide := regexp.MustCompile(`([^{}]+)\{[^{}]*?\b(?:min-)?width:\s*(\d{3,})px`)
	for _, m := range wide.FindAllStringSubmatch(css, -1) {
		sel := strings.TrimSpace(m[1])
		if m[2] >= "480" && len(m[2]) >= 3 && !strings.HasSuffix(sel, ".rs-ticks") {
			t.Errorf("%s has a fixed width of %spx: only the run strip drawing may be that wide", sel, m[2])
		}
	}
	if !strings.Contains(css, ".rs-scroll { overflow-x: auto; }") || !strings.Contains(css, ".rs-ticks { display: flex; justify-content: space-between; min-width: 1000px;") {
		t.Error("the run strip no longer scrolls inside its own box")
	}
	// ... and in the page the drawing really is inside that box
	html := string(RenderRunStrip(rsRuns(), StripTotals{}))
	box := regexp.MustCompile(`(?s)<div class="rs-scroll".*?</ol>\s*</div>`).FindString(html)
	if !strings.Contains(box, `class="rs-ticks"`) || !strings.Contains(box, `class="rs-track"`) || !strings.Contains(box, `class="rs-axis"`) {
		t.Errorf("the axis, the ticks and the tracks are not all inside .rs-scroll:\n%s", html)
	}
}

func TestPhoneTheNarrowRulesExist(t *testing.T) {
	css := v3CSS(t)
	tab := mediaBlock(t, css, "(max-width: 60rem)")
	for _, want := range []string{
		".bar { flex-wrap: nowrap;", ".menu > summary {", "min-height: var(--hit); min-width: var(--hit);", ".chip.tok-row { display: inline-block;", ".menu[open] ~ .tok-row { visibility: hidden; }",
		".menu[open] .menu-body {", "position: absolute;",
	} {
		if !strings.Contains(tab, want) {
			t.Errorf("the 60rem block lacks %q", want)
		}
	}
	ph := mediaBlock(t, css, "(max-width: 48rem)")
	for _, want := range []string{
		".btn, .input, .select, main .tr-seg .tr-filter, main .tr-pill input, main .tr-pill button { min-height: var(--hit); }", // touch targets
		".sessions tr[data-state] {", "display: grid;", ".repos tr { display: flex; flex-wrap: wrap;", // blocks, not tables
		".tr-main, .tr-items { grid-template-columns: minmax(0, 1fr); }", ".fleet-lane { grid-template-columns: minmax(0, 1fr); }",
		".s-more > summary, .hint > summary,", "a.chip-link::after, a.ob-link::after {",
	} {
		if !strings.Contains(ph, want) {
			t.Errorf("the 48rem block lacks %q", want)
		}
	}
	// the row copy of the token is a .chip, and .chip comes later in the sheet: only a rule that names both beats it (the desktop showed the token twice)
	if !strings.Contains(css, ".chip.tok-row { display: none; }") {
		t.Error("the token copy of the row is not hidden on a desktop by a rule that beats .chip")
	}
	// the Details summary is hidden where the rows are tables
	if !strings.Contains(css, "@media (min-width: 48.0625rem) {\n  .s-more > summary { display: none; }") {
		t.Error("the Details summary is not hidden above 48rem")
	}
}

// ---- the session rows ----

func TestPhoneASessionRowIsTitleFirstAndTheRestIsBehindDetails(t *testing.T) {
	_, body, _ := v2Get(t, v2Handler(&v2Src{&fakeSource{rows: v2Rows()}}), "/sessions")
	rows := regexp.MustCompile(`(?s)<tr data-harness=.*?</tr>`).FindAllString(body, -1)
	if len(rows) < 3 {
		t.Fatalf("%d rows", len(rows))
	}
	for _, r := range rows {
		i := strings.Index(r, `<details class="s-more" data-narrow="48rem" open><summary>Details</summary>`)
		if i < 0 || strings.Count(r, "<details") != 1 {
			t.Errorf("a row has no single Details block:\n%s", r)
			continue
		}
		head, rest := r[:i], r[i:]
		if !strings.Contains(head, `<a href="/session/`) {
			t.Errorf("the title or id link is not before Details:\n%s", head)
		}
		if strings.Contains(head, "Tokens ") || strings.Contains(head, "Lifecycle root") || strings.Contains(head, "Guard:") {
			t.Errorf("the rest of the row is outside Details:\n%s", head)
		}
		if !strings.Contains(rest, "Tokens ") {
			t.Errorf("the tokens line is not inside Details:\n%s", rest)
		}
	}
}

// The script builds the same rows and shuts each Details on a narrow screen (fit), also for rows built by a later poll.
func TestPhoneTheScriptClosesDetailsOnAPhoneAndKeepsThemOpenOnADesktop(t *testing.T) {
	h := v2Handler(&v2Src{&fakeSource{rows: v2Rows()}})
	_, _, model, etag := serverLive(t, h, "/sessions")
	var body any
	if err := json.Unmarshal(model, &body); err != nil {
		t.Fatal(err)
	}
	for _, narrow := range []bool{true, false} {
		res := runJS(t, map[string]any{"dom": listDOM(), "narrow": narrow, "now": v2Now.Add(-5 * time.Second).Format(time.RFC3339), "pathname": "/sessions",
			"responses": []any{map[string]any{"status": 200, "body": body, "headers": map[string]string{"ETag": etag}}},
			"steps":     []any{map[string]any{"advance": 5000}}})
		n := strings.Count(res.Live, `<details class="s-more" data-narrow="48rem"`)
		open := strings.Count(res.Live, `<details class="s-more" data-narrow="48rem" open="">`)
		if n < 3 || (narrow && open != 0) || (!narrow && open != n) {
			t.Errorf("narrow=%v: %d Details blocks, %d open:\n%s", narrow, n, open, res.Live)
		}
	}
}

func TestPhoneTheMenuAndAnyDetailsFollowTheirOwnWidth(t *testing.T) {
	d := func(id, w string) map[string]any {
		m := withID(node("details", map[string]string{"data-narrow": w}), id)
		m["open"] = true
		return m
	}
	dom := withID(node("main", nil, d("a", "60rem"), d("b", "48rem"), withID(node("details", nil), "plain")), "content")
	dom["children"].([]map[string]any)[2]["open"] = true
	res := runJS(t, map[string]any{"dom": dom, "narrow": true, "scripts": []string{scriptCore}, "steps": []any{
		map[string]any{"read": []string{"a", "b", "plain"}},
		map[string]any{"mq": false, "read": []string{"a", "b", "plain"}},
	}})
	for _, id := range []string{"a", "b"} {
		if res.el(t, 0, id).Open {
			t.Errorf("%s is open on a narrow screen", id)
		}
		if !res.el(t, 1, id).Open {
			t.Errorf("%s is closed again on a wide screen", id)
		}
	}
	if !res.el(t, 0, "plain").Open {
		t.Error("a details element without data-narrow was touched")
	}
}

// phone_serve_test.go is the fixture server of the headless check; it must stay out of every normal run.
func TestPhoneTheFixtureServerIsOffByDefault(t *testing.T) {
	rec := httptest.NewRecorder()
	v2Handler(&v2Src{&fakeSource{rows: v2Rows()}}).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/dashboard.css", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "max-width: 48rem") {
		t.Errorf("the stylesheet is not served with the phone rules: %d", rec.Code)
	}
}
