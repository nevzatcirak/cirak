package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

// ADR-042 M0 (task #2192): a template that names a second owner is refused at start and by `cirak config check`, with the closed reason owners_not_supported; one that names the
// fixed owner, or none, is accepted.
func TestASecondOwnersTemplateIsRefusedAtStartAndByTheCheck(t *testing.T) {
	tpl := func(extra string) string {
		return `{"formatVersion":2,"templates":{"go-worker":{"version":1,` + extra + `"image":"registry.example/x@sha256:` + strings.Repeat("a", 64) +
			`","harnesses":["claudecode"],"limits":{"cpus":1,"memory_mib":512,"pids":64,"disk_gib":1}}}}`
	}
	for _, extra := range []string{"", `"owner":"default",`} {
		if _, err := workspaceStartup(wsEnv(t, tpl(extra), "-", nil), os.Geteuid()); err != nil {
			t.Fatalf("%q: %v", extra, err)
		}
	}
	env := wsEnv(t, tpl(`"owner":"alice",`), "-", nil)
	if _, err := workspaceStartup(env, os.Geteuid()); err == nil || !strings.Contains(err.Error(), "owners_not_supported") {
		t.Fatalf("start: %v", err)
	}
	var out bytes.Buffer
	rep := &report{out: &out}
	checkWorkspace(rep, env, os.Geteuid())
	if rep.refused != 1 || !strings.Contains(out.String(), "owners_not_supported") {
		t.Fatalf("check: %d refusals\n%s", rep.refused, out.String())
	}
}
