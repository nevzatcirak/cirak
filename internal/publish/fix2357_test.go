package publish

import (
	"os"
	"strings"
	"testing"
)

// FIX-2357 (task #2396, P2-1 and P3-1 of review #2370): the pages tell a person which branch patterns the Bridge makes, with the exact seven and never the wider `*/cirak-*` (it would
// also exclude `release/cirak-x` from the ruleset that guards releases); and the loader holds a recorded branch to the entry that carries it.

func TestEveryPageThatNamesTheBridgesBranchesNamesTheSevenPatternsAndNeverTheWideOne(t *testing.T) {
	for _, f := range []string{"deploy/PUBLISHING_RUNBOOK.md", "RELEASE_NOTES.md", "adr/ADR-022-A3-publishing-an-agents-branch.md"} {
		b, err := os.ReadFile("../../docs/" + f)
		if err != nil {
			t.Fatal(err)
		}
		s := string(b)
		if strings.Contains(s, "`*/cirak-*`") {
			t.Errorf("%s names the wide pattern */cirak-*: it also covers release/cirak-x", f)
		}
		for _, ty := range BranchTypes {
			if !strings.Contains(s, "`"+ty+"/cirak-*`") {
				t.Errorf("%s does not name %s/cirak-*", f, ty)
			}
		}
		if !strings.Contains(s, "keep `cirak/**`") && !strings.Contains(s, "`cirak/**` is needed") {
			t.Errorf("%s does not keep cirak/** for the old branches", f)
		}
	}
	// the runbook's own exclusion line (the one a person follows) is the one that was left behind
	b, _ := os.ReadFile("../../docs/deploy/PUBLISHING_RUNBOOK.md")
	i := strings.Index(string(b), "**d. Ruleset on release branches.**")
	if i < 0 {
		t.Fatal("the ruleset step is gone")
	}
	line := string(b)[i:]
	line = line[:strings.Index(line, "\n")]
	for _, ty := range BranchTypes {
		if !strings.Contains(line, "`"+ty+"/cirak-*`") {
			t.Errorf("step d does not name %s/cirak-*: %s", ty, line)
		}
	}
	if !strings.Contains(string(b), "a freed short name is then refused") {
		t.Error("the runbook does not say that a short name freed by forget stays refused until the branch is deleted (P3-4)")
	}
}

func TestARecordWhoseBranchBelongsToAnotherWorkspaceOrAgentIsDamaged(t *testing.T) {
	for _, tc := range []struct {
		name, agent, branch string
		ok                  bool
	}{
		{"main", "a1", "feat/cirak-main", true},
		{"main", "a1", "fix/cirak-main-a1", true},
		{"main", "a1", "cirak/main/a1", true},
		{"main", "a1", "feat/cirak-other", false},
		{"main", "a1", "feat/cirak-main-a2", false},
		{"main", "a1", "cirak/other/a1", false},
		{"main", "a1", "cirak/main/a2", false},
		{"main", "a1", "feat/cirak-mainx", false},
		{"x", "a1", "feat/cirak-main", false},
		{"x", "a1", "feat/cirak-main-a1", false},
	} {
		dir := t.TempDir()
		rec := record{V: 2, Entries: map[string]entry{key(string(wsA), tc.agent): entryOf(tc.name, tc.branch)}}
		if err := writeRecord(dir, "proj", rec); err != nil {
			t.Fatal(err)
		}
		_, err := loadRecord(dir, "proj")
		if (err == nil) != tc.ok {
			t.Errorf("%s/%s with %q: ok=%v err=%v", tc.name, tc.agent, tc.branch, tc.ok, err)
		}
	}
}
