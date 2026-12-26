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
		"any refusal of any step refuses the removal and leaves the workspace as it was", "**Never through Chat.**", "**A host workspace is never removed.**", "**Exports are never deleted**",
		"**caches and downloads**", "the **project, its clone and its registry entry stay**", "A deleted record is a **tombstone** and a tombstone is **no workspace**",
		"`TestCreateOverATombstoneMakesAFreshWorkspace`", "`TestAProjectWhoseWorkspaceWasRemovedGetsAFreshOneSeededAgain`", "`TestLookupTreatsADeletedRecordAsNoBinding`",
		"made **manual** (`wslife.Deps.Manual`)", "**A removal is still refused in production** (`workspace_export_off`)", "**Slice 2: the export source.**", "**Slice 3: the surfaces.**",
		"**DQ-1:", "**DQ-2:", "*Recommendation:* **no** in these slices",
	} {
		if !strings.Contains(s, w) {
			t.Errorf("the record lacks %q", w)
		}
	}
	if strings.Count(s, "**DQ-") != 2 {
		t.Errorf("the record has %d design questions, want 2", strings.Count(s, "**DQ-"))
	}
	for _, bad := range []string{"sk-ant-", "oat01", "Bearer sk"} {
		if strings.Contains(s, bad) {
			t.Errorf("a secret-shaped string: %q", bad)
		}
	}
}
