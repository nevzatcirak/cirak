package dashboard

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"html"
	"math/rand"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// Task #1617 (UI-TRANSCRIPT): the transcript page as designed. Fake sources only.

// ---- 1. the closed Markdown subset ----

func TestMarkdownRendersTheClosedSubset(t *testing.T) {
	for _, c := range []struct{ name, in, want string }{
		{"plain", "hello", "<p>hello</p>"},
		{"bold", "a **b** c", "<p>a <strong>b</strong> c</p>"},
		{"inline code", "run `go test` now", "<p>run <code>go test</code> now</p>"},
		{"bold with code", "**use `x`**", "<p><strong>use <code>x</code></strong></p>"},
		{"fence", "```go\nif a < b {\n}\n```", "<pre><code>if a &lt; b {\n}</code></pre>"},
		{"unclosed fence runs to the end", "```\nx", "<pre><code>x</code></pre>"},
		{"unordered", "- one\n- two", "<ul><li>one</li><li>two</li></ul>"},
		{"star and plus items", "* one\n+ two", "<ul><li>one</li><li>two</li></ul>"},
		{"ordered", "1. one\n2) two", "<ol><li>one</li><li>two</li></ol>"},
		{"a list ends at a blank line", "- a\n\nafter", "<ul><li>a</li></ul><p>after</p>"},
		{"two paragraphs", "one\n\ntwo", "<p>one</p><p>two</p>"},
		{"a paragraph keeps its line break as text", "one\ntwo", "<p>one\ntwo</p>"},
		{"an opener with no closer is text", "a ** b ` c", "<p>a ** b ` c</p>"},
		{"a bold opener with a space is text", "** a**", "<p>** a**</p>"},
		{"empty", "", ""},
	} {
		if got := string(renderMarkdown(c.in)); got != c.want {
			t.Errorf("%s: %q gave %q, want %q", c.name, c.in, got, c.want)
		}
	}
}

func TestMarkdownNeverActivatesALinkOrPassesHTML(t *testing.T) {
	for _, in := range []string{
		"[x](http://evil.example/)", "<a href=\"http://evil.example/\">x</a>", "http://evil.example/ and https://x", "![i](http://e/x.png)",
		"<script>alert(1)</script>", "<img src=x onerror=alert(1)>", "**<b>x</b>**", "`<i>`", "- <u>x</u>", "```\n<script>\n```", "javascript:alert(1)", "&lt;b&gt; &amp;",
	} {
		out := string(renderMarkdown(in))
		if strings.Contains(out, "<a ") || strings.Contains(out, "<img") || strings.Contains(out, "<script") || strings.Contains(out, "href") && strings.Contains(out, "=\"") {
			t.Errorf("%q gave an active element: %s", in, out)
		}
		if bad := mdStrayTags(out); bad != "" {
			t.Errorf("%q gave a tag outside the closed set: %s in %s", in, bad, out)
		}
	}
}

var mdTag = regexp.MustCompile(`<[^>]*>`)

// mdStrayTags returns the first tag of out that is not one of the closed, attribute-free set, and any raw "<" or ">" left in the text.
func mdStrayTags(out string) string {
	for _, tag := range mdTag.FindAllString(out, -1) {
		switch tag {
		case "<p>", "</p>", "<strong>", "</strong>", "<code>", "</code>", "<pre>", "</pre>", "<ul>", "</ul>", "<ol>", "</ol>", "<li>", "</li>":
		default:
			return tag
		}
	}
	if rest := mdTag.ReplaceAllString(out, ""); strings.ContainsAny(rest, "<>\"'") {
		return "a raw < > or quote in " + rest
	}
	return ""
}

// mdSyntax are the characters the renderer may consume as Markdown syntax; the text check below leaves them out on both sides.
const mdSyntax = "`*-+.)0123456789 \t\n"

func mdText(s string) string {
	return strings.Map(func(r rune) rune {
		// the renderer trims with strings.TrimSpace, so \f, \v, U+0085 and U+00A0 are blank to it, as is every rune unicode.IsSpace names
		if strings.ContainsRune(mdSyntax, r) || unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
}

// checkMarkdown is the property of the fuzz test: the output holds only the closed tag set, and stripping the tags gives the input's text (apart from the syntax characters).
func checkMarkdown(t *testing.T, in string) {
	t.Helper()
	out := string(renderMarkdown(in))
	if bad := mdStrayTags(out); bad != "" {
		t.Fatalf("%q: tag outside the closed set: %s\n%s", in, bad, out)
	}
	got := mdText(html.UnescapeString(mdTag.ReplaceAllString(out, "")))
	// a fence line and a language word are syntax too: compare with the fence lines removed
	var keep []string
	for _, l := range strings.Split(strings.ReplaceAll(strings.ReplaceAll(in, "\r\n", "\n"), "\r", "\n"), "\n") {
		if !mdFence(l) {
			keep = append(keep, l)
		}
	}
	want := mdText(strings.Join(keep, "\n"))
	if got != want {
		t.Fatalf("%q: the text changed\n got %q\nwant %q\nout %s", in, got, want, out)
	}
}

func FuzzMarkdownKeepsTheTagSetClosedAndTheText(f *testing.F) {
	for _, s := range []string{"", "a **b** `c`", "```\n<x>\n```", "- a\n1. b", "<script>", "[x](y)", "**", "`", "```go", "a&b\"c'd", "\r\n\r", "**`x**`"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if !utf8.ValidString(s) { // the pages hand the renderer text that cleanTranscriptText made valid; the tag-stripped output of invalid bytes may join into a valid rune
			t.Skip()
		}
		checkMarkdown(t, s)
	})
}

// The fuzz target's seeds run in a plain go test; this adds a fixed-seed random sweep over the characters that matter, so the property is checked on every run.
func TestMarkdownPropertyOverRandomInput(t *testing.T) {
	alphabet := []string{"a", "b", " ", "\n", "\n\n", "`", "```", "**", "*", "-", "- ", "1. ", "2) ", "<", ">", "&", "\"", "'", "<b>", "</p>", "[", "](", ")", "http://x/", "é", "\t"}
	rng := rand.New(rand.NewSource(1617))
	for i := 0; i < 4000; i++ {
		var b strings.Builder
		for n := rng.Intn(24); n >= 0; n-- {
			b.WriteString(alphabet[rng.Intn(len(alphabet))])
		}
		checkMarkdown(t, b.String())
	}
}

// Redaction and the caps run BEFORE the rendering: a planted token in a prompt, in prose and in a fenced block never reaches the page, and the cap bounds what is rendered.
func TestMarkdownRunsAfterRedactionAndTheCaps(t *testing.T) {
	run := trRunOf(1, prose("**"+plantedGhp+"** and\n```\n"+plantedGhp+"\n```\n- mail a@b.io"), prose(strings.Repeat("word ", trMaxProse)))
	run.Prompt = "use `" + plantedGhp + "` now"
	_, body, _ := trGet(t, newTrSource(TranscriptModel{State: TranscriptOK, Runs: []TranscriptRun{run}}), "/session/claudecode/"+trSession+"/transcript")
	for _, secret := range []string{plantedGhp, "a@b.io"} {
		if strings.Contains(body, secret) {
			t.Errorf("%q reached the page through the renderer", secret)
		}
	}
	if !strings.Contains(body, "<strong>[redacted]</strong>") || !strings.Contains(body, "<pre><code>[redacted]</code></pre>") {
		t.Errorf("the redacted text is not rendered as markdown:\n%s", between(t, body, `<ol class="tr-items"`, `</ol>`))
	}
	if n := strings.Count(between(t, body, `<ol class="tr-items"`, `</ol>`), "word"); n == 0 || n > trMaxProse/4 {
		t.Errorf("the cap did not bound the rendered prose: %d words", n)
	}
}

func TestMarkdownIsRenderedInProseAndPromptsAndNeverInTheLiveScript(t *testing.T) {
	run := trRunOf(1, prose("see **this** and `that`"))
	run.Prompt = "1. first\n2. second"
	body := t8Get(t, t8Model(run), "/session/claudecode/"+t8UUID+"/transcript")
	for _, want := range []string{`<div class="msg-text tr-md"><p>see <strong>this</strong> and <code>that</code></p></div>`, `<div class="msg-text tr-md"><ol><li>first</li><li>second</li></ol></div>`} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	if strings.Contains(body, "**this**") || strings.Contains(body, "`that`") {
		t.Error("raw markdown is still shown")
	}
}

func TestTheTerminalTailAndTheTimelineRenderMarkdownToo(t *testing.T) {
	m := TranscriptModel{State: TranscriptTerminalTail, Tail: []TailEntry{{Role: "assistant", Kind: "text", Text: "did **it**"}}}
	if body := t8Get(t, m, "/session/claudecode/"+t8UUID+"/transcript"); !strings.Contains(body, `<p>did <strong>it</strong></p>`) {
		t.Error("the terminal tail shows raw markdown")
	}
}

// ---- 2. the title ----

func TestTheBootstrapPromptIsNeverATitle(t *testing.T) {
	for _, c := range []struct{ name, title, want string }{
		{"the bootstrap text", bootstrapPromptText, "docs 716f2b8a"},
		{"the bootstrap text cut for a row", truncRunes(bootstrapPromptText, maxTitleRunes), "docs 716f2b8a"},
		{"the bootstrap text and more", bootstrapPromptText + " Thanks.", "docs 716f2b8a"},
		{"empty", "", "docs 716f2b8a"},
		{"blanks", " \n ", "docs 716f2b8a"},
		{"the harness's own title", "Fix the retry test", "Fix the retry test"},
		{"the first line of a prompt", "Fix the retry test\nand then the docs", "Fix the retry test"},
		{"a long first line is capped", strings.Repeat("x", 400), strings.Repeat("x", 4*titleRunes) + "…"}, // the page shows titleRunes of it: redactRow cuts after redaction
	} {
		if got := sessionTitle(c.title, "/srv/demo/work/site/docs", t8UUID); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	// the same rule on every page that shows a title
	claude := Session{Harness: "claudecode", ID: t8UUID, Title: bootstrapPromptText, Root: "/srv/demo/work/site/docs", State: "idle", LastActivity: v2Now}
	src := &trSource{fakeSource: &fakeSource{rows: []Session{claude}, details: map[string]SessionDetail{"claudecode/" + t8UUID: {Session: claude}}}, model: t8Model(trRunOf(1))}
	for _, path := range []string{"/sessions", "/session/claudecode/" + t8UUID} {
		_, body, _ := trGet(t, src, path)
		if strings.Contains(body, "created by Cirak") {
			t.Errorf("%s shows the bootstrap prompt", path)
		}
		if !strings.Contains(body, "docs 716f2b8a") {
			t.Errorf("%s lacks the repository and short id title", path)
		}
	}
}

func TestTheBreadcrumbNamesTheRepository(t *testing.T) {
	body := t8Get(t, t8Model(trRunOf(1)), "/session/claudecode/"+t8UUID)
	if !strings.Contains(body, `<a href="/sessions">Sessions</a> <span aria-hidden="true">/</span> <span>docs</span></nav>`) {
		t.Errorf("breadcrumb:\n%s", between(t, body, `<nav class="breadcrumb"`, `</nav>`))
	}
}

// ---- 3. the table is closed ----

func TestTheRunTableIsInAClosedDetailsOpenedByItsSummary(t *testing.T) {
	body := t8Get(t, t8Model(trRunOf(1), trRunOf(2)), "/session/claudecode/"+t8UUID)
	if !strings.Contains(body, `<details class="rs-details" id="rs-table"><summary>Runs as a table</summary>`) || strings.Contains(body, `<details class="rs-details" id="rs-table" open`) {
		t.Error("the table is not in a closed details")
	}
	if !strings.Contains(body, `<caption>Runs of the session</caption>`) {
		t.Error("the table lost its caption for a screen reader")
	}
}

// ---- 4. the state colours ----

func TestRunStateChipsUseTheStateColourPairs(t *testing.T) {
	failed, interrupted, open := trRunOf(2), trRunOf(3), trRunOf(4)
	failed.State, interrupted.State, open.State, open.Ended = "failed", "interrupted", "", time.Time{}
	denied := trRunOf(1)
	denied.Denials = 2
	body := t8Get(t, t8Model(denied, failed, interrupted, open), "/session/claudecode/"+t8UUID+"/transcript")
	for _, want := range []string{
		`<span class="chip chip--ok">completed</span>`, `<span class="chip chip--error">failed</span>`, `<span class="chip chip--warn">interrupted</span>`,
		`<span class="chip chip--error">denied ×2</span>`, `<span class="chip chip--info">open</span>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
}

// ---- 5. the older runs ----

func TestOlderRunsAreOneLineThatOpensToTheirLinks(t *testing.T) {
	var runs []TranscriptRun
	for i := 1; i <= 6; i++ {
		runs = append(runs, trRunOf(i))
	}
	body := t8Get(t, t8Model(runs...), "/session/claudecode/"+t8UUID+"/transcript")
	if n := strings.Count(body, `<details class="tr-older">`); n != 1 {
		t.Fatalf("%d older groups, want one", n)
	}
	grp := between(t, body, `<details class="tr-older">`, `</details>`)
	for _, want := range []string{`<summary>Runs 1-3 · 2 min 03 s · $0.04</summary>`, `?run=1"`, `?run=2"`, `?run=3"`} {
		if !strings.Contains(grp, want) {
			t.Errorf("the group lacks %q", want)
		}
	}
	if strings.Contains(body, `<p class="tr-run-line"`) {
		t.Error("an older run is still a loose paragraph")
	}
}

// ---- 6. the notes ----

func TestTheTwoNotesAreOneLineAndAHint(t *testing.T) {
	body := t8Get(t, t8Model(trRunOf(1)), "/session/claudecode/"+t8UUID+"/transcript")
	notes := between(t, body, `<div class="tr-notes label">`, `</div>`)
	for _, want := range []string{trNoteShort, `<details class="tr-hint"><summary aria-label="More about this page">?</summary>`, `Commands and tool output are not in this page.`, `Search accepts letters`} {
		if !strings.Contains(notes, want) {
			t.Errorf("the notes lack %q", want)
		}
	}
	if strings.Count(body, `class="label">Note:`) != 0 {
		t.Error("the loose search note is still above the transcript")
	}
}

// ---- 7. the chips ----

func TestAChipShowsOnlyAKnownValueAndTheOthersAreListedOnce(t *testing.T) {
	m := t8Model(trRunOf(1))
	body := t8Get(t, m, "/session/claudecode/"+t8UUID)
	if strings.Contains(body, `chip chip--outline">Worker profile`) || strings.Contains(body, "not recorded</span>") {
		t.Error("a not-recorded chip is shown")
	}
	if !strings.Contains(body, `Start evidence: not recorded for Worker profile, Sandbox, CLI version.`) {
		t.Error("the unknown facts are not listed in one line")
	}
	m.CLIVersion, m.WorkerProfile = "2.1.4", "worker"
	body = t8Get(t, m, "/session/claudecode/"+t8UUID)
	for _, want := range []string{`<span class="chip chip--outline">CLI version: 2.1.4</span>`, `<span class="chip chip--outline">Worker profile: worker</span>`, `Start evidence: not recorded for Sandbox.`} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	m.CLIVersion, m.WorkerProfile, m.Sandbox = "2.1.4", "worker", "docker"
	if body = t8Get(t, m, "/session/claudecode/"+t8UUID); strings.Contains(body, "Start evidence: not recorded") {
		t.Error("the evidence line stays when every fact is known")
	}
	m.CLIVersion = "<b>" + plantedGhp
	if body = t8Get(t, m, "/session/claudecode/"+t8UUID); strings.Contains(body, plantedGhp) || strings.Contains(body, "<b>") {
		t.Error("a fact reached the page unredacted or unescaped")
	}
}

// Unchanged: no command text, no tool output, no thinking.
func TestTheTranscriptStillShowsNoCommandOutputOrThinking(t *testing.T) {
	body := t8Get(t, t8Model(trRunOf(1, tool("Bash", "rm -rf /"), prose("done"))), "/session/claudecode/"+t8UUID+"/transcript")
	if strings.Contains(body, "rm -rf") || strings.Contains(body, "thinking") {
		t.Error("a command or thinking reached the page")
	}
	if code, _, _ := trGet(t, newTrSource(t8Model(trRunOf(1))), "/session/claudecode/"+trSession+"/transcript"); code != http.StatusOK {
		t.Errorf("transcript: %d", code)
	}
}

// The dashboard's copy of the bootstrap text is the adapter's (the dashboard cannot import the adapter in production code; this test keeps the two together).
func TestTheDashboardBootstrapTextIsTheAdapters(t *testing.T) {
	if bootstrapPromptText != claudecode.CirakBootstrapPrompt {
		t.Fatalf("dashboard %q != adapter %q", bootstrapPromptText, claudecode.CirakBootstrapPrompt)
	}
}

// The overview's fleet lanes take their title from the same rows: a bootstrap title never labels a lane (task #1617 item 2, "the same rule in /sessions and /").
func TestTheFleetLaneNeverCarriesTheBootstrapTitle(t *testing.T) {
	sess := ov4Sessions()
	for i := range sess {
		sess[i].Title = bootstrapPromptText
	}
	rows, _ := listRows(sess, DefaultRedactor())
	f := buildFleet(ov4Execs(), rows, v2Now)
	if f == nil || len(f.Lanes) == 0 {
		t.Fatal("no fleet chart")
	}
	for _, l := range f.Lanes {
		if strings.Contains(l.Title, "created by Cirak") || l.Title == "" {
			t.Errorf("lane title %q", l.Title)
		}
	}
}

// ---- review fixes (task #1664: reviews #1638 and #1639 of PR #1632) ----

// The fuzz target is red as shipped on a form feed and on a vertical tab (#1638 P3-1, #1639 P3-1): these are its failing inputs, plus the other blanks strings.TrimSpace knows.
func TestMarkdownOracleHoldsOnEveryBlankTheRendererTrims(t *testing.T) {
	for _, in := range []string{"\f", "\v", "\u0085", "\u00a0", "a\fb", "\v\n\f", " \u2003 ", "**\f**", "- \f", "x\u00a0\n- y"} {
		checkMarkdown(t, in)
	}
}

// #1639 P2-1: the terminal tail renders the REDACTED text. A secret and an address in a tail entry reach neither the text nor the Markdown of it (a mutant that rendered e.Text failed nothing).
func TestTheTerminalTailRendersTheRedactedTextNeverTheRawEntry(t *testing.T) {
	m := TranscriptModel{State: TranscriptTerminalTail, Tail: []TailEntry{
		{Role: "assistant", Kind: "text", Text: "token **" + plantedGhp + "** and `" + plantedGhp + "`\n```\n" + plantedGhp + "\n```\n- mail a@b.io"},
		{Role: "user", Kind: "text", Text: "again " + plantedGhp},
	}}
	body := t8Get(t, m, "/session/claudecode/"+t8UUID+"/transcript")
	for _, secret := range []string{plantedGhp, "ghp_PLANTED", "a@b.io"} {
		if strings.Contains(body, secret) {
			t.Errorf("%q reached the page through the terminal tail", secret)
		}
	}
	for _, want := range []string{"<strong>[redacted]</strong>", "<code>[redacted]</code>", "<pre><code>[redacted]</code></pre>"} {
		if !strings.Contains(body, want) {
			t.Errorf("the tail does not render the redacted text as Markdown: lacks %s", want)
		}
	}
}

// #1638 P2-1 / #1639 P3-2: the title is cut AFTER redaction. A token across the 80th rune used to leave its prefix on the page (B's probe: 60 to 76 x, a space, a token).
func TestATokenAcrossTheTitleCutIsRedactedWholeNotCutIntoAPrefix(t *testing.T) {
	for n := 60; n <= 76; n += 2 {
		title := strings.Repeat("x", n) + " " + plantedGhp
		for _, page := range []string{"/sessions", "/session/claudecode/" + t8UUID + "/transcript"} {
			claude := Session{Harness: "claudecode", ID: t8UUID, Title: title, Root: "/srv/demo/work/site/docs", State: "idle", LastActivity: v2Now}
			src := &trSource{fakeSource: &fakeSource{rows: []Session{claude}, details: map[string]SessionDetail{"claudecode/" + t8UUID: {Session: claude}}}, model: t8Model(trRunOf(1, prose("hi")))}
			_, body, _ := trGet(t, src, page)
			if strings.Contains(body, "ghp_") {
				t.Errorf("%d x, %s: a prefix of the token is on the page: %s", n, page, between(t, body, "<title>", "</title>"))
			}
			if n <= 66 && !strings.Contains(body, "[redacted]") { // later the word itself falls after the 80th rune
				t.Errorf("%d x, %s: the redacted word is not where the token was", n, page)
			}
		}
	}
	// the row's title is never longer than the shown cap, whatever sessionTitle keeps for the redactor
	row := toRow(Session{Harness: "claudecode", ID: t8UUID, Title: strings.Repeat("é", 400)})
	red, err := NewRedactor(nil)
	if err != nil {
		t.Fatal(err)
	}
	redactRow(red, &row)
	if got := []rune(row.Title); len(got) != titleRunes+1 {
		t.Errorf("the shown title is %d runes, want %d and the cut mark", len(got), titleRunes)
	}
}

// #1638 P3-2 / #1677 P3-1 / #1683 P3-1: no markup is made outside markdown.go and runstrip.go (a conversion to a type of html/template that the escaper trusts, or to a local name for
// one such as rendered), and every struct field of such a type, whatever its name and wherever its struct is written, is on a short list: a new one must be reviewed on purpose (it
// is the one place text could reach the page unescaped). The check reads the syntax tree, not the text (#1683: a "//" inside a string, a one-line struct, template.JS and a local
// alias got through a textual pin).
func TestTemplateHTMLIsMadeOnlyWhereTheTextIsEscaped(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatal("no source files", err)
	}
	src := map[string]string{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		src[f] = string(b)
	}
	allowed := map[string]string{ // file:name -> type
		"transcript.go:HTML": "rendered", "transcript.go:PromptHTML": "rendered", "timeline_view.go:HTML": "rendered", "transcript.go:Strip": "template.HTML", "views.go:HTML": "rendered",
	}
	problems, seen := markupProblems(t, src, allowed)
	for _, p := range problems {
		t.Error(p)
	}
	for key := range allowed {
		if !seen[key] {
			t.Errorf("the list names %s and no such field exists: the pin is out of date", key)
		}
	}
}

// The pin catches every shape the textual one let through (#1683 survivors S2, S4 to S7), and passes the package as it is.
func TestTheMarkupPinCatchesWhatTheTextualOneMissed(t *testing.T) {
	head := "package dashboard\n\nimport \"html/template\"\n\n"
	for name, body := range map[string]string{
		"S2 a conversion after a // in a string": "func f(s string) any { _ = \"a//b\"; return template.HTML(s) }\n",
		"S4 a one-line struct":                   "type x struct{ Raw template.HTML }\n",
		"S5 template.JS":                         "func f(s string) any { return template.JS(s) }\n",
		"S6 template.HTMLAttr":                   "func f(s string) any { return template.HTMLAttr(s) }\n",
		"S7 a local alias":                       "type md = template.HTML\n\nfunc f(s string) any { return md(s) }\n",
		"rendered outside markdown.go":           "func f(s string) any { return rendered(s) }\n",
		"a renamed import":                       "",
		"an anonymous struct":                    "var v = struct{ X template.URL }{}\n",
		"an embedded field":                      "type x struct{ template.HTML }\n",
		"a parenthesised conversion":             "func f(s string) any { return (template.CSS)(s) }\n",
	} {
		file := head + body
		if name == "a renamed import" {
			file = "package dashboard\n\nimport h \"html/template\"\n\nfunc f(s string) any { return h.HTML(s) }\n"
		}
		src := map[string]string{"markdown.go": "package dashboard\n\nimport \"html/template\"\n\ntype rendered = template.HTML\n", "views.go": file}
		if problems, _ := markupProblems(t, src, nil); len(problems) == 0 {
			t.Errorf("%s: not caught", name)
		}
	}
}

// markupProblems lists the conversions to markup outside markdown.go/runstrip.go, the markup type names declared outside markdown.go, and the fields of a markup type not on the
// allowed list; seen are the allowed fields found.
func markupProblems(t *testing.T, src map[string]string, allowed map[string]string) (problems []string, seen map[string]bool) {
	t.Helper()
	trusted := map[string]bool{"HTML": true, "JS": true, "JSStr": true, "HTMLAttr": true, "URL": true, "CSS": true, "Srcset": true}
	fset := token.NewFileSet()
	parsed := map[string]*ast.File{}
	names := make([]string, 0, len(src))
	for f := range src {
		names = append(names, f)
	}
	sort.Strings(names)
	for _, f := range names {
		af, err := parser.ParseFile(fset, f, src[f], parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		parsed[f] = af
	}
	tmplName := func(af *ast.File) string { // the name html/template has in this file
		for _, im := range af.Imports {
			if im.Path.Value == `"html/template"` {
				if im.Name != nil {
					return im.Name.Name
				}
				return "template"
			}
		}
		return ""
	}
	local := map[string]bool{} // package-level names for a markup type (rendered, or any alias or defined type over one)
	markup := func(af *ast.File, e ast.Expr) (string, bool) {
		for {
			p, ok := e.(*ast.ParenExpr)
			if !ok {
				break
			}
			e = p.X
		}
		switch x := e.(type) {
		case *ast.SelectorExpr:
			if id, ok := x.X.(*ast.Ident); ok && id.Name == tmplName(af) && tmplName(af) != "" && trusted[x.Sel.Name] {
				return "template." + x.Sel.Name, true
			}
		case *ast.Ident:
			if local[x.Name] {
				return x.Name, true
			}
		}
		return "", false
	}
	for changed := true; changed; { // aliases of aliases
		changed = false
		for _, f := range names {
			for _, d := range parsed[f].Decls {
				g, ok := d.(*ast.GenDecl)
				if !ok || g.Tok != token.TYPE {
					continue
				}
				for _, sp := range g.Specs {
					ts := sp.(*ast.TypeSpec)
					if _, ok := markup(parsed[f], ts.Type); ok && !local[ts.Name.Name] {
						local[ts.Name.Name], changed = true, true
						if f != "markdown.go" {
							problems = append(problems, fmt.Sprintf("%s: the type %s is a name for markup, declared outside markdown.go", fset.Position(ts.Pos()), ts.Name.Name))
						}
					}
				}
			}
		}
	}
	seen = map[string]bool{}
	for _, f := range names {
		af := parsed[f]
		free := f == "markdown.go" || f == "runstrip.go"
		ast.Inspect(af, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.CallExpr:
				if typ, ok := markup(af, x.Fun); ok && !free {
					problems = append(problems, fmt.Sprintf("%s converts to %s outside markdown.go and runstrip.go", fset.Position(x.Pos()), typ))
				}
			case *ast.StructType:
				for _, fl := range x.Fields.List {
					typ, ok := markup(af, fl.Type)
					if !ok || free {
						continue
					}
					for _, nm := range fl.Names {
						key := f + ":" + nm.Name
						seen[key] = true
						if allowed[key] != typ {
							problems = append(problems, fmt.Sprintf("%s: the field %s is typed %s: not on the list of fields that hold ready markup", fset.Position(nm.Pos()), key, typ))
						}
					}
					if len(fl.Names) == 0 {
						problems = append(problems, fmt.Sprintf("%s: an embedded %s field", fset.Position(fl.Pos()), typ))
					}
				}
			}
			return true
		})
	}
	return problems, seen
}

// #1639 DQ-1: the Markdown blocks have a style of their own (the 40 KiB cap of D104 leaves room): the paragraph and list margins and the code block.
func TestTheMarkdownBlocksHaveAStyle(t *testing.T) {
	css := v3CSS(t)
	for _, rule := range []string{".tr-md p", ".tr-md ul", ".tr-md pre", ".tr-md code"} {
		if !strings.Contains(css, rule) {
			t.Errorf("the stylesheet has no rule for %q", rule)
		}
	}
}
