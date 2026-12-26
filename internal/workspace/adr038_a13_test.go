package workspace

import (
	"os"
	"strings"
	"testing"
)

// STACK (task #1935, D130): the record says what the Bridge runs and what it refuses, marks what was not verified, and keeps its questions for the maintainer and the planner.
func TestADR038A13SaysWhoRunsTheStackWhatIsRefusedAndWhatIsUnverified(t *testing.T) {
	b, err := os.ReadFile("../../docs/adr/ADR-038-A13-a-stack-of-services-beside-the-workspaces.md")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, w := range []string{"# ADR-038 Amendment A13: a stack of services tried as a whole", "D130", "**The Bridge runs it**", "no agent holds a daemon", "The Docker socket in a workspace",
		"cirak stack check", "Accept a **closed list**", "before a single container is made", "`container_name`", "`docker.sock`", "a forwarder per replaced service", "change set", "run record",
		"**A start never pulls**", "**never pulls** an image", "a wrong architecture", "UNVERIFIED", "trusted repositories and prompts only", "stack_taken", "DQ-S1", "DQ-S2", "DQ-S3", "DQ-S4", "DQ-S5", "**DQ-S6 (for the planner, a rule of an earlier record)", "DQ-S7 (for the planner)",
		"S1", "Helper services beside one workspace"} {
		if !strings.Contains(s, w) {
			t.Errorf("the record does not say %q", w)
		}
	}
	if n := strings.Count(s, "trusted repositories and prompts only"); n < 2 {
		t.Errorf("the trusted-only rule is stated %d times, want it in the modules section and the threats", n)
	}
	for _, bad := range []string{"mounts the Docker socket into the workspace", "a start pulls"} {
		if strings.Contains(s, bad) {
			t.Errorf("the record says %q", bad)
		}
	}
	if !strings.HasSuffix(s, "\n") || strings.HasSuffix(s, "\n\n") {
		t.Error("the record must end with exactly one newline")
	}
}
