package dashboard

import (
	"fmt"
	"strings"
	"testing"
)

// Review #1357 (task #1362) P2-1: text the Bridge stored already redacted carries the ADAPTER marker "[REDACTED]"; the search must not hit it either.
func TestT3SearchNeverMatchesTheStoredAdapterMarker(t *testing.T) {
	m := TranscriptModel{State: TranscriptOK, Runs: []TranscriptRun{
		trRunOf(1, prose("the token was [REDACTED] in the log")),
		trRunOf(2, prose("plain words only")),
	}}
	for _, q := range []string{"redacted", "REDACTED", "red", "acted", "dact"} {
		_, body, _ := trGet(t, newTrSource(m), trPage+"?q="+q)
		if strings.Contains(body, "the token was") {
			t.Errorf("q=%s hit the run whose only match is the stored [REDACTED] marker", q)
		}
	}
	if _, body, _ := trGet(t, newTrSource(m), trPage+"?q=the+token+was"); !strings.Contains(body, "the token was") {
		t.Error("the visible text around the stored marker is not searchable")
	}
}

// Review #1357 P2-2 (C's probe): a redaction that collapses a long match before the 64 KiB scan cut must not pull a straddling secret's prefix into the
// shown 4 KiB. A collapsing block of 65536-N bytes, then a planted ghp_ token with N bytes of it before the cut, for N from 4 to 24.
func TestT3ScanCutNeverServesASecretPrefix(t *testing.T) {
	token := "ghp_" + strings.Repeat("Q", 36)
	for _, sep := range []string{"", " ", "\n"} {
		for n := 4; n <= 24; n++ {
			head := "-----BEGIN PRIVATE KEY-----\n"
			tail := "\n-----END PRIVATE KEY-----" + sep
			fill := trPartScan - n - len(head) - len(tail)
			text := head + strings.Repeat("A", fill) + tail + token + " after"
			if i := strings.Index(text, token); i != trPartScan-n {
				t.Fatalf("probe setup: token at %d, want %d", i, trPartScan-n)
			}
			src := t3Source()
			src.parts["exec_1:20/output"] = TranscriptPart{Tool: "Bash", Text: text, Recorded: true}
			_, body := t3Get(t, src, t3Base+"exec_1:20/output")
			if strings.Contains(body, "ghp_") {
				t.Errorf("sep %q, N=%d: a ghp_ prefix was served", sep, n)
			}
		}
	}
	// the same with many collapsing e-mail addresses before the cut
	var b strings.Builder
	for b.Len() < trPartScan-200 {
		fmt.Fprintf(&b, "someone%06d@example.org ", b.Len())
	}
	pre := b.String()
	n := 10
	text := pre + strings.Repeat("z", trPartScan-n-len(pre)-1) + " " + token
	src := t3Source()
	src.parts["exec_1:21/output"] = TranscriptPart{Tool: "Bash", Text: text, Recorded: true}
	if _, body := t3Get(t, src, t3Base+"exec_1:21/output"); strings.Contains(body, "ghp_") {
		t.Error("e-mail collapse: a ghp_ prefix was served")
	}
}

// The rules run over more than the shown 4 KiB: text after a long masked block (here a 6 KiB private key) is shown, so the scan is not the cap.
func TestT3RulesScanPastTheShownCap(t *testing.T) {
	src := t3Source()
	block := "-----BEGIN PRIVATE KEY-----\n" + strings.Repeat("B", 6<<10) + "\n-----END PRIVATE KEY-----\n"
	src.parts["exec_1:22/output"] = TranscriptPart{Tool: "Bash", Text: block + "VISIBLE AFTER THE KEY", Recorded: true}
	_, body := t3Get(t, src, t3Base+"exec_1:22/output")
	if !strings.Contains(body, "VISIBLE AFTER THE KEY") || strings.Contains(body, "BBBB") {
		t.Errorf("the text after the masked block is missing, or the block shows:\n%s", body[strings.Index(body, `id="tr-part-text"`):])
	}
}
