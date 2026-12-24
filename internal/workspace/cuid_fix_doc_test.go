package workspace

import (
	"os"
	"strings"
	"testing"
)

// FIX-CUID (task #1777): the record names the residual of one uid for every workspace and asks the question, says how GrantTree refuses a swap (and no longer says the file system does),
// and says what the repair's budget counts.
func TestTheContainerUIDRecordNamesItsResidualsAndTheNewMechanisms(t *testing.T) {
	b, err := os.ReadFile("../../docs/adr/ADR-038-workspace-providers.md")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	i := strings.Index(s, "**As built (CONTAINER-UID, task #1763")
	if i < 0 {
		t.Fatal("the CONTAINER-UID record is gone")
	}
	s = s[i:]
	for _, want := range []string{
		"uid-level isolation between workspaces does not exist", "a leaked directory file descriptor or a mount-propagation slip", "DESIGN-QUESTION CUID-DQ-1", "per-workspace uid inside the same subordinate range",
		"sets the list **on the open descriptor** (`fsetxattr`), never on a path", "`O_NOFOLLOW`", "a path-based `setxattr` protects only the last component", "Still no production caller",
		"a pass **changes** at most 20,000 entries", "costs a look, not budget",
		"a real account is not detected", "image's group is ignored on purpose", "start time in `/proc/<pid>/stat`", "delete it and create it again",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("the CONTAINER-UID record lacks %q", want)
		}
	}
	if strings.Contains(s, "is refused by the file system and ends the walk") || strings.Contains(s, "the next pass goes on from the top") {
		t.Error("the record still carries a sentence the reviews showed to be wrong")
	}
	a6, err := os.ReadFile("../../docs/adr/ADR-038-A6-workspace-pages-in-the-console.md")
	if err != nil || !strings.Contains(string(a6), "made before CONTAINER-UID (#1763) shows this word too") {
		t.Errorf("the plain-language table of A6 lacks the old-workspace sentence: %v", err)
	}
}
