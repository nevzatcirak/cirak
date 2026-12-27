package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// WS-WRITE (task #1858, D119): `cirak config check` warns for every template with rights work, says the risk, and says nothing for the others.
func TestConfigCheckWarnsForEveryWorkTemplateAndNoOther(t *testing.T) {
	img := `"image":"registry.example/x@sha256:` + strings.Repeat("a", 64) + `","harnesses":["claudecode"],"limits":{"cpus":1,"memory_mib":512,"pids":64,"disk_gib":1}`
	ts, err := workspace.ParseTemplates([]byte(`{"formatVersion":2,"templates":{"a-read":{"version":1,` + img + `},"b-work":{"version":1,` + img + `,"rights":"work"},"c-explicit":{"version":1,` + img + `,"rights":"read"},"d-work":{"version":2,` + img + `,"rights":"work"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	rep := &report{out: &out}
	warnWorkRights(rep, ts)
	got := out.String()
	for _, n := range []string{"b-work", "d-work"} {
		if !strings.Contains(got, "workspace template "+n+" has rights work (D119)") {
			t.Errorf("no warning for %s:\n%s", n, got)
		}
	}
	for _, n := range []string{"a-read", "c-explicit"} {
		if strings.Contains(got, n) {
			t.Errorf("a warning for %s:\n%s", n, got)
		}
	}
	for _, w := range []string{"permission mode bypassPermissions (D153)", "files that hold a secret", "a belt for the file tools only", "OpenCode's directories", "container is the only boundary", "no tool sandbox", "push right", "its Claude token as a file and in the environment of its commands", "a process a run leaves behind (a dev server, nohup, setsid) stays in the workspace and does not hold the session (D122)", "the result says how many processes stayed", "the workspace's stop ends them", "240 minutes, whichever is longer", "keeps the rights it was made with"} {
		if !strings.Contains(got, w) {
			t.Errorf("the warning does not say %q:\n%s", w, got)
		}
	}
	if rep.warnings != 2 {
		t.Errorf("%d warnings, want 2", rep.warnings)
	}
	warnWorkRights(rep, nil) // no templates file: nothing, no panic
}
