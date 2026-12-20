package dashboard

import (
	"strings"
	"testing"
)

// P3 roll-up (#1393), review #1369 P3-3 (a): the search is case-insensitive in both directions; a marker is still no hit.
func TestT3MatchIsCaseInsensitiveBothWays(t *testing.T) {
	for _, c := range []struct {
		q, shown string
		want     bool
	}{
		{"beta", "ALPHA BETA GAMMA", true},
		{"BETA", "alpha beta gamma", true},
		{"BeTa", "alpha bEtA", true},
		{"beta", "alpha gamma", false},
		{"redacted", "token " + redactedText + " end", false},
		{"redacted", "token [REDACTED] end", false},
		{"", "x", true},
	} {
		if got := trMatch(c.q, c.shown); got != c.want {
			t.Errorf("trMatch(%q, %q) = %v, want %v", c.q, c.shown, got, c.want)
		}
	}
}

// Review #1369 P3-3 (b), (c) and P3-4: dropCutRun drops from the LAST whitespace, a text with none is dropped whole, and every whitespace rune counts.
func TestDropCutRunCutsAtTheLastWhitespace(t *testing.T) {
	for in, want := range map[string]string{
		"aa bb cc dd":   "aa bb cc ",
		"aa bb cc ":     "aa bb cc ",
		"aa\nbb\tcc dd": "aa\nbb\tcc ",
		"aa\vbb":        "aa\v",
		"nowhitespace":  "",
		"":              "",
	} {
		if got := dropCutRun(in); got != want {
			t.Errorf("dropCutRun(%q) = %q, want %q", in, got, want)
		}
	}
}

// Review #1369 P3-2: a part over the scan bound with no whitespace at all is dropped whole; the page says why instead of a bare "cut at 4 KiB" over an empty text.
func TestT3PartWithNoBreakSaysItHadNoPlaceToCut(t *testing.T) {
	src := t3Source()
	src.parts["exec_1:30/output"] = TranscriptPart{Tool: "Bash", Text: strings.Repeat("A1b2", trPartScan/4+1000), Recorded: true}
	code, body := t3Get(t, src, t3Base+"exec_1:30/output")
	if code != 200 {
		t.Fatalf("code %d", code)
	}
	if !strings.Contains(body, "no space or line break") {
		t.Errorf("the page does not say why nothing is shown:\n%s", body)
	}
	// a part with breaks keeps the plain note
	src.parts["exec_1:31/output"] = TranscriptPart{Tool: "Bash", Text: strings.Repeat("word ", trPartScan), Recorded: true}
	_, body = t3Get(t, src, t3Base+"exec_1:31/output")
	if !strings.Contains(body, "cut at 4 KiB") || strings.Contains(body, "no space or line break") {
		t.Errorf("a part with breaks got the wrong note")
	}
}
