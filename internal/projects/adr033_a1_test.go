package projects

import (
	"os"
	"strings"
	"testing"
)

// WP5 (task #1924): the record names what is built, its threats and what is not verified.
func TestADR033A1SaysWhatTheRefreshDoesAndWhatItDoesNot(t *testing.T) {
	b, err := os.ReadFile("../../docs/adr/ADR-033-A1-the-bridge-refreshes-its-clone.md")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, w := range []string{"# ADR-033 Amendment A1", "one exception", "`RefreshArgv`", "inside the project's root lock", "never refreshed for", "is ever touched by it", "`+HEAD:refs/heads/<branch>`",
		"not touched", "no checkout", "`workspace.note`", "one fixed sentence", "`.git/cirak-refreshed`", "`core.hooksPath=/dev/null`", "`--no-recurse-submodules`", "`fetch.fsckObjects`", "built** from the validated remote",
		"`projects.clone_timeout_s`", "`projects.clone_max_bytes`", "UNVERIFIED", "WP5-DQ-1", "WP5-DQ-2", "Not done, and not verified", "never stops the workspace", "`MaxRefreshTime`", "`cleanPartial`", "`objects/pack/tmp_pack_*`", "no reader of the clone's working-tree files exists", "only `create_session{project}` is a way", "Who waits, and for how long", "followRedirects=false", "WP5-DQ-3", "so the `branch` the answer tells is the old name"} {
		if !strings.Contains(s, w) {
			t.Errorf("the record does not say %q", w)
		}
	}
	for _, r := range []string{ReasonRefreshGit, ReasonRefreshSource, ReasonRefreshBranch, ReasonRefreshFailed, ReasonRefreshTimeout, ReasonRefreshTooBig} {
		if !strings.Contains(s, "`"+r+"`") {
			t.Errorf("the record lacks the reason %s", r)
		}
	}
	a, err := os.ReadFile("../../docs/adr/ADR-022-A1-workspaces-for-cloned-projects.md")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(a), "the Bridge never writes its clone after onboarding (no refresh, WP-DQ-3)") || !strings.Contains(string(a), "ADR-033 A1") {
		t.Error("ADR-022 A1 still says the Bridge never writes its clone")
	}
}
