package workspace

import (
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
	for _, w := range []string{"# ADR-022 Amendment A2: several agents of a project share a workspace", "D128", "D129", "**PROPOSED**", "no product code before its review",
		"/work/<agent>/", "layout **2**", "layout **1**", "neither a worktree nor a shared object store", "RENAME_NOREPLACE", "`cirak/<agent>`", "changes A1 section 2.4",
		"**two\nprofiles are never in one workspace**", "one trust domain", "`max_runs`", "`workspace_runs_full`", "sha256(\"cirak-workspace-v2\\0\" + bridge_id", "**for `main` it stays the v1 id**", "`Binding.Workspace`",
		"`create_session{project, workspace, agent}`", "`projects.max_workspaces_per_project`", "over-counts", "`POST /containers/{name}/update`", "closed body", "`MemorySwap` is always set equal to `Memory`",
		"**Lowering** memory is applied only to a **stopped** container", "`Record.Limits`", "`pinnedWorkBody`", "`Delegate=cpu", "**UNVERIFIED**", "a cap, not a reservation", "`workspace.host_memory_mib`",
		"`workspace_host_full`", "`workspace.host_disk_gib`", "`State.OOMKilled`", "`workspace_out_of_memory`", "operator role only", "never through Chat or MCP",
		"SHARE-WS-DQ-1", "SHARE-WS-DQ-2", "SHARE-WS-DQ-3", "SHARE-WS-DQ-4", "SHARE-WS-DQ-5", "SHARE-WS-DQ-6", "It builds nothing"} {
		if !strings.Contains(s, w) {
			t.Errorf("the record does not say %q", w)
		}
	}
	// the slices: the project's limits come first (D129: useful before sharing), sharing last
	i, j, k := strings.Index(s, "1. **The project's limits and the change in place"), strings.Index(s, "2. **Named workspaces"), strings.Index(s, "3. **Agents in one workspace")
	if i < 0 || j < i || k < j {
		t.Error("the slices are not limits, then names, then agents")
	}
}
