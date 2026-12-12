package mcp

import (
	"os"
	"strings"
	"testing"
)

// D70: the contract and the ADR amendment say what the code does and the limits it has.
func TestTheContractAndTheAmendmentDescribeTheNativeTranscriptRead(t *testing.T) {
	b, err := os.ReadFile("../../docs/CONTRACTS.md")
	if err != nil {
		t.Fatal(err)
	}
	c := string(b)
	i := strings.Index(c, "### D70: the native transcript of a Claude session")
	if i < 0 {
		t.Fatal("CONTRACTS lacks the D70 section")
	}
	sec := c[i:]
	if j := strings.Index(sec[10:], "\n### "); j >= 0 {
		sec = sec[:j+10]
	}
	for _, want := range []string{"admitted chain is re-checked", "`O_NOFOLLOW|O_NONBLOCK`", "on the descriptor", "256 KiB", "64 KiB", "400 records", "redacted", "8 KiB", "`source: \"native_transcript\"`", "`history_complete: false`",
		"the Bridge's own record of the session is **empty**", "`waiting_for_input`", "`AskUserQuestion`", "**not** `waiting_for_permission`", "`waiting_input: {question, asked_at, age_seconds, source: \"native_transcript\"}`",
		"never an age", "Cirak never answers", "A permission prompt that is not a question is **not detected**", "3 s", "explicit-list session never does"} {
		if !strings.Contains(sec, want) {
			t.Errorf("the D70 section lacks %q", want)
		}
	}
	if !strings.Contains(c, "`state` is `idle|running|waiting_for_permission|waiting_for_input|") {
		t.Error("the list_catalog state filter does not name the new word")
	}
	a, err := os.ReadFile("../../docs/adr/ADR-021-A1-single-user-claude.md")
	if err != nil {
		t.Fatal(err)
	}
	adr := string(a)
	k := strings.Index(adr, "**Amended by D70 (task #1124;")
	if k < 0 {
		t.Fatal("ADR-021 A1 lacks the D70 amendment")
	}
	am := adr[k:]
	am = am[:strings.Index(am, "\n7. **Working directory.**")]
	for _, want := range []string{"never opened by the discovery", "TAIL of ONE already admitted transcript", "`claudecode.ReadTail`", "re-checked first", "`O_NOFOLLOW|O_NONBLOCK`", "on the descriptor", "256 KiB", "64 KiB", "400 records", "redacted", "never its input",
		"nothing in it is executed, interpreted or logged", "its own, which proves it opens exactly the admitted file once", "explicit-list session) is not read this way"} {
		if !strings.Contains(am, want) {
			t.Errorf("the ADR amendment lacks %q", want)
		}
	}
}

// Review #1127 (P3-1, P3-2, P3-4, P3-5): the contract says what is NOT known, which bound is real, what it costs and which residuals remain.
func TestTheNativeTranscriptDocsStateTheUnverifiedShapeTheRealBoundTheCostAndTheResiduals(t *testing.T) {
	b, err := os.ReadFile("../../docs/CONTRACTS.md")
	if err != nil {
		t.Fatal(err)
	}
	c := string(b)
	i := strings.Index(c, "### D70: the native transcript of a Claude session")
	if i < 0 {
		t.Fatal("CONTRACTS lacks the D70 section")
	}
	sec := c[i:]
	if j := strings.Index(sec[10:], "\n### "); j >= 0 {
		sec = sec[:j+10]
	}
	a, err := os.ReadFile("../../docs/adr/ADR-021-A1-single-user-claude.md")
	if err != nil {
		t.Fatal(err)
	}
	adr := string(a)
	k := strings.Index(adr, "**Amended by D70 (task #1124;")
	if k < 0 {
		t.Fatal("ADR-021 A1 lacks the D70 amendment")
	}
	am := adr[k:]
	am = am[:strings.Index(am, "\n7. **Working directory.**")]
	both := map[string]string{"CONTRACTS": sec, "the ADR amendment": am}
	for name, text := range both {
		// P3-1: the line shape is from fixtures and UNVERIFIED against a live transcript; a different shape fails silently
		for _, want := range []string{"UNVERIFIED", "`isSidechain`", "`tool_result`", "`questions[]`", "fixtures", "live Claude Code transcript", "fails silently", "counted as skipped"} {
			if !strings.Contains(text, want) {
				t.Errorf("%s lacks %q (the line shape is not verified live and a different shape must be said to fail silently)", name, want)
			}
		}
		// P3-5: the two same-UID residuals
		for _, want := range []string{"Residuals", "intermediate component", "between the chain re-check and the open", "fake `AskUserQuestion` line", "read-only \"Waiting for input\" card"} {
			if !strings.Contains(text, want) {
				t.Errorf("%s lacks the residual %q", name, want)
			}
		}
	}
	// Review #1130 N1 and D71 DQ-A: an unreadable line after the question withholds waiting_for_input (fail closed); the docs say so, name the false positive
	// that remains, and never claim "no wrong answer" nor the old "an answered question reads waiting_for_input" for a skipped line
	for name, text := range both {
		for _, want := range []string{"D71", "fails closed", "`Tail.WaitingWithheld`", "the false positive that remains", "subagent's line", "`thinking`"} {
			if !strings.Contains(strings.ToLower(text), strings.ToLower(want)) {
				t.Errorf("%s lacks %q (D71: an unreadable line after the question withholds the waiting state)", name, want)
			}
		}
		if strings.Contains(text, "an answered question reads `waiting_for_input`") {
			t.Errorf("%s still says a skipped answer line makes an answered question read waiting_for_input (D71 withholds it)", name)
		}
		for _, bad := range []string{"never produces a wrong answer", "never with a wrong answer"} {
			if strings.Contains(text, bad) {
				t.Errorf("%s still claims %q", name, bad)
			}
		}
	}
	// P3-2: the bound that is real
	if strings.Contains(sec, "a read is bounded to 3 s") || strings.Contains(sec, "bounded to 3 s and one open") {
		t.Error("CONTRACTS still claims a 3 s bound the reader cannot enforce")
	}
	for _, want := range []string{"one open and at most 256 KiB", "context", "between 32 KiB chunks", "cannot interrupt a read the kernel has blocked"} {
		if !strings.Contains(sec, want) {
			t.Errorf("CONTRACTS lacks the real bound %q", want)
		}
	}
	// P3-4: the cost of a long list
	for _, want := range []string{"128 transcripts", "every list call reads them again", "at most 256 KiB each"} {
		if !strings.Contains(sec, want) {
			t.Errorf("CONTRACTS lacks the cost sentence %q", want)
		}
	}
	// the question and control-character limits the code now pins
	for _, want := range []string{"at most 4 questions", "C1"} {
		if !strings.Contains(sec, want) {
			t.Errorf("CONTRACTS lacks %q", want)
		}
	}
}
