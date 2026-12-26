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
	// D130 (review #1963 P2-1): the sentences that answer the maintainer's questions, each pinned, so that an edit to the opposite fails.
	for _, w := range []string{
		"| **The Docker socket in a workspace** |", "ends the isolation of ADR-038 section 9 for every workspace at once. **Refused.** |",
		"the **switch per module**", "a module is **one** of: `ready` (the service's own container) or `agent` (a workspace's port)",
		"`order` is the order in which modules are made ready and checked", "it **checks health** in that order and says the first one that is not healthy",
		"- **two change sets at once:** section 4.3.", "**one stack running at a time on the host by default** (`stack.max_running: 1`), a second only if the sum of both fits", "is refused with `stack_taken`",
		"two change sets\nof the **same** stack definition are two stacks (two ids)",
		"(asked **through the exec relay as the workspace's own user**, `git rev-parse HEAD`; the Bridge never runs git on a `work/` directory on the host",
		"| `ports` | **container ports only** become the service's declared ports; a **host** port is refused |",
		// STACK-DQ-ISO (review #1963 P2-2)
		"### 3.1 What this changes in earlier records", "**This section changes ADR-038 and A5; it is not decided.**", "`connectModsBodyOK`", "`POST /networks/cirak-sk-<sid>-mods/connect`", "**no `EndpointConfig`, no `Aliases`, no `IPAMConfig`**",
		"**Option A: the workspaces join `mods`**", "**Option B: the forwarder joins the workspace's own network**", "**Recommendation (STACK-DQ-ISO, section 10): Option B**", "so no workspace is ever\nconnected to the stack network `cirak-sk-<id>` itself",
		"a workspace reaches another workspace of the change set (**STACK-DQ-ISO**, section 3.1)", "- **STACK-DQ-ISO (for the maintainer, it changes an earlier record",
		// P3 of review #1963
		"only the definition, in the repository or the operator's templates directory, ever asks: never a prompt, a Chat tool or a console field", "the prefix `stk--` is reserved", "one table of hosts",
		"the audit line and the run record never print a create body**", "ADR-038 **section 6, \"Create\"**", "are marked **†** in the table", "| `depends_on` † |"} {
		if !strings.Contains(s, w) {
			t.Errorf("the record does not say %q", w)
		}
	}
	if n := strings.Count(s, "STACK-DQ-ISO"); n < 4 {
		t.Errorf("STACK-DQ-ISO is named %d times, want it in section 3.1, the summary, the threats and the questions", n)
	}
	if n := strings.Count(s, "†"); n < 8 {
		t.Errorf("%d marks of a decision resting on memory, want the acceptance rows marked", n)
	}
	if n := strings.Count(s, "**Refused.**"); n < 2 {
		t.Errorf("the refusals of the socket and of nested rootless are said %d times", n)
	}
	if n := strings.Count(s, "trusted repositories and prompts only"); n < 2 {
		t.Errorf("the trusted-only rule is stated %d times, want it in the modules section and the threats", n)
	}
	for _, bad := range []string{"mounts the Docker socket into the workspace", "a start pulls", "one switch for all modules", "a host port is accepted", "one change set at a time", "the Bridge runs git on a `work/` directory", "the Docker socket in a workspace is allowed", "workspaces may reach each other", "joined to `cirak-sk-<id>` itself, on the same trust basis"} {
		if strings.Contains(s, bad) {
			t.Errorf("the record says %q", bad)
		}
	}
	if !strings.HasSuffix(s, "\n") || strings.HasSuffix(s, "\n\n") {
		t.Error("the record must end with exactly one newline")
	}
}
