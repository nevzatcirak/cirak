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

// WS-CLEAN-2 (task #1956): the record says what slice 2 built, the P3s of the gate of #1918, and what is still left.
func TestADR038A12SaysWhatSlice2Built(t *testing.T) {
	b, err := os.ReadFile("../../docs/adr/ADR-038-A12-removal-by-the-workspaces-own-uid.md")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, w := range []string{"## 8. Slice 2, built (WS-CLEAN-2, task #1956)", "`Deps.Cache`", "`POST /workspaces/{id}/clear-cache`", "**twelfth**", "`dashboard-workspaces.js`",
		"`cirak workspace cache clear <id> --ticket <ticket>`", "`workspace_cache_clear`", "`event=workspace_cache_clear`", "3 minutes", "`os.Root.Chmod`", "**256 levels**",
		"armed only after its create succeeded", "Clear downloads button on its page", "**UNVERIFIED**"} {
		if !strings.Contains(s, w) {
			t.Errorf("the record does not say %q", w)
		}
	}
}
