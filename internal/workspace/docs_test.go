package workspace

import (
	"os"
	"strings"
	"testing"
)

// The ADR records what W0 built, what it did not, and the questions it leaves open.
func TestADR038AsBuiltW0NamesWhatIsBuiltAndWhatIsOpen(t *testing.T) {
	b, err := os.ReadFile("../../docs/adr/ADR-038-workspace-providers.md")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	i := strings.Index(s, "**As built (W0, task #1138).**")
	if i < 0 {
		t.Fatal("ADR-038 lacks the W0 as-built note")
	}
	note := s[i:]
	if j := strings.Index(note, "\n### "); j >= 0 {
		note = note[:j]
	}
	for _, want := range []string{"Not wired", "No configuration key is added", "`workspace.provider` arrives with W1", "`FORBIDDEN provider_not_built`", "**no check means refuse**", "`FORBIDDEN spec_conflict`",
		"**`Delete` always\n  refuses: `FORBIDDEN host_workspace`**", "Exported: false", "credential **reference**", "runner.ExecSpawner", "DESIGN-QUESTIONs", "exports nothing", "in memory"} {
		if !strings.Contains(note, want) {
			t.Errorf("the W0 note lacks %q", want)
		}
	}
}
