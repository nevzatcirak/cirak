package workspace

import (
	"os"
	"strings"
	"testing"
)

// WS-UPGRADE (task #2009): the record names the two kinds of a refused container, what slice 1 builds, the crash table of slice 2, the parts-path trade and the questions that are not decided.
func TestADR038A15SaysWhatIsBuiltWhatIsLeftAndWhatIsNotDecided(t *testing.T) {
	b, err := os.ReadFile("../../docs/adr/ADR-038-A15-a-workspace-survives-a-cirak-upgrade.md")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, w := range []string{"# ADR-038 Amendment A15: a workspace survives a Cirak upgrade", "**changed by somebody else:**", "**made by another release of Cirak:**", "`workspace_work_old`", "`workspace_work_body`",
		"**Slice 1 changes only the word.**", "still refused", "a help and never an authority", "`cirak.body`", "`cirak.parts`", "never **what the new one has**", "Only at the **start of a stopped workspace**",
		"A **running**\nworkspace is never touched", "The containers' own names are the marker", "`settleRemake`", "never the name it already has", "that is **not this Bridge's own** is never removed", "`remade`, `completed`, `rolled_back`, `stray_removed`", "decided by task #2017", "**Not built:** the console's notice", "roll forward when `-new` is complete", "otherwise roll back", "`cirak-ws-<id>-new`", "`RENAME_EXCHANGE`", "UNVERIFIED",
		"the **path no longer says which parts a container runs**", "no container of this Bridge carries the old digest", "`cirak workspace apps gc`", "DQ-UP-1", "DQ-UP-2", "DQ-UP-3",
		"A work container with **no parts mount at all**", "a sibling of the configured parts directory", "**The fourth row, the swap of rc.22 (built with #2022, task #2051, P1-1 of #2043):**", "**2 x `Memory`**", "`swapFor`", "has four rows today", "its parts folder, its /tmp, its git setup or its swap differ", "`MemorySwap = Memory`", "`TestRealDockerAWorkspaceSurvivesAnUpgradeOfTheParts`", "Closed in #2034", "the table and the rule say the same", "not added blind", "`workspace_work_old: <sentence>`"} {
		if !strings.Contains(s, w) {
			t.Errorf("the record does not say %q", w)
		}
	}
	for _, bad := range []string{"a container made by another release is run", "the label is trusted", "is replaced while a run is going", "write the marker `remake"} {
		if strings.Contains(s, bad) {
			t.Errorf("the record says %q", bad)
		}
	}
	if !strings.HasSuffix(s, "\n") || strings.HasSuffix(s, "\n\n") {
		t.Error("the record must end with exactly one newline")
	}
}
