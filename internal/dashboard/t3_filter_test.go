package dashboard

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"
)

// ADR-041 T3 (section 2.4, invariant 10): the filters (view) and the search (q) are GET parameters answered by the server; the search reads only
// the redacted, capped text the page shows and shows no count; a tool row links to its input and output on the per-item route.

const trPage = "/session/claudecode/" + trSession + "/transcript"

func seqTool(name, path string, seq int64) TranscriptItem {
	it := tool(name, path)
	it.Seq = seq
	return it
}

// t3Model: run 1 completed with prose and tools; run 2 denied twice; run 3 failed; run 4 completed with a planted secret; run 5 open.
func t3Model() TranscriptModel {
	r1 := trRunOf(1, prose("alpha talk"), seqTool("Read", "/r/alpha.go", 11), seqTool("Bash", "", 12), TranscriptItem{Kind: ItemSubagent, Count: 2})
	r2 := trRunOf(2, prose("beta talk"), seqTool("Edit", "/r/beta.go", 21))
	r2.Denials = 2
	r3 := trRunOf(3, prose("gamma talk"))
	r3.State = "failed"
	r4 := trRunOf(4, prose("the key is "+plantedGhp+" here"), seqTool("Write", "/r/delta.go", 41))
	r5 := trRunOf(5, prose("epsilon talk"))
	r5.State, r5.Ended = "", time.Time{} // an open run
	return TranscriptModel{State: TranscriptOK, Runs: []TranscriptRun{r1, r2, r3, r4, r5}}
}

func t3Section(t *testing.T, target string) string {
	t.Helper()
	code, body, _ := trGet(t, newTrSource(t3Model()), target)
	if code != http.StatusOK {
		t.Fatalf("%s = %d", target, code)
	}
	i := strings.Index(body, `<section class="transcript cards"`)
	if i < 0 {
		t.Fatalf("%s: no transcript section", target)
	}
	return body[i:]
}

func count(s, sub string) int { return strings.Count(s, sub) }

func TestT3ViewAllIsTheDefaultAndMatchesTheUnfilteredPage(t *testing.T) {
	a, b := t3Section(t, trPage), t3Section(t, trPage+"?view=all")
	strip := regexp.MustCompile(`class="tr-filter[^"]*"( aria-current="page")?`)
	if strip.ReplaceAllString(a, "") != strip.ReplaceAllString(b, "") {
		t.Errorf("view=all differs from the default page")
	}
}

func TestT3ViewConversationListsPromptsAndProseOnly(t *testing.T) {
	sec := t3Section(t, trPage+"?view=conversation&run=1")
	if !strings.Contains(sec, "alpha talk") || !strings.Contains(sec, "prompt 1") {
		t.Errorf("conversation lacks the prose or the prompt:\n%s", sec)
	}
	if count(sec, `class="tr-tool"`) != 0 || strings.Contains(sec, "subagent thread collapsed") {
		t.Errorf("conversation shows tool rows or notes:\n%s", sec)
	}
}

func TestT3ViewToolsListsToolRowsOnly(t *testing.T) {
	sec := t3Section(t, trPage+"?view=tools&run=1")
	if count(sec, `class="tr-tool"`) != 2 || !strings.Contains(sec, "subagent thread collapsed") {
		t.Errorf("tools view rows:\n%s", sec)
	}
	if strings.Contains(sec, "alpha talk") || strings.Contains(sec, `<pre class="msg-text">prompt 1</pre>`) {
		t.Errorf("tools view shows prose or the prompt:\n%s", sec)
	}
}

// Problems: denials and failed or interrupted or unknown runs, listed across ALL runs (older ones included), each a line with its link.
func TestT3ViewProblemsListsProblemRunsAcrossRuns(t *testing.T) {
	sec := t3Section(t, trPage+"?view=problems")
	for _, want := range []string{"Run 2:", "denied ×2", "Run 3:", "failed", `/transcript?run=2"`, `/transcript?run=3"`} {
		if !strings.Contains(sec, want) {
			t.Errorf("problems lacks %q:\n%s", want, sec)
		}
	}
	for _, bad := range []string{"Run 1:", "Run 4:", "Run 5:", "Run 1<", "Run 4<", "alpha talk", "beta talk"} {
		if strings.Contains(sec, bad) {
			t.Errorf("problems shows %q:\n%s", bad, sec)
		}
	}
	if !strings.Contains(sec, "A tool call whose outcome was not recorded is not") {
		t.Errorf("the problems view does not say what it cannot list")
	}
}

func TestT3ViewProblemsWithNoProblemSaysSo(t *testing.T) {
	m := TranscriptModel{State: TranscriptOK, Runs: []TranscriptRun{trRunOf(1, prose("fine"))}}
	_, body, _ := trGet(t, newTrSource(m), trPage+"?view=problems")
	if !strings.Contains(body, "No run ended on a denial or failed.") {
		t.Errorf("no empty-problems line")
	}
}

// A view outside the closed set (the gate drops it; a direct request may still carry one) is the unfiltered page.
func TestT3UnknownViewIsUnfiltered(t *testing.T) {
	strip := regexp.MustCompile(`class="tr-filter[^"]*"( aria-current="page")?`)
	if strip.ReplaceAllString(t3Section(t, trPage+"?view=nope"), "") != strip.ReplaceAllString(t3Section(t, trPage), "") {
		t.Errorf("view=nope changed the page")
	}
}

// Search finds an entry by its shown text, across runs (older ones included), case-insensitively, and shows only matching entries.
func TestT3SearchListsMatchingEntriesAcrossRuns(t *testing.T) {
	sec := t3Section(t, trPage+"?q=BETA")
	if !strings.Contains(sec, "beta talk") || !strings.Contains(sec, "/r/beta.go") {
		t.Errorf("search missed run 2:\n%s", sec)
	}
	for _, bad := range []string{"alpha talk", "gamma talk", "epsilon talk", "/r/alpha.go"} {
		if strings.Contains(sec, bad) {
			t.Errorf("search shows the non-matching %q", bad)
		}
	}
}

// Search never matches inside a redacted span: the planted token's own letters and the marker word find nothing.
func TestT3SearchNeverMatchesARedactedSpan(t *testing.T) {
	for _, q := range []string{"PLANTEDTOOLCOMMANDSECRET", "ghp_PLANTED", "redacted", "TOOLCOMMAND"} {
		sec := t3Section(t, trPage+"?q="+q)
		if strings.Contains(sec, "the key is") {
			t.Errorf("q=%s matched the run whose only hit is a redacted span:\n%s", q, sec)
		}
		if !strings.Contains(sec, "No entry matches") {
			t.Errorf("q=%s: no no-match line", q)
		}
		if regexp.MustCompile(`\b[0-9]+ (match|matches|hit|hits|result|results)\b`).MatchString(sec) {
			t.Errorf("q=%s: the page shows a count", q)
		}
	}
	// the text around the span is searchable
	if sec := t3Section(t, trPage+"?q=the+key+is"); !strings.Contains(sec, "the key is") {
		t.Errorf("the redacted run is not found by its visible text:\n%s", sec)
	}
}

// A q with markup, an over-long q or a q outside the class is not applied (the gate drops it; the page re-checks) and is never echoed raw.
func TestT3SearchMarkupAndBounds(t *testing.T) {
	for _, q := range []string{"%3Cscript%3E", "a%22b", strings.Repeat("a", 65), "%25", "caf%C3%A9"} {
		code, body, _ := trGet(t, newTrSource(t3Model()), trPage+"?q="+q)
		if code != http.StatusOK {
			t.Fatalf("q=%s = %d", q, code)
		}
		if strings.Contains(body, "<script>") || strings.Contains(body, `a"b`) {
			t.Errorf("q=%s echoed raw", q)
		}
		if !strings.Contains(body, "epsilon talk") {
			t.Errorf("q=%s filtered the page: a refused q must render unfiltered", q)
		}
	}
	// the form carries the gate's bound and class, and says them in words
	sec := t3Section(t, trPage)
	for _, want := range []string{`name="q"`, `maxlength="64"`, `pattern="[A-Za-z0-9 ._:/\-]{1,64}"`, "search accepts letters, digits and . _ : / - up to 64 characters"} {
		if !strings.Contains(sec, want) {
			t.Errorf("the search form lacks %q", want)
		}
	}
}

// The search value is shown back escaped in the form and kept in the filter links.
func TestT3FilterLinksKeepTheSearch(t *testing.T) {
	sec := t3Section(t, trPage+"?view=tools&q=talk")
	if !strings.Contains(sec, `value="talk"`) {
		t.Errorf("the form does not keep q")
	}
	if !strings.Contains(sec, `href="/session/claudecode/`+trSession+`/transcript?q=talk&amp;view=problems"`) {
		t.Errorf("the problems link drops q:\n%s", sec)
	}
	if !strings.Contains(sec, `aria-current="page"`) {
		t.Error("the current filter is not marked")
	}
}

// Filters and search compose with ?run=n and keep the page caps.
func TestT3FiltersKeepTheCaps(t *testing.T) {
	var items []TranscriptItem
	for i := 0; i < trMaxItems+30; i++ {
		items = append(items, seqTool("Read", fmt.Sprintf("/r/hit%03d", i), int64(i+1)))
	}
	m := TranscriptModel{State: TranscriptOK, Runs: []TranscriptRun{trRunOf(1, items...)}}
	for _, q := range []string{"?q=hit", "?view=tools", "?view=tools&q=hit"} {
		_, body, _ := trGet(t, newTrSource(m), trPage+q)
		if n := count(body, `class="tr-tool"`); n != trMaxItems {
			t.Errorf("%s: %d tool rows, want the cap %d", q, n, trMaxItems)
		}
		if !strings.Contains(body, "30 more entries not shown") {
			t.Errorf("%s: no more-note", q)
		}
	}
}

// A tool row with a sequence number links to its input and output on the per-item route; a row without one has no link; the page itself still
// carries neither the input nor the output.
func TestT3ToolRowsLinkToTheItemRoute(t *testing.T) {
	sec := t3Section(t, trPage+"?run=1")
	for _, want := range []string{
		`href="/session/claudecode/` + trSession + `/transcript/output/exec-1:11/input"`,
		`href="/session/claudecode/` + trSession + `/transcript/output/exec-1:11/output"`,
		`href="/session/claudecode/` + trSession + `/transcript/output/exec-1:12/output"`,
	} {
		if !strings.Contains(sec, want) {
			t.Errorf("missing link %s:\n%s", want, sec)
		}
	}
	m := TranscriptModel{State: TranscriptOK, Runs: []TranscriptRun{trRunOf(1, tool("Read", "/r/x.go"))}}
	_, body, _ := trGet(t, newTrSource(m), trPage)
	if strings.Contains(body, "/transcript/output/") {
		t.Error("a row without a sequence number has a link")
	}
	// an execution id that is not a valid item half gets no link
	bad := trRunOf(1, seqTool("Read", "/r/y.go", 3))
	bad.ExecutionID = "exec.with.dots"
	_, body, _ = trGet(t, newTrSource(TranscriptModel{State: TranscriptOK, Runs: []TranscriptRun{bad}}), trPage)
	if strings.Contains(body, "/transcript/output/") {
		t.Error("an invalid item got a link")
	}
}
