package dashboard

// ADR-023 Amendment A2 (console v3), slice S1: foundations and the Hallmark fixes of section 1.2 and 1.3. The
// stylesheet and the rendered pages are checked as code, in the style of v2s1_css_test.go: the S4 timeline CSS is on
// the spacing tokens (gates 24a and 24b), a timeline item is not a card inside a card (gate 4), no template joins
// two links with a middle dot (gate 63), no accent word sits inside a heading (gate 38iii), a long clickable label
// does not wrap (gate 49), the nav labels are short, the explanation sits behind a native <details class="hint">,
// the redaction caveat stays visible as one line, a page opens with at most two static sentences, and a column
// that is empty for every row is not rendered.

import (
	"os"
	"regexp"
	"strings"
	"testing"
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
			if rawPx.MatchString(varCall.ReplaceAllString(val, "")) && !fit8Allows(r.Sel, strings.TrimSpace(prop), val) { // CONSOLE-FIT-8: the approved numbers of fit8_test.go are the one place that has raw px
				t.Errorf("%s { %s:%s }: a raw px spacing where a --space-* token exists", r.Sel, strings.TrimSpace(prop), val)
			}
		}
	}
}

// A2 section 7 let the stylesheet grow to 24 KiB at most. Task #1616 (ADR-041 section 2.7, the console on a phone) took it to 40 KiB: the sheet was
// 47 bytes under the old cap before the phone rules, and the transcript page's own rules (task UI-TRANSCRIPT) come on top.
func TestV3S1StylesheetByteCap(t *testing.T) {
	if n := len(v3CSS(t)); n > 62*1024 { // AGENT-WIDE (#2844, D234): 58 -> 62 KiB, the frame of the agent, projects and history pages. HOME-LIST (#2843) 52 -> 54 KiB on main, with PHONE-BAR 54 -> 58 KiB together: PHONE-BAR (#2867, D236): 52 -> 56 KiB (SETTINGS-FRAME #2845 had it at 52), the bar of a phone with its icons, number, fallbacks and glide (about 3.6 KB);  // PUBLISH-PAGE-2 (#2748): 48 -> 50 KiB, merged main stands at 49 377 bytes and the GitHub page needs about 600 more; HOME-ACCOUNT (task #2659): 46 -> 48 KiB, the name and initials in the header, the account page and the Chat sentence (about 1 KiB) on top of the machine pages; // CONSOLE-FIT-8 (D194, task #2579): 40 -> 44 KiB; FIX-2578 (task #2587): 44 -> 46 KiB, the machine pages (about 1.5 KiB) on top of main, which had 0.7 KiB left
		t.Errorf("dashboard.css is %d bytes, over the 62 KiB cap (ADR-023 A2 section 7, raised from 24 KiB by task #1616, from 40 KiB by task #2579 and from 44 KiB by task #2587)", n)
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
	label := regexp.MustCompile(`<span class="nav-name">([^<]*)</span>`)
	for name, body := range v2Pages(t) {
		var got []string
		for _, m := range label.FindAllStringSubmatch(navOf(body), -1) {
			got = append(got, m[1])
		}
		if strings.Join(got, "|") != "Home|Projects|History|Settings" { // CONSOLE-S1: four places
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

// ADR-023 A2 S3 replaced the conditional columns of S1 by status-first rows whose non-empty extras are text of the title line: see
// TestV3S3RowsAreStatusFirstWithoutEmptyColumns and TestV3S3ScriptRendersTheGroupsTheServerRenders.
