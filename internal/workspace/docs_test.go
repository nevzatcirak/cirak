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

// ADR-038 W1: the as-built note and the contract section state what is built, what is refused and what is open.
func TestADR038AsBuiltW1AndTheContractNameWhatIsBuiltAndWhatIsOpen(t *testing.T) {
	b, err := os.ReadFile("../../docs/adr/ADR-038-workspace-providers.md")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	i := strings.Index(s, "**As built (W1, task #1142).**")
	if i < 0 {
		t.Fatal("ADR-038 lacks the W1 as-built note")
	}
	note := s[i:]
	if j := strings.Index(note, "\n### "); j >= 0 {
		note = note[:j]
	}
	for _, want := range []string{"no Docker client code", "78 keys", "**refused as not built (W2)**", "`kubernetes` is refused until K1", "`name@sha256:<64 hex>`", "ADR-035 Q8's list", "never reads it", "DESIGN-QUESTIONs", "lower bound of 1", "`delete_after_days` is accepted without"} {
		if !strings.Contains(note, want) {
			t.Errorf("the W1 note lacks %q", want)
		}
	}
	c, err := os.ReadFile("../../docs/CONTRACTS.md")
	if err != nil {
		t.Fatal(err)
	}
	k := strings.Index(string(c), "### ADR-038 W1: workspace templates")
	if k < 0 {
		t.Fatal("CONTRACTS lacks the W1 section")
	}
	sec := string(c)[k:]
	sec = sec[:strings.Index(sec[3:], "\n### ")+3]
	for _, want := range []string{"is refused at startup and by `cirak config check`", "or `/run/docker.sock`, and only with `docker`", "a tag, or a tag next to a digest, is refused", "never a drop", "An invalid file is an error, never an empty state", "An older binary ignores the file", "read by nothing yet", "UNVERIFIED"} {
		if !strings.Contains(sec, want) {
			t.Errorf("the CONTRACTS section lacks %q", want)
		}
	}
}

// Task #1149 (P3 roll-up of #1139 and #1145): the ADR records the contract points the reviews left open, in plain words.
func TestADR038RecordsWhatTheReviewsOfW0AndW1LeftOpen(t *testing.T) {
	b, err := os.ReadFile("../../docs/adr/ADR-038-workspace-providers.md")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	i := strings.Index(s, "**Review roll-up (task #1149).**")
	if i < 0 {
		t.Fatal("ADR-038 lacks the roll-up note")
	}
	note := s[i:]
	if j := strings.Index(note, "\n### "); j >= 0 {
		note = note[:j]
	}
	for _, want := range []string{
		"#1140 P3-3", "an unknown ID", "`Start` and `Stop`", "reads `unknown` from `Status`", "must refuse an unknown ID",
		"#1140 P3-4", "the caller's context", "per-call deadline", "the wiring's",
		"#1140 P3-1", "a reference and nothing else", "no check of its form",
		"#1146 P3-2", "`workspace.state_dir`", "`CIRAK_OVERLAY_DIR`", "both take `overlay.lock`", "W2 refuses or allows",
		"#1146 P3-1", "case-insensitively", "`id` and `ID`", "the last one wins", "`deleted.json`", "`unarchived.json`",
	} {
		if !strings.Contains(note, want) {
			t.Errorf("the roll-up note lacks %q", want)
		}
	}
	c, err := os.ReadFile("../../docs/CONTRACTS.md")
	if err != nil {
		t.Fatal(err)
	}
	k := strings.Index(string(c), "### ADR-038 W1: workspace templates")
	sec := string(c)[k:]
	sec = sec[:strings.Index(sec[3:], "\n### ")+3]
	if !strings.Contains(sec, "reads its keys case-insensitively") {
		t.Error("the CONTRACTS W1 section calls workspaces.json strict without its known limit (review #1146 P3-1)")
	}
}

// ADR-038 A1 RG1: the as-built note states what is validated, what is refused and what is open.
func TestADR038A1AsBuiltRG1NamesWhatIsBuiltAndWhatIsOpen(t *testing.T) {
	b, err := os.ReadFile("../../docs/adr/ADR-038-A1-deployment-and-toolchain.md")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	i := strings.Index(s, "## As built: RG1, registry configuration")
	if i < 0 {
		t.Fatal("ADR-038 A1 lacks the RG1 as-built note")
	}
	note := s[i:]
	for _, want := range []string{"Validation only", "never a gate", "By digest", "never a value", "never opened here", "no insecure switch", "DESIGN-QUESTIONs", "84 keys", "No registry product is named"} {
		if !strings.Contains(note, want) {
			t.Errorf("the RG1 note lacks %q", want)
		}
	}
}
