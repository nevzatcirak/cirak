package runner

import (
	"os"
	"strings"
	"testing"
)

// The ADR records the decision, the rule and the questions it left (task #1379).
func TestTheADRRecordsTheRefusedStartRule(t *testing.T) {
	b, err := os.ReadFile("../../../../docs/adr/ADR-035-claude-worker-profile.md")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	i := strings.Index(s, "task #1379")
	if i < 0 {
		t.Fatal("ADR-035 has no 'As built (task #1379' block")
	}
	for _, want := range []string{"failed", "guard", "definiteStartRefusal", "FailOnExtensionRefusal", "DESIGN-QUESTION", "builtin", "release-guard", "ADR-021"} {
		if !strings.Contains(s[i:], want) {
			t.Errorf("the #1379 block lacks %q", want)
		}
	}
}
