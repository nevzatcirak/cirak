package main

import (
	"debug/elf"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// OC-C1 (ADR-038 A19 part 2): `cirak workspace apps build --opencode FILE` puts the operator's own OpenCode program in the volume as bin/opencode, with its sha256 said; the pin covers it.

func (r *appsRig) openCodeFile(t *testing.T, b []byte) string {
	t.Helper()
	p := filepath.Join(r.dir, "opencode-bin")
	if err := os.WriteFile(p, b, 0o700); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestAppsBuildTakesTheOperatorsOwnOpenCodeAndSaysItsSum(t *testing.T) {
	r := newAppsRig(t)
	oc := appsELF(elf.EM_X86_64, true, 7)
	p := r.openCodeFile(t, oc)
	for _, withClaude := range []bool{false, true} {
		r.out = filepath.Join(r.dir, map[bool]string{false: "parts", true: "both"}[withClaude])
		args := []string{"build", "--out", r.out, "--opencode", p, "--opencode-sha256", shaOf(oc), "--from-release", "v0.9.0"}
		if withClaude {
			args = append(args, "--claude", r.claudePath)
		} else {
			args = append(args, "--without-claude")
		}
		if code := r.run(args...); code != 0 {
			t.Fatalf("claude %v: exit %d: %s", withClaude, code, r.stderr.String())
		}
		out := r.stdout.String()
		if !strings.Contains(out, "bin/opencode (sha256 "+shaOf(oc)+", your own copy") || !strings.Contains(out, "apps.volume pin:\n"+r.pinOf(t)+"\n") {
			t.Errorf("claude %v: stdout: %s", withClaude, out)
		}
		if i, err := os.Lstat(filepath.Join(r.out, "bin", "opencode")); err != nil || i.Mode().Perm() != 0o755 {
			t.Errorf("claude %v: bin/opencode %v %v", withClaude, i, err)
		}
	}
	// no OpenCode asked: none in the volume and no line about it
	r.out = filepath.Join(r.dir, "none")
	if code := r.run("build", "--out", r.out, "--without-claude", "--from-release", "v0.9.0"); code != 0 || strings.Contains(r.stdout.String(), "bin/opencode") {
		t.Errorf("none: %d %s", code, r.stdout.String())
	}
	if _, err := os.Lstat(filepath.Join(r.out, "bin", "opencode")); err == nil {
		t.Error("an OpenCode program is in a volume that was not asked for one")
	}
}

func TestAppsBuildRefusesAnOpenCodeFileItDoesNotTake(t *testing.T) {
	r := newAppsRig(t)
	oc := appsELF(elf.EM_X86_64, true, 7)
	good := r.openCodeFile(t, oc)
	for name, args := range map[string][]string{
		"another sum":         {"--opencode", good, "--opencode-sha256", strings.Repeat("a", 64)},
		"a sum and no file":   {"--opencode-sha256", strings.Repeat("a", 64)},
		"a sum that is not":   {"--opencode", good, "--opencode-sha256", "xyz"},
		"a file that is none": {"--opencode", filepath.Join(r.dir, "nope")},
		"a text file":         {"--opencode", r.openCodeFile(t, []byte("#!/bin/sh\n"))},
		"another machine":     {"--opencode", r.openCodeFile(t, appsELF(elf.EM_AARCH64, true, 7))},
	} {
		r.out = filepath.Join(r.dir, strings.ReplaceAll(name, " ", "-"))
		code := r.run(append([]string{"build", "--out", r.out, "--without-claude", "--from-release", "v0.9.0"}, args...)...)
		if code == 0 {
			t.Errorf("%s: taken", name)
		}
		if _, err := os.Lstat(r.out); err == nil {
			t.Errorf("%s: a directory was left", name)
		}
	}
}

// OC-C1 (ADR-038 A19 part 3): the switch is one key, off by default; the provider gets the exec relay for OpenCode only with it
func TestTheOpenCodeSwitchSelectsTheRelayOnlyWhenItIsOn(t *testing.T) {
	if got := openCodeConfig(workspace.Settings{Provider: "docker"}); got != nil {
		t.Errorf("off: %+v", got)
	}
	got := openCodeConfig(workspace.Settings{Provider: "docker", OpenCodeInWorkspaces: true})
	if got == nil || !got.ExecRelay {
		t.Errorf("on: %+v", got)
	}
}
