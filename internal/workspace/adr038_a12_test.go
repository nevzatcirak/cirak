package workspace

import (
	"os"
	"strings"
	"testing"
)

// WS-CLEAN (task #1913): the record names what is built, the proof and what could not be run, and the slice that is left.
func TestADR038A12SaysWhatItBuildsWhatIsProvenAndWhatIsLeft(t *testing.T) {
	b, err := os.ReadFile("../../docs/adr/ADR-038-A12-removal-by-the-workspaces-own-uid.md")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, w := range []string{"# ADR-038 Amendment A12: what a workspace's tools made is removed by the workspace's own uid", "#effective:r-x", "UNVERIFIED", "setresuid",
		"`cirak-clean-<id>`", "`/opt/cirak/bin/cirak-ws-run clean <cache|all>`", "`NetworkMode none`", "`CapDrop ALL`", "`no-new-privileges`", "never followed", "`fchmod`",
		"4,000,000 entries", "10 minutes", "`wrapper_old`", "`Manager.ClearCache`", "`transition=clear_cache`", "slice 2", "1,000,000 entries", "`ErrTreeTooLarge`",
		"There is no button for this\nyet", "find <state_dir>/<id>/cache -mindepth 1 -delete"} {
		if !strings.Contains(s, w) {
			t.Errorf("the record does not say %q", w)
		}
	}
}
