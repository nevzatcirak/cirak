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
