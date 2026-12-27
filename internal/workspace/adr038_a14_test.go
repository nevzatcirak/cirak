package workspace

import (
	"os"
	"strings"
	"testing"
)

// WS-DELETE (task #1973, ADR-038 A14): the record of a person's removal of a workspace. Its pins keep what it says true and keep the questions questions.

func TestADR038A14TheRecordStatesWhatWasMissingTheRuleTheReleaseAndTheQuestions(t *testing.T) {
	b, err := os.ReadFile("../../docs/adr/ADR-038-A14-removing-a-workspace.md")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, w := range []string{
		"# ADR-038 Amendment A14: a person removes a workspace", "Status: **PROPOSED**", "It changes **no D-item**", "D134",
		"**There is no export `Source` anywhere in production.**", "`Provider.Archive` is `provider_not_built`", "**A deleted workspace blocked its own root.**",
		"any refusal of any step refuses the removal**. The workspace is ", "**Never through Chat.**", "**A host workspace is never removed.**", "**Exports are never deleted**",
		"**caches and downloads**", "the **project, its clone and its registry entry stay**", "A deleted record is a **tombstone** and a tombstone is **no workspace**",
		"`TestCreateOverATombstoneMakesAFreshWorkspace`", "`TestAProjectWhoseWorkspaceWasRemovedGetsAFreshOneSeededAgain`", "`TestLookupTreatsADeletedRecordAsNoBinding`",
		"made **manual** (`wslife.Deps.Manual`)", "**A removal is still refused in production** (`workspace_export_off`)", "**Slice 2: the export source.**", "**Slice 3: the surfaces.**",
		"**DQ-1:", "**DQ-2:", "*Recommendation:* **no** in these slices",
		"**unchanged, except that it is stopped (after step 1) and, after step 4, dormant with its sessions archived**", "**A `failed` workspace whose compute is down is removable like a stopped one**",
		"**A removed workspace's ID is never issued again", "generation 1 is today's derivation unchanged", "**no workspace that exists changes its ID**", "63 times", "reported `deleted`", "**DQ-R1977:",
	} {
		if !strings.Contains(s, w) {
			t.Errorf("the record lacks %q", w)
		}
	}
	if strings.Count(s, "**DQ-") != 5 {
		t.Errorf("the record has %d design questions, want 5 (DQ-1, DQ-2, the maintainer's DQ-R1977, slice 3's DQ-S3-1 and DQ-S3-2)", strings.Count(s, "**DQ-"))
	}
	for _, bad := range []string{"sk-ant-", "oat01", "Bearer sk"} {
		if strings.Contains(s, bad) {
			t.Errorf("a secret-shaped string: %q", bad)
		}
	}
}

// WS-DELETE-2 slice 3: the record says what the surfaces are, where the typed ID is checked and what is not, and names the tests that pin them.
func TestADR038A14SaysWhatSlice3Built(t *testing.T) {
	b, err := os.ReadFile("../../docs/adr/ADR-038-A14-removing-a-workspace.md")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, w := range []string{"## 7b. What slice 3 built", "`workspace_remove`", "`POST /workspaces/{id}/remove`", "the Bridge checks `confirm == workspace_id` too", "**Never through Chat:**",
		"a removal that takes longer than the server's write timeout loses its answer in the browser", "**The typed ID is checked by the Bridge (D145, FIX-2063):**", "DQ-S3-1",
		"`TestTheDeleteCommandShowsTheTextAndRemovesOnlyOnTheTypedID`", "`TestTheWorkspacesSocketRemovesAWorkspaceAndAuditsIt`"} {
		if !strings.Contains(s, w) {
			t.Errorf("the record lacks %q", w)
		}
	}
	for _, f := range []string{"../../cmd/cirak/workspacedelete_linux_test.go", "../../internal/admin/workspaceremove_test.go", "../../internal/dashboard/workspaces_remove_test.go"} {
		if _, err := os.Stat(f); err != nil {
			t.Errorf("the record's tests are not where it says: %v", err)
		}
	}
}

func TestADR038A14SaysAremovalNeverLosesWork(t *testing.T) {
	b, err := os.ReadFile("../../docs/adr/ADR-038-A14-removing-a-workspace.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{"## 7c. A removal never loses work", "`BeginRemoval`", "`StartedAt`", "`RecoverRemovals`", "gives every such workspace back", "D145", "DQ-S3-2",
		"`TestRealDockerAStartDuringARemovalIsRefusedAndAFailedRemovalLeavesTheWorkspaceWhole`", "number of stashes"} {
		if !strings.Contains(string(b), w) {
			t.Errorf("the record lacks %q", w)
		}
	}
}
