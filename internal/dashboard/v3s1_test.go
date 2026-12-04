package dashboard

// ADR-023 Amendment A2 (console v3), slice S1: foundations and the Hallmark fixes of section 1.2 and 1.3. The
// stylesheet and the rendered pages are checked as code, in the style of v2s1_css_test.go: the S4 timeline CSS is on
// the spacing tokens (gates 24a and 24b), a timeline item is not a card inside a card (gate 4), no template joins
// two links with a middle dot (gate 63), no accent word sits inside a heading (gate 38iii), a long clickable label
// does not wrap (gate 49), the nav labels are short, the explanation sits behind a native <details class="hint">,
// the redaction caveat stays visible as one line, a page opens with at most two static sentences, and a column
// that is empty for every row is not rendered.

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
)

func v3CSS(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("assets/dashboard.css")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Gates 24a and 24b: no raw px in a spacing property outside the token block. The one allowlisted rule is the
// 1 px visually-hidden clip pattern (a clip, not a spacing).
func TestV3S1SpacingUsesTheTokens(t *testing.T) {
	rawPx := regexp.MustCompile(`\d+px`)
	varCall := regexp.MustCompile(`var\([^)]*\)`)
	spacing := regexp.MustCompile(`^(gap|row-gap|column-gap|margin|margin-[a-z]+|padding|padding-[a-z]+)$`)
	for _, r := range flatRules(v3CSS(t)) {
		if r.Sel == ":root" || strings.Contains(r.Sel, ".visually-hidden") {
			continue
		}
		for _, decl := range strings.Split(r.Body, ";") {
			prop, val, ok := strings.Cut(decl, ":")
			if !ok || !spacing.MatchString(strings.TrimSpace(prop)) {
				continue
			}
			if rawPx.MatchString(varCall.ReplaceAllString(val, "")) {
				t.Errorf("%s { %s:%s }: a raw px spacing where a --space-* token exists", r.Sel, strings.TrimSpace(prop), val)
			}
		}
	}
}

// A2 section 7: the stylesheet may grow to 24 KiB at most.
func TestV3S1StylesheetByteCap(t *testing.T) {
	if n := len(v3CSS(t)); n > 24*1024 {
		t.Errorf("dashboard.css is %d bytes, over the 24 KiB cap of ADR-023 A2 section 7", n)
	}
}

// Gate 4: a timeline item sits inside a card; it has no border and no radius of its own, a hairline separates items.
func TestV3S1TimelineItemIsNotACardInACard(t *testing.T) {
	for _, r := range flatRules(v3CSS(t)) {
		if r.Sel == ".tl-item" {
			if strings.Contains(r.Body, "border") || strings.Contains(r.Body, "radius") {
				t.Errorf(".tl-item still draws a box inside the card: %s", strings.TrimSpace(r.Body))
			}
			return
		}
	}
	t.Error("no .tl-item rule")
}

// Gate 63: no middle dot between two links, in any rendered page and in the template source.
func TestV3S1NoMiddleDot(t *testing.T) {
	src, err := os.ReadFile("shell.go")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(src), "·") {
		t.Error("shell.go joins text with a middle dot")
	}
	pages := v2Pages(t)
	_, pages["timeline"], _ = v2Get(t, s4Handler(s4Source(false), nil), s4Page)
	for name, body := range pages {
		if strings.Contains(body, "·") {
			t.Errorf("page %s contains a middle dot", name)
		}
	}
}

// Gate 38iii: no <span class="label"> (an accent word) inside a heading, on any page.
func TestV3S1NoLabelSpanInAHeading(t *testing.T) {
	heading := regexp.MustCompile(`(?s)<h[1-6][^>]*>.*?</h[1-6]>`)
	pages := v2Pages(t)
	_, pages["timeline"], _ = v2Get(t, s4Handler(s4Source(false), nil), s4Page)
	for name, body := range pages {
		for _, h := range heading.FindAllString(body, -1) {
			if strings.Contains(h, `class="label"`) {
				t.Errorf("page %s: a label span inside a heading: %s", name, h)
			}
		}
	}
}

// Gate 49: a long clickable label (over 20 characters) carries the nowrap class, and the class exists.
func TestV3S1LongButtonLabelsDoNotWrap(t *testing.T) {
	long := regexp.MustCompile(`<a class="([^"]*\bbtn\b[^"]*)"[^>]*>([^<]{21,})</a>`)
	pages := v2Pages(t)
	_, pages["timeline"], _ = v2Get(t, s4Handler(s4Source(false), nil), s4Page)
	seen := 0
	for name, body := range pages {
		for _, m := range long.FindAllStringSubmatch(body, -1) {
			seen++
			if !strings.Contains(" "+m[1]+" ", " nowrap ") {
				t.Errorf("page %s: the button %q is long and wraps", name, m[2])
			}
		}
	}
	if seen == 0 {
		t.Error("no long button label found: the fixture no longer exercises the gate")
	}
	found := false
	for _, r := range flatRules(v3CSS(t)) {
		if strings.Contains(r.Sel, ".nowrap") && strings.Contains(r.Body, "white-space: nowrap") {
			found = true
		}
	}
	if !found {
		t.Error("the stylesheet has no .nowrap rule with white-space: nowrap")
	}
}

// A2 section 5: short nav labels.
func TestV3S1NavLabels(t *testing.T) {
	label := regexp.MustCompile(`<li><a href="[^"]*"[^>]*>([^<]*)</a></li>`)
	for name, body := range v2Pages(t) {
		var got []string
		for _, m := range label.FindAllStringSubmatch(navOf(body), -1) {
			got = append(got, m[1])
		}
		if strings.Join(got, "|") != "Sessions|Executions|Catalog|Audit|Health" {
			t.Errorf("page %s: the nav labels are %v", name, got)
		}
	}
}

func navOf(body string) string {
	i := strings.Index(body, `<nav aria-label="Main">`)
	j := strings.Index(body, "</nav>")
	if i < 0 || j < i {
		return ""
	}
	return body[i:j]
}

// A2 section 5: the hint is a native <details> with a "?" summary style; it exists in the stylesheet, works without
// script, and the timeline page folds its legend and its two notes (chat text, order) into one hint. The redaction
// caveat of ADR-031 S4 is one visible line outside it, and both S4 sentences stay on the page and in the JSON twin.
func TestV3S1HintControlOnTheTimelinePage(t *testing.T) {
	h := s4Handler(s4Source(false), nil)
	_, html, _ := v2Get(t, h, s4Page)
	hint := regexp.MustCompile(`(?s)<details class="hint">(.*?)</details>`)
	ms := hint.FindAllStringSubmatch(html, -1)
	if len(ms) != 1 {
		t.Fatalf("the timeline page has %d hint controls, want exactly 1", len(ms))
	}
	inner := ms[0][1]
	if !strings.Contains(inner, "<summary") || !strings.Contains(inner, "How to read this page") {
		t.Errorf("the hint has no summary 'How to read this page': %s", inner)
	}
	for _, want := range []string{"Cirak does not see the chat text", "MCP call from Chat", "Newest first. Items come from three sources"} {
		if !strings.Contains(inner, want) {
			t.Errorf("the hint lacks %q", want)
		}
	}
	// the one visible line, outside every <details>
	outside := hint.ReplaceAllString(html, "")
	if !strings.Contains(outside, `<p class="label" id="note-redaction">Redaction is a convenience: a secret that matches no pattern is still shown.</p>`) {
		t.Error("the redaction caveat is not one visible line on the timeline page")
	}
	// both ADR-031 S4 sentences stay on the page and in the JSON twin
	_, js, _ := v2Get(t, h, s4JSON)
	for _, want := range []string{"Cirak does not see the chat text", "Redaction is a convenience: a secret that matches no pattern is still shown"} {
		if !strings.Contains(html, want) || !strings.Contains(js, want) {
			t.Errorf("%q must stay on the page and in the JSON twin", want)
		}
	}
	found := false
	for _, r := range flatRules(v3CSS(t)) {
		if strings.Contains(r.Sel, ".hint") {
			found = true
		}
	}
	if !found {
		t.Error("the stylesheet has no .hint rule")
	}
}

// The session page keeps the redaction caveat visible as one line (it shows harness text) and moves the two
// code-server and terminal notes behind a hint next to the buttons; the UNVERIFIED label stays in the hint text.
func TestV3S1SessionPageHintAndRedactionLine(t *testing.T) {
	body := v2Pages(t)["detail"]
	if !strings.Contains(body, `<p class="label" id="note-redaction">Redaction is a convenience: a secret that matches no pattern is still shown.</p>`) {
		t.Error("the session page lacks the one-line redaction caveat")
	}
	for name, b := range v2Pages(t) {
		if !strings.HasPrefix(name, "detail") {
			continue
		}
		if strings.Contains(b, "A convenience, not a confinement") && !strings.Contains(b, `<details class="hint"><summary>`) {
			t.Errorf("%s: the code-server note is printed inline, not in a hint", name)
		}
		if strings.Contains(b, "UNVERIFIED") {
			inHint := false
			for _, m := range regexp.MustCompile(`(?s)<details class="hint">.*?</details>`).FindAllString(b, -1) {
				if strings.Contains(m, "UNVERIFIED") {
					inHint = true
				}
			}
			if !inHint {
				t.Errorf("%s: the UNVERIFIED label is outside a hint", name)
			}
		}
	}
}

var (
	v3Strip    = regexp.MustCompile(`(?s)<(script|style)[^>]*>.*?</(script|style)>`)
	v3Hint     = regexp.MustCompile(`(?s)<details class="hint">.*?</details>`)
	v3Tag      = regexp.MustCompile(`<[^>]*>`)
	v3Data     = regexp.MustCompile(`<(table|dl|ol|section|ul class="files"|pre)\b`)
	v3Sentence = regexp.MustCompile(`[.!?]( |$)`)
)

// staticSentencesAbove counts the sentences of the static paragraphs (<p class="label"> or plain <p>) between the
// first h1 and the first data region, with every hint, script and dynamic banner removed.
func staticSentencesAbove(body string) int {
	body = v3Strip.ReplaceAllString(body, "")
	body = v3Hint.ReplaceAllString(body, "")
	i := strings.Index(body, "<h1")
	if i < 0 {
		return -1
	}
	body = body[i:]
	if loc := v3Data.FindStringIndex(body); loc != nil {
		body = body[:loc[0]]
	}
	n := 0
	for _, p := range regexp.MustCompile(`(?s)<p( [^>]*)?>(.*?)</p>`).FindAllStringSubmatch(body, -1) {
		if strings.Contains(p[1], `role="status"`) || strings.Contains(p[1], `id="stale"`) {
			continue // a dynamic banner is not static text
		}
		n += len(v3Sentence.FindAllString(strings.TrimSpace(v3Tag.ReplaceAllString(p[2], ""))+" ", -1))
	}
	return n
}

// A2 section 5, the word budget: at most two sentences of static text above the first data region of a page that
// shows harness text (the visible redaction line is one of them).
func TestV3S1WordBudget(t *testing.T) {
	_, tl, _ := v2Get(t, s4Handler(s4Source(false), nil), s4Page)
	pages := map[string]string{"detail": v2Pages(t)["detail"], "timeline": tl}
	for name, body := range pages {
		n := staticSentencesAbove(body)
		if n < 0 {
			t.Fatalf("%s: no h1", name)
		}
		if n > 2 {
			t.Errorf("%s: %d static sentences above the first data region, want at most 2", name, n)
		}
		if n < 1 {
			t.Errorf("%s: the visible redaction line is missing (counted %d)", name, n)
		}
	}
}

// A2 section 5: a column that is empty for every row is not rendered; a column with a value in any row is
// rendered for all rows.
func TestV3S1ConditionalColumns(t *testing.T) {
	bare := []Session{
		{Harness: "opencode", ID: "ses_a", Title: "A", Root: "/srv/a", State: "idle", LastActivity: v2Now},
		{Harness: "claudecode", ID: "ses_b", Title: "B", Root: "/srv/b", State: "idle", LastActivity: v2Now},
	}
	_, body, _ := v2Get(t, v2Handler(&fakeSource{rows: bare}), "/")
	for _, gone := range []string{"Lifecycle root", "Guard", "Current execution"} {
		if strings.Contains(body, `<th scope="col">`+gone+`</th>`) {
			t.Errorf("the empty column %q is rendered", gone)
		}
	}
	if strings.Contains(body, ">None<") {
		t.Error(`a "None" cell is rendered for a column nobody uses`)
	}
	for _, keep := range []string{"Harness", "Session", "Repository and path", "State", "Last activity"} {
		if !strings.Contains(body, `<th scope="col">`+keep+`</th>`) {
			t.Errorf("the column %q is missing", keep)
		}
	}
	rows := append([]Session{}, bare...)
	rows[0].LifecycleRoot = "/srv/life"
	rows[1].Guard = Guard{Held: true, State: "running"}
	rows[1].CurrentExecution = "exec_9"
	_, body, _ = v2Get(t, v2Handler(&fakeSource{rows: rows}), "/")
	for _, want := range []string{"Lifecycle root", "Guard", "Current execution"} {
		if !strings.Contains(body, `<th scope="col">`+want+`</th>`) {
			t.Errorf("the column %q is not rendered although a row has a value", want)
		}
	}
	// with one value in a column, every row has that cell: the header count equals the cell count of each row
	ths := strings.Count(body[strings.Index(body, "<thead>"):strings.Index(body, "</thead>")], "<th ")
	for _, tr := range regexp.MustCompile(`(?s)<tr data-harness.*?</tr>`).FindAllString(body, -1) {
		if tds := strings.Count(tr, "<td"); tds != ths {
			t.Errorf("a row has %d cells under %d headers", tds, ths)
		}
	}
}

// The script rebuilds the table on every poll: it must render the same conditional columns as the server.
func TestV3S1ScriptRendersTheConditionalColumnsTheServerRenders(t *testing.T) {
	bare := []Session{
		{Harness: "opencode", ID: "ses_a", Title: "A", Root: "/srv/a", State: "idle", LastActivity: v2Now.Add(-time.Second)},
		{Harness: "claudecode", ID: "ses_b", Root: "/srv/b", State: "idle"},
	}
	mixed := append([]Session{}, bare...)
	mixed[0].LifecycleRoot = "/srv/life"
	mixed[1].CurrentExecution = "exec_9"
	for name, rows := range map[string][]Session{"bare": bare, "mixed": mixed} {
		t.Run(name, func(t *testing.T) {
			h := v2Handler(&fakeSource{rows: rows})
			live, _, model, etag := serverLive(t, h, "/")
			var body any
			if err := json.Unmarshal(model, &body); err != nil {
				t.Fatal(err)
			}
			res := runJS(t, map[string]any{"dom": listDOM(), "now": v2Now.Add(-5 * time.Second).Format(time.RFC3339), "search": "",
				"responses": []any{map[string]any{"status": 200, "body": body, "headers": map[string]string{"ETag": etag}}},
				"steps":     []any{map[string]any{"advance": 5000}}})
			if normHTML(res.Live) != live {
				t.Errorf("the script's live region differs from the server's.\nscript: %s\nserver: %s", normHTML(res.Live), live)
			}
		})
	}
}
