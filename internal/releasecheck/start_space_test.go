package releasecheck

import (
	"strings"
	"testing"
)

// START-SPACE (task #2505): ADR-038 7.6 says in words that a Start needs less free space than a Create, and why; CONTRACTS names the key, the numbers the console tells and the Health row.
func TestTheRecordsSayAStartNeedsLessFreeSpaceThanACreateAndWhy(t *testing.T) {
	norm := func(p string) string { return strings.Join(strings.Fields(read(t, p)), " ") }
	adr := norm("docs/adr/ADR-038-workspace-providers.md")
	for _, want := range []string{"`Create` refuses when the file system holding `state_dir` has less than `max(10 GiB, 2 × disk_gib)` free", "A `Start` of a workspace that already exists needs only `workspace.start_min_free_gib`",
		"2 GiB unless the operator set another", "starting what already exists writes little", "a `Create` copies a repository"} {
		if !strings.Contains(adr, want) {
			t.Errorf("ADR-038 does not say %q", want)
		}
	}
	c := norm("docs/CONTRACTS.md")
	for _, want := range []string{"`workspace.start_min_free_gib` (`CIRAK_WORKSPACE_START_MIN_FREE_GIB`, a whole number of GiB from 1 to 64, docker only", "`detail`", "\"The server has 9 GB free; starting this needs 2 GB.\"",
		"`Disk for workspaces`", "Disk too full for agents"} {
		if !strings.Contains(c, want) {
			t.Errorf("CONTRACTS.md does not say %q", want)
		}
	}
}
