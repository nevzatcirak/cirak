package wslife

import (
	"os"
	"strings"
	"testing"
)

// The ADR and CONTRACTS say what W5 built, what it did not, and the questions it leaves open.
func TestADR038AsBuiltW5AndTheContractNameWhatIsBuiltAndWhatIsOpen(t *testing.T) {
	a, err := os.ReadFile("../../../docs/adr/ADR-038-workspace-providers.md")
	if err != nil {
		t.Fatal(err)
	}
	s := string(a)
	i := strings.Index(s, "**As built (W5, task #1175).**")
	if i < 0 {
		t.Fatal("ADR-038 lacks the W5 as-built note")
	}
	note := s[i:]
	if j := strings.Index(note, "\n## "); j >= 0 {
		note = note[:j]
	}
	for _, want := range []string{"`internal/workspace/wslife`", "fakes only", "wired in the Bridge by WIRE-1f", "`idle_stop_minutes`", "an `unknown` execution", "a held guard", "attached human", "`Provider.Attached`",
		"unreliable", "`workspace_start_per_hour`", "60 s", "no prompt is sent", "`workspace_dormant`", "`manifest.json`", "`not_kept`", "SHA-256", "receipt", "`artifact_max_bytes`", "never deletes", "stashes",
		"`workspace_transition`", "one intent line", "fail closed", "compute is not removed", "UNVERIFIED", "DESIGN-QUESTIONs", "`.partial`",
		// review #1179 (task #1181)
		"`health_failed_compute_up`", "`became_busy`", "one pending export", "must go through `Manager.Prompt`", "own-exec set is per `Provider`", "more than 64", "only a refused start writes a `refused` line", "owned by the Bridge", "never reused after a start", "`health_failed_busy`",
		// review #1184 (task #1194)
		"behind the manager's back", "DESIGN-QUESTION 13", "DESIGN-QUESTION 14", "outside an allowlist", "memory-only"} {
		if !strings.Contains(note, want) {
			t.Errorf("the W5 note lacks %q", want)
		}
	}
	c, err := os.ReadFile("../../../docs/CONTRACTS.md")
	if err != nil {
		t.Fatal(err)
	}
	k := strings.Index(string(c), "### ADR-038 W5: the workspace lifecycle")
	if k < 0 {
		t.Fatal("CONTRACTS lacks the W5 section")
	}
	sec := string(c)[k:]
	if e := strings.Index(sec[3:], "\n### "); e >= 0 {
		sec = sec[:e+3]
	}
	for _, want := range []string{"fakes only", "idle stop", "an `unknown` execution", "attached human", "autostart", "`workspace_dormant`", "`manifest.json`", "`not_kept`", "never deletes", "`workspace_transition`", "UNVERIFIED", "must go through `Manager.Prompt`", "one pending export", "never reused after a start", "`health_failed_busy`", "behind the manager's back", "DESIGN-QUESTION 13"} {
		if !strings.Contains(sec, want) {
			t.Errorf("the CONTRACTS W5 section lacks %q", want)
		}
	}
}
