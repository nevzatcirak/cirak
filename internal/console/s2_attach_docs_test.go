package console

import (
	"strings"
	"testing"
)

// ADR-037 S2: the as-built note, the contract row and the runbook say what the code does and keep the live claims UNVERIFIED.

func TestADR037AsBuiltS2AndTheContractName_TheSingleWriterWordAndTheLimits(t *testing.T) {
	adr := readDoc(t, "docs/adr/ADR-037-console-to-vscode-attach.md")
	i := strings.Index(adr, "**As built (task #1121, S2).**")
	if i < 0 {
		t.Fatal("ADR-037 lacks the S2 as-built note")
	}
	note := adr[i:]
	if j := strings.Index(note, "\n### "); j >= 0 {
		note = note[:j]
	}
	for _, want := range []string{"harness=claudecode&session=claudecode%3A<uuid>", "human_holder", "`none`", "`found`", "`unknown`", "dashboard.ClaudeHolderSource", "not a `Source` method", "fail closed",
		"`claude --resume <uuid>`", "CLAUDE_CONFIG_DIR", "never from the link", "Not verified", "Which worker's `CLAUDE_CONFIG_DIR`", "untrusted workspaces unsupported"} {
		if !strings.Contains(note, want) {
			t.Errorf("the S2 note lacks %q", want)
		}
	}
	c := readDoc(t, "docs/CONTRACTS.md")
	k := strings.Index(c, "| ADR-037 S2 (the Claude Code session link and the single-writer word)")
	if k < 0 {
		t.Fatal("CONTRACTS lacks the S2 row")
	}
	row := c[k:]
	row = row[:strings.Index(row, "\n")]
	for _, want := range []string{"harness=claudecode&session=claudecode%3A<uuid>", "human_holder", "any other word reads `unknown`", "omitted for an OpenCode session", "the two-user mode answers `unknown`", "human_holder_pids", "unknown (scan did not finish)", "matches by session id",
		"never ends a process", "UNVERIFIED"} {
		if !strings.Contains(row, want) {
			t.Errorf("the CONTRACTS row lacks %q", want)
		}
	}
	doc := readDoc(t, "docs/internal/CONSOLE.md")
	if !strings.Contains(doc, "cirakAttach.claudeBinary") || !strings.Contains(doc, "Whether it works in a live code-server is UNVERIFIED") {
		t.Error("CONSOLE.md does not document the Claude attach settings and mark the live behaviour UNVERIFIED")
	}
}

// D74 (task #1218): ADR-035 records the single_user session-id scan, its limits and its mutants; CONSOLE.md tells the operator what the page shows.
func TestD74SingleUserScanIsDocumented(t *testing.T) {
	adr := readDoc(t, "docs/adr/ADR-035-claude-worker-profile.md")
	i := strings.Index(adr, "### S3a: the scan in `single_user` mode (D74)")
	if i < 0 {
		t.Fatal("ADR-035 lacks the S3a (D74) section")
	}
	sec := adr[i:]
	if j := strings.Index(sec[1:], "\n### "); j >= 0 {
		sec = sec[:j+1]
	}
	for _, want := range []string{"**As built (task #1218).**", "claudecode.SessionScan", "one whole element", "never read past its owner", "`unknown`", "never kills, signals or writes",
		"**Residual.**", "`/resume` picker", "UNVERIFIED", "the uid filter dropped", "loosened to a prefix", "`unknown` mapped to a writer attach"} {
		if !strings.Contains(sec, want) {
			t.Errorf("the S3a section lacks %q", want)
		}
	}
	doc := readDoc(t, "docs/internal/CONSOLE.md")
	for _, want := range []string{"D74", "single writer: no other claude holds it", "unknown (scan did not finish)", "`/resume` picker"} {
		if !strings.Contains(doc, want) {
			t.Errorf("CONSOLE.md lacks %q", want)
		}
	}
}
