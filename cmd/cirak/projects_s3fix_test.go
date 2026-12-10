package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/security"
)

// ADR-033 S3, review #1058 P2: the Claude step reports root_ready only for a directory Claude Code would accept a session in: Claude root
// admission is on, the directory is canonical and inside acl.roots, and it overlaps no protected path of the Claude deny list. A lifecycle root
// grants nothing to the existing tools (cmd/cirak/lifecycle.go), so "clone_root is a lifecycle root" proves none of this.

type claudeProofWorld struct {
	home, acl, inside, outside, denied string
	policy                             *security.Policy
	env                                func(string) string
}

func newClaudeProofWorld(t *testing.T) *claudeProofWorld {
	t.Helper()
	home := realDir(t)
	t.Setenv("HOME", home)
	w := &claudeProofWorld{home: home, acl: home} // the allowed root is the home, so the deny list (~/.claude) lies inside it
	for name, dst := range map[string]*string{"work/proj": &w.inside, ".claude/proj": &w.denied} {
		*dst = filepath.Join(home, name)
		if err := os.MkdirAll(*dst, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	other := realDir(t)
	w.outside = filepath.Join(other, "proj")
	if err := os.MkdirAll(w.outside, 0o755); err != nil {
		t.Fatal(err)
	}
	pol, err := security.NewRootAdmitting([]string{home})
	if err != nil {
		t.Fatal(err)
	}
	pol.EnableClaudeRootAdmission()
	w.policy = pol
	w.env = fn(map[string]string{})
	return w
}

func TestClaudeRootCheckAdmitsOnlyADirectoryClaudeWouldAccept(t *testing.T) {
	w := newClaudeProofWorld(t)
	check := claudeRootCheck(w.env, nil, true, w.policy, "")
	if !check(w.inside) {
		t.Fatal("a directory inside acl.roots and outside the deny list was refused")
	}
	for name, dir := range map[string]string{
		"outside every acl.roots": w.outside,
		"inside the deny list":    w.denied,
		"a relative path":         "relative/dir",
	} {
		if check(dir) {
			t.Errorf("%s: %s reported ready", name, dir)
		}
	}
	// a symlinked spelling of an allowed directory is not its own canonical path
	link := filepath.Join(w.outside, "alias")
	if err := os.Symlink(w.inside, link); err != nil {
		t.Fatal(err)
	}
	if check(link) {
		t.Error("a symlinked directory reported ready")
	}
}

func TestClaudeRootCheckIsOffWithoutClaudeOrWithoutRootAdmission(t *testing.T) {
	w := newClaudeProofWorld(t)
	if claudeRootCheck(w.env, nil, false, w.policy, "")(w.inside) {
		t.Error("ready although the Claude adapter is not wired")
	}
	off, err := security.NewRootAdmitting([]string{w.home}) // root admission NOT enabled (the two-user mode)
	if err != nil {
		t.Fatal(err)
	}
	if claudeRootCheck(w.env, nil, true, off, "")(w.inside) {
		t.Error("ready although Claude root admission is off")
	}
	if claudeRootCheck(w.env, nil, true, nil, "")(w.inside) {
		t.Error("ready with no policy")
	}
}

func TestConfigCheckWarnsWhenTheCloneRootIsOutsideAclRoots(t *testing.T) {
	f := newOnboardFixture(t, false)
	f.env["CIRAK_CLAUDE_COMMAND"] = "/usr/bin/claude"
	run := func(roots []string) (int, string) {
		var buf bytes.Buffer
		rep := &report{out: &buf}
		checkProjectsRoot(rep, fn(f.env), roots)
		return rep.warnings, buf.String()
	}
	if n, out := run([]string{realDir(t)}); n == 0 || !strings.Contains(out, "outside every acl.roots") {
		t.Fatalf("a clone root outside acl.roots checks clean:\n%s", out)
	}
	if n, out := run([]string{filepath.Dir(f.root)}); n != 0 || strings.Contains(out, "outside every acl.roots") {
		t.Fatalf("a clone root inside acl.roots was warned about:\n%s", out)
	}
	delete(f.env, "CIRAK_CLAUDE_COMMAND") // no Claude adapter: nothing to warn about
	if n, out := run([]string{realDir(t)}); n != 0 {
		t.Fatalf("warned without a Claude adapter:\n%s", out)
	}
}

// A directory check that does not complete (a hung mount, a timeout) is never "allowed", even when it reports ok alongside the error.
func TestClaudeRootCheckTreatsAnIncompleteCheckAsNo(t *testing.T) {
	w := newClaudeProofWorld(t)
	old := directoryAllowed
	t.Cleanup(func() { directoryAllowed = old })
	directoryAllowed = func(*security.Policy, context.Context, string) (bool, error) {
		return true, errors.New("check unavailable")
	}
	if claudeRootCheck(w.env, nil, true, w.policy, "")(w.inside) {
		t.Fatal("a check that returned an error was read as allowed")
	}
}
