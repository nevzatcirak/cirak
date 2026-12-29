package console

import (
	"strings"
	"testing"
)

// Task #1185 (rc.8 live finding): the extension never activated because nothing delivers the link's query to it. The as-built note of ADR-037 records what the
// code-server 4.146.0 and VS Code 1.146.0 sources show, the two DESIGN-QUESTIONs (the delivery mechanism, a loopback consoleUrl on a host whose dashboard is a
// Unix socket) with their options, and `--print-settings`; the runbook and CONSOLE.md tell the operator the same.

func TestADR037AsBuiltDeliveryNoteRecordsTheSpikeAndTheTwoDesignQuestions(t *testing.T) {
	adr := readDoc(t, "docs/adr/ADR-037-console-to-vscode-attach.md")
	i := strings.Index(adr, "**As built (task #1185, the link's delivery).**")
	if i < 0 {
		t.Fatal("ADR-037 lacks the task #1185 as-built note")
	}
	note := adr[i:]
	if j := strings.Index(note, "\n### "); j >= 0 {
		note = note[:j]
	}
	for _, want := range []string{
		"code-server 4.146.0", "VS Code 1.146.0", "`/callback`", "`vscode-reqid`", "only a request id the workbench issued itself", "`payload`", "`openFile`", "`folder`, `workspace` and `ew`",
		"no documented way", "DESIGN-QUESTION 1", "DESIGN-QUESTION 2", "dashboard.socket", "dashboard.addr", "never both",
		"`cirak console install-extension --print-settings`", "never a secret", "UNVERIFIED",
	} {
		if !strings.Contains(note, want) {
			t.Errorf("the #1185 note lacks %q", want)
		}
	}
	// review #1189 F5 (task #1194): the options themselves are pinned by what they say, not by their letters (a text with "(a)" in it satisfied the old check)
	for _, want := range []string{
		"**`payload` `openFile` with a URI of the extension's own scheme**", "**A one-shot pending-attach file written by the console**", "**The folder only**", "**The command only**",
		"a new `cirakAttach.consoleSocket`", "let the dashboard serve a loopback address beside its socket", "let the extension authenticate to the gate",
		"DESIGN-QUESTION 3", "DESIGN-QUESTION 4", "`BrowserURLOpener`", "`urlProtocol`", "`http://127.0.0.1:99999`", "`$CREDENTIALS_DIRECTORY`", "Neither is changed here",
	} {
		if !strings.Contains(note, want) {
			t.Errorf("the #1185 note lacks %q", want)
		}
	}
	for _, opt := range []string{"(a)", "(b)", "(c)", "(d)"} {
		if !strings.Contains(note, opt) {
			t.Errorf("the #1185 note lacks option %s", opt)
		}
	}
	for _, doc := range []string{"docs/evidence/RC8_RUNBOOK.md", "docs/internal/CONSOLE.md"} {
		s := readDoc(t, doc)
		for _, want := range []string{"--print-settings", "task #1185"} {
			if !strings.Contains(s, want) {
				t.Errorf("%s lacks %q", doc, want)
			}
		}
	}
}
