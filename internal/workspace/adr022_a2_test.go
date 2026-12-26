package workspace

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

// SHARE-WS (task #1932, D128, D129): the record names the decisions, the choices it makes, the slices and its open questions, and claims nothing it does not build.
func TestADR022A2SaysWhatItDecidesSlicesAndLeavesOpen(t *testing.T) {
	b, err := os.ReadFile("../../docs/adr/ADR-022-A2-several-agents-of-a-project.md")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, w := range []string{"# ADR-022 Amendment A2: several agents of a project share a workspace", "D128", "D129", "**PROPOSED**", "**ACCEPTED** by D139", "no product code before its review",
		"/work/<agent>/", "layout **2**", "layout **1**", "neither a worktree nor a shared object store", "RENAME_NOREPLACE", "`cirak/<agent>`", "changes A1 section 2.4",
		"**two\nprofiles are never in one workspace**", "one trust domain", "`max_runs`", "`workspace_runs_full`", "sha256(\"cirak-workspace-v2\\0\" + bridge_id", "**for `main` it stays the v1 id**", "`Binding.Workspace`",
		"`create_session{project, workspace, agent}`", "`projects.max_workspaces_per_project`", "over-counts", "`POST /containers/{name}/update`", "closed body",
		"**Lowering** memory is applied only to a **stopped** container", "`Record.Limits`", "`pinnedWorkBody`", "`Delegate=cpu", "**UNVERIFIED**", "a cap, not a reservation", "`workspace.host_memory_mib`",
		"`workspace_host_full`", "`workspace.host_disk_gib`", "`State.OOMKilled`", "`workspace_out_of_memory`", "operator role only", "never through Chat or MCP",
		"SHARE-WS-DQ-1", "SHARE-WS-DQ-2", "SHARE-WS-DQ-3", "SHARE-WS-DQ-4", "SHARE-WS-DQ-5", "SHARE-WS-DQ-6", "When proposed it built nothing", "## 10. Decided (D139) and as built", "`MemorySwap = Memory`", "`POST /projects/{name}/limits`", "`max_memory_mib`"} {
		if !strings.Contains(s, w) {
			t.Errorf("the record does not say %q", w)
		}
	}
	// FIX-1950 (task #1988): the five P2 of review #1964 are answered in the record, and the numbers it proposes are pinned, not only its words (P3-5)
	for _, w := range []string{
		// P2-1: no false claim about the create body; swap is a question
		"sets `Memory`, `NanoCpus` and `PidsLimit` and **no `MemorySwap`**", "SHARE-WS-DQ-8",
		// P2-2: the host sum on every raise
		"**The sum is checked on every path that raises it", "**raise of a running workspace**", "**project-wide setting**", "SHARE-WS-DQ-9",
		// P2-3: the change of the flag, never the Bridge's own kill, the workspace and not "your run"
		"the **change** of `State.OOMKilled` from false", "**inside the run's own window**", "**the Bridge did not send that kill itself**", "never \"your run\"",
		// P2-4: the agent copy's steps
		"**Free space first.**", "`projects.VerifyClone`", "`.git/logs` removed", "**`GrantTree` in the stage, before the rename.**", "**keeps its own access list**", "the analogue of `seed_started`",
		// P2-5: several names on one root
		"**3.1a Several workspaces on one root", "`have.Binding.Workspace == name`", "`WorkspaceOf(dir)`", "**The lock** stays one per root", "SHARE-WS-DQ-10",
		// P3s
		"**git 2.46**", "`git symbolic-ref HEAD refs/heads/cirak/<agent>`", "`workspace_agent_branch`", "SHARE-WS-DQ-11", "by a time limit of its own", "`EXDEV`",
		"**counts against the workspace's quota**", "SHARE-WS-DQ-7", "**The daemon's API range (P3-7).**", "**At acceptance** A1 section 2.4", "nothing above decides them",
		// the numbers (P3-5)
		"three quarters of the host's memory", "per agent 1.5 GiB for Go, Node and Python, 3 GiB for a Maven or Gradle build", "512 per agent", "`max(10 GiB, 2 x disk_gib)`",
	} {
		if !strings.Contains(s, w) {
			t.Errorf("the record does not say %q", w)
		}
	}
	if n := strings.Count(s, "(default 4, at most 16)"); n != 2 { // max_runs and max_workspaces_per_project
		t.Errorf("the record gives \"(default 4, at most 16)\" %d times, want 2 (max_runs, max_workspaces_per_project)", n)
	}
	// every question is an entry of section 8, not only a word elsewhere (DQ-1..6 of the record, DQ-7..11 of review #1964 and FIX-1950)
	if q := strings.Index(s, "## 8. Design questions"); q < 0 {
		t.Error("the record has no section 8 of design questions")
	} else {
		for n := 1; n <= 11; n++ {
			if !strings.Contains(s[q:], fmt.Sprintf("\n- **SHARE-WS-DQ-%d", n)) {
				t.Errorf("SHARE-WS-DQ-%d is not an entry of section 8", n)
			}
		}
	}
	if strings.Contains(s, "as the create body's intent") {
		t.Error("the record again says the create body sets no swap above the limit: BuildBody sets no MemorySwap (review #1964 P2-1)")
	}
	// the slices: the project's limits come first (D129: useful before sharing), sharing last
	i, j, k := strings.Index(s, "1. **The project's limits and the change in place"), strings.Index(s, "2. **Named workspaces"), strings.Index(s, "3. **Agents in one workspace")
	if i < 0 || j < i || k < j {
		t.Error("the slices are not limits, then names, then agents")
	}
}

// FIX-2022-2 (task #2039): the record says what a rollback after LIMITS-1 looks like and how to go back, the swap value of a host without swap accounting, and the floors.
func TestADR022A2SaysTheRollbackTheSwapOfAHostWithoutSwapAccountingAndTheFloors(t *testing.T) {
	b, err := os.ReadFile("../../docs/adr/ADR-022-A2-several-agents-of-a-project.md")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, w := range []string{"Going back to a binary older than rc.23", "`DisallowUnknownFields`", "**What the person sees:**", "**How to go back:**", "workspaces.json.rc22", "projects.json.rc22", "**no version bump**",
		"`SwapLimit`", "`GET /info`", "`MemorySwap = -1`", "`-1` where it is not", "`below_floor`", "512 MiB of memory and 64 processes", "bounded at **16**"} {
		if !strings.Contains(s, w) {
			t.Errorf("the record does not say %q", w)
		}
	}
	q, err := os.ReadFile("../../docs/QUICKSTART.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{"Going back from rc.23 to an older release", "workspaces.json.rc22", "projects.json.rc22", "no workspace\ncan be listed, started or stopped"} {
		if !strings.Contains(string(q), w) {
			t.Errorf("QUICKSTART does not say %q", w)
		}
	}
}

// LIMITS-2 (task #2046): the record says what is built (the call and its closed body, the rules, who triggers it, the use on the page, the CPU line) and what is not (the out-of-memory sentence).
func TestADR022A2SaysWhatLimits2Built(t *testing.T) {
	b, err := os.ReadFile("../../docs/adr/ADR-022-A2-several-agents-of-a-project.md")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, w := range []string{"LIMITS-2 (task #2046)", "`POST /containers/cirak-ws-{id}/update`", "`updateBodyOK`", "stats?stream=false&one-shot=true", "**raises at once**", "**only to a container that is not running**",
		"**before** the call", "**only after** the daemon answered", "`applied: {now, waiting, failed}`", "In use now", "`CpuCfsQuota`", "the daemon cannot limit CPU", "not enforced on this host", "**Not in this PR: the out-of-memory sentence (5.5)**"} {
		if !strings.Contains(s, w) {
			t.Errorf("the record does not say %q", w)
		}
	}
}
