package console

import (
	"strings"
	"testing"
)

// ADR-037 S3: the as-built note, the contract row and the runbook say what the extension does for a busy session and keep the live claims UNVERIFIED.
func TestADR037AsBuiltS3AndTheContractNameTheWaitAndItsBounds(t *testing.T) {
	adr := readDoc(t, "docs/adr/ADR-037-console-to-vscode-attach.md")
	i := strings.Index(adr, "**As built (task #1131, S3;")
	if i < 0 {
		t.Fatal("ADR-037 lacks the S3 as-built note")
	}
	note := adr[i:]
	if j := strings.Index(note, "\n### "); j >= 0 {
		note = note[:j]
	}
	for _, want := range []string{"never opens the native client", "`interrupt_execution`", "`reply_permission`", "**only** `cirak admin release-guard", "no interrupt is offered for it", "GET only", "once every 5 s and at most 60 times (5 minutes)",
		"Only when the decision becomes \"attach\" does it offer the writer", "the same in-extension confirmation and the same re-check", "never to attach", "`waiting_for_input`", "**does not cover it**", "DESIGN-QUESTION", "Not verified, not built", "closing the window",
		// D71 (task #1154): DQ-B and DQ-C
		"**only \"Open the session detail\"**", "a wait that reaches one of them ends there", "**cancellable progress indicator**", "**Cancel**", "no request is made once it is pressed", "The extension pin changed"} {
		if !strings.Contains(note, want) {
			t.Errorf("the S3 note lacks %q", want)
		}
	}
	if !strings.Contains(note, "Everything live") {
		t.Error("the S3 note does not mark the live behaviour as not verified")
	}
	c := readDoc(t, "docs/CONTRACTS.md")
	k := strings.Index(c, "| ADR-037 S3 (busy sessions: watch-only, a bounded wait, take-over text)")
	if k < 0 {
		t.Fatal("CONTRACTS lacks the S3 row")
	}
	row := c[k:]
	row = row[:strings.Index(row, "\n")]
	for _, want := range []string{"never opens a writer terminal for a busy session", "`waiting_for_input`", "**only** `cirak admin release-guard", "GET reads", "every 5 s, at most 60 times", "Only when the decision becomes attach", "re-check once more", "No dependency of the extension can interrupt, release or answer", "UNVERIFIED",
		"D71", "**only \"Open the session detail\"**", "**cancellable progress indicator**", "**Cancel**"} {
		if !strings.Contains(row, want) {
			t.Errorf("the CONTRACTS row lacks %q", want)
		}
	}
	doc := readDoc(t, "docs/internal/CONSOLE.md")
	if !strings.Contains(doc, "Tell me when it is idle") || !strings.Contains(doc, "How the banner and the wait behave in a live code-server is UNVERIFIED") || !strings.Contains(doc, "**Cancel**") || !strings.Contains(doc, "offers only the detail page") {
		t.Error("CONSOLE.md does not describe the wait and mark it UNVERIFIED")
	}
}
