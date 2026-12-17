package docker

import (
	"os"
	"strings"
	"testing"
)

// P3 roll-up 2 (task #1176): every finding the reviews of #1161, #1167 and #1168 left open is recorded where a reader of ADR-038 and the contract will find it, as a fix,
// a dropped item with its reason, or an open DESIGN-QUESTION. The texts are pinned so a later edit cannot silently lose one.
func TestRollUp2RecordsEveryOpenFindingOfW2W3W4(t *testing.T) {
	adr, err := os.ReadFile("../../../docs/adr/ADR-038-workspace-providers.md")
	if err != nil {
		t.Fatal(err)
	}
	contracts, err := os.ReadFile("../../../docs/CONTRACTS.md")
	if err != nil {
		t.Fatal(err)
	}
	a, c := string(adr), string(contracts)
	need := func(t *testing.T, doc, name string, phrases ...string) {
		t.Helper()
		for _, p := range phrases {
			if !strings.Contains(doc, p) {
				t.Errorf("%s does not say %q", name, p)
			}
		}
	}
	t.Run("1161 W2", func(t *testing.T) {
		need(t, a, "ADR-038", "**Review roll-up 2 (task #1176).**",
			"#1164 G1", "`SecretInside` accepts a path under the container-writable `work/` and `claude/`",
			"#1164 G2", "a nameless orphan is reported with its container name as `ID`",
			// D72 item 3 (task #1202)
			"Decided D72 item 3 and built (task #1202): `SecretInside` refuses a path at or inside `work/` and `claude/`", "`OrphanPrefix`", "`container:<name>`")
	})
	t.Run("1167 W3", func(t *testing.T) {
		need(t, a, "ADR-038", "#1172 R1", "between `OpenCode`'s inspect and `ensureForwarder`",
			"#1172 A3", "equivalent mutant", "it stays fail-closed", "the next `Stop` closes the stray forwarder")
	})
	t.Run("1168 W4", func(t *testing.T) {
		need(t, a, "ADR-038", "#1174 N1", "Of the conditions, **only the witness is independent**", "a same-uid child that may `ptrace` its parent",
			"#1174 N2", "dropped: already pinned", "#1174 N3", "`Wait` holds the child's lock while it asks the witness",
			"#1174 N4", "W4 DESIGN-QUESTION 9 (task #1166/#1173)", "#1174 N5", "the exit code on release is the marker's text")
		need(t, a, "ADR-038", "`Wait` releases the child's lock before it asks the daemon and the witness", "a second `Wait` waits for the first one's proof")
		need(t, c, "CONTRACTS", "only the witness is independent", "never from `work/` or `claude/`")
	})
}
