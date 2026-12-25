package workspace

import (
	"os"
	"strings"
	"testing"
)

// WP2 (task #1811): the record says what the seed does, what it does not, and what a person sees after it.
func TestADR022A1WP2SaysWhatTheSeedDoes(t *testing.T) {
	b, err := os.ReadFile("../../docs/adr/ADR-022-A1-WP2-the-seed-as-built.md")
	if err != nil {
		t.Fatal(err)
	}
	doc := string(b)
	for _, want := range []string{
		"`Create`, seed, `Start`", "Provider.NeverStarted", "`ErrGrantLinked`", "`seed_started`", "`copying`", "`done`", "--no-hardlinks", "--no-local", "protocol.file.allow=always", "UNVERIFIED",
		"core.logAllRefUpdates=false", "`StartGuard`", "`workspace_not_seeded`", "`Recheck`", "WP2-DQ-2", "seedEnsureTimeout", "feature floor", "`b23ea8a`", "not a security floor", "2.30", "2.43.0", "2.29",
		"Author identity", "`untrusted`", "`gh auth setup-git`", "never `work/`", "nothing is seeded in production until WP1",
		"seed_workdir_not_empty", "seed_marker", "seed_too_large", "git_too_old", "Ubuntu 24.04", "uploadpack.packObjectsHook", "current container's state",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("the WP2 record does not say %q", want)
		}
	}
}
