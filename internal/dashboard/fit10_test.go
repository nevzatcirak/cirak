package dashboard

import (
	"regexp"
	"strings"
	"testing"
)

// CONSOLE-FIT-10 (task #2627): an open file on the Changes tab as in the approved C-Changes.

func fit10Body(t *testing.T, head string) string {
	t.Helper()
	ask := fit3Ask("pending")
	lp := linesRig(ask)
	lp.ans.Patch = "@@ -12,3 +12,7 @@ func main() {\n addr := cfg.Listen\n-sockets := openSockets(cfg)\n+l, err := net.Listen(\"tcp\", addr)\n+if err != nil {\n@@ -40,2 +44,3 @@\n context\n+more\n"
	if head != "" {
		lp.ans.Head = head
	}
	code, body, _ := linesGet(t, lp, "/projects/login-keycloak/main/kindi/changes/0")
	if code != 200 {
		t.Fatalf("%d", code)
	}
	return body
}

// item 1: the open file is its own row of the one list; the others follow; no block above and the same file again below.
func TestFit10TheOpenFileIsItsOwnRowOfTheOneList(t *testing.T) {
	body := fit10Body(t, "")
	ul := strings.Index(body, `<ul class="hrows agent-rows agent-files"`)
	sec := strings.Index(body, `<section class="lines"`)
	if ul < 0 || sec < ul {
		t.Fatalf("the lines are not inside the list (list at %d, lines at %d)", ul, sec)
	}
	if n := strings.Count(body, ">internal/refusal.go<"); n != 1 {
		t.Errorf("the open file's name stands %d times, want once", n)
	}
	i, j := strings.Index(body, `<li class="hrow hrow-open" aria-current="true"><section class="lines"`), strings.Index(body, `href="/projects/login-keycloak/main/kindi/changes/1"`)
	if i < 0 || j < i {
		t.Errorf("the open row (%d) is not first, with the other files after it (%d)", i, j)
	}
}

// item 3: the sign in its own column (a line without one keeps the column), "@@" never as text, a gap with the place in words for a screen reader.
func TestFit10TheSignHasItsOwnColumnAndAHunkIsAGap(t *testing.T) {
	body := fit10Body(t, "")
	for _, want := range []string{
		`<span class="ln del"><span class="mk">−</span><span class="tx">sockets := openSockets(cfg)</span></span>`,
		`<span class="ln add"><span class="mk">&#43;</span><span class="tx">if err != nil {</span></span>`,
		`<span class="ln"><span class="mk"> </span><span class="tx">addr := cfg.Listen</span></span>`,
		`<span class="ln gap"><span class="visually-hidden">Changes from line 12, in func main() {</span></span>`,
		`<span class="ln gap"><span class="visually-hidden">Changes from line 44</span></span>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the lines lack %s", want)
		}
	}
	pre := body[strings.Index(body, `<pre class="diff"`):strings.Index(body, "</pre>")]
	if strings.Contains(pre, "@@") {
		t.Error("an @@ line stands as text")
	}
	if regexp.MustCompile(`class="tx">[+−]`).MatchString(pre) {
		t.Error("a sign stays in the text")
	}
}

// item 5: "As pushed, commit ..., the one Merge brings" is in "What Cirak checks"; on the page only when the lines are NOT of the commit Merge brings.
func TestFit10TheCommitNoteIsInTheChecksUnlessTheLinesAreOfAnother(t *testing.T) {
	same := fit10Body(t, "")
	lines := same[strings.Index(same, `<section class="lines"`):strings.Index(same, "</section>")]
	if strings.Contains(lines, "As pushed") {
		t.Error("the note stands on the page though the lines are what Merge brings")
	}
	checks := same[strings.Index(same, "What Cirak checks"):]
	checks = checks[:strings.Index(checks, "</details>")]
	if !strings.Contains(checks, "as pushed, the commit Merge brings") {
		t.Errorf("What Cirak checks does not say it: %s", checks)
	}
	other := fit10Body(t, "fedcba9876543210fedcba9876543210fedcba98")
	if !strings.Contains(other[strings.Index(other, `<section class="lines"`):], "As pushed, commit <code>fedcba9</code>, not the commit Merge brings") {
		t.Error("lines of another commit say nothing on the page")
	}
	if c := other[strings.Index(other, "What Cirak checks"):]; strings.Contains(c[:strings.Index(c, "</details>")], "as pushed, the commit Merge brings") {
		t.Error("the checks claim the lines are what Merge brings, though they are of another commit")
	}
}

// item 6
func init() {
	fit8Table = append(fit8Table,
		fit8Row{fit8Base, ".lines .mk", "width", "16px", "C-Changes: the sign has 16px"},
		fit8Row{fit8Base, ".lines pre.diff .ln.gap", "height", "8px", "a gap between two pieces"})
}

// WRITTEN-88 changed the answer of the desk: a file only written whole is "+88" alone, never "−0" (see TestAFileOnlyWrittenWholeShowsItsAddedLinesAndNoRemovedCount).
func TestFit10AFileOnlyWrittenIsPlusAlone(t *testing.T) {
	if got := changeValue(FileChange{Writes: 1, Added: 88}); got != "+88" {
		t.Errorf("a written file: %q, want +88", got)
	}
}

// items 2 and 4: the text stands on the content's edge on a desktop (the tint reaches 12px beyond it), the tints are the approved ones in light and keep enough contrast in dark.
func TestFit10TheLinesStandOnTheContentEdgeAndTheTintsAreTheApprovedOnes(t *testing.T) {
	css := v3CSS(t)
	for sel, want := range map[string]string{".lines h2": "margin-inline", "pre.diff .ln": "padding", ".lines pre.diff": "margin-inline"} {
		if _, ok := fit8Value(css, "", sel, want); !ok {
			t.Errorf("%s has no %s on a desktop", sel, want)
		}
	}
	if v, _ := fit8Value(css, "", ".lines h2", "margin-inline"); v != "calc(-1 * var(--space-3))" {
		t.Errorf("the name row's tint reaches %q beyond the content edge", v)
	}
	if v, _ := fit8Value(css, "", "pre.diff .ln", "padding"); v != "1px var(--space-3)" {
		t.Errorf("a line's padding on a desktop is %q: the text stands on the content edge", v)
	}
}

// item 4: the tints of an added and a removed line are the approved ones in light, and in both themes the text on them reads at 7:1 (the two light blocks are the reference file's, so the token test pins them too).
func TestFit10TheTintsOfTheLinesAreTheApprovedAndReadInBothThemes(t *testing.T) {
	css := readCSS(t, embeddedCSS)
	for _, block := range []string{lightMediaSel, lightToggleSel} {
		tok := blockTokens(css, block)
		if tok["--diff-add"] != "#DDF0E6" || tok["--diff-del"] != "#F8E2DC" {
			t.Errorf("%s: add %q del %q, the approved C-Changes has #DDF0E6 and #F8E2DC", block, tok["--diff-add"], tok["--diff-del"])
		}
	}
	for name, tok := range map[string]map[string]string{"dark": rootTokens(css), "light": lightTokens(css, lightToggleSel)} {
		for _, k := range []string{"diff-add", "diff-del"} {
			fg, bg := parseColour(t, tok["--text"]), parseColour(t, tok["--"+k])
			if r := ratio(fg, bg); r < 7 {
				t.Errorf("%s: the text on %s reads at %.1f:1, want 7:1", name, k, r)
			}
		}
	}
}
