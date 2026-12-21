package main

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// D93 item 3 (task #1497): the holder-scan families are the resolved binary's own directory (the native installer's versions directory, or a node
// install's package directory), never a general bin directory; the command path as written stays a one-file family (a node shebang puts it in argv).

type famTree struct{ base string }

func newFamTree(t *testing.T) famTree {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return famTree{base}
}

func (f famTree) p(rel string) string { return filepath.Join(f.base, rel) }

func (f famTree) file(t *testing.T, rel string, mode os.FileMode) string {
	t.Helper()
	p := f.p(rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"), mode); err != nil {
		t.Fatal(err)
	}
	return p
}

func (f famTree) link(t *testing.T, rel, target string) string {
	t.Helper()
	p := f.p(rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, p); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestClaudeHolderFamiliesAreNeverAGeneralBinDirectory(t *testing.T) {
	f := newFamTree(t)
	native := f.file(t, "home/.local/share/claude/versions/2.1.333", 0o755)
	f.file(t, "home/.local/bin/go", 0o755)
	nativeLink := f.link(t, "home/.local/bin/claude", native)
	scoped := f.file(t, "usr/lib/node_modules/@anthropic-ai/claude-code/cli.js", 0o755)
	scopedLink := f.link(t, "usr/bin/claude", "../lib/node_modules/@anthropic-ai/claude-code/cli.js")
	unscoped := f.file(t, "opt/n/lib/node_modules/claude-code/bin/cli.js", 0o755)
	unscopedLink := f.link(t, "opt/n/bin/claude", unscoped)
	plain := f.file(t, "usr/local/bin/claude", 0o755)
	sbin := f.file(t, "usr/sbin/claude", 0o755)
	nested := f.file(t, "w/node_modules/tool/node_modules/@anthropic-ai/claude-code/cli.js", 0o755)
	for name, c := range map[string]struct {
		cmd  string
		want []string
	}{
		"native installer link":            {nativeLink, []string{f.p("home/.local/share/claude/versions"), nativeLink}},
		"native binary named directly":     {native, []string{f.p("home/.local/share/claude/versions")}},
		"scoped node package":              {scopedLink, []string{f.p("usr/lib/node_modules/@anthropic-ai/claude-code"), scopedLink}},
		"unscoped node package, bin entry": {unscopedLink, []string{f.p("opt/n/lib/node_modules/claude-code"), unscopedLink}},
		"a real binary in a bin directory": {plain, []string{plain}},
		"a real binary in sbin":            {sbin, []string{sbin}},
		"nested node_modules (the last)":   {nested, []string{f.p("w/node_modules/tool/node_modules/@anthropic-ai/claude-code")}},
		"relative":                         {"claude", nil},
		"empty":                            {"", nil},
	} {
		got := claudeHolderFamilies(c.cmd)
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
		for _, g := range got {
			if filepath.Base(g) == "bin" {
				t.Errorf("%s: %s is a bin directory", name, g)
			}
		}
	}
	_ = scoped
	// ~/.local/bin is not a family, yet it stays a persistence target of the sandbox (P is unchanged)
	if fam := claudeHolderFamilies(nativeLink); famHas(fam, f.p("home/.local/bin")) {
		t.Errorf("~/.local/bin is a family: %v", fam)
	}
	if dirs := claudeCommandDirs(nativeLink); !famHas(dirs, f.p("home/.local/bin")) || !famHas(dirs, f.p("home/.local/share/claude/versions")) {
		t.Errorf("the persistence targets changed: %v", dirs)
	}
}

func famHas(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// The worker profile carries the narrowed families for its holder scan, and its CommandDirs (P) as before.
func TestTheWorkerConfigCarriesTheNarrowedHolderFamilies(t *testing.T) {
	c := newWKCheck(t)
	native := filepath.Join(c.f.home, ".local/share/claude/versions/2.1.333")
	if err := os.MkdirAll(filepath.Dir(native), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(native, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(c.f.home, ".local/bin/claude")
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(native, link); err != nil {
		t.Fatal(err)
	}
	c.env["CIRAK_CLAUDE_COMMAND"] = link
	wc, err := claudeWorkerConfig(func(k string) string { return c.env[k] }, c.sys, c.f.home, c.uid, c.roots, nil)
	if err != nil || wc == nil {
		t.Fatalf("%+v %v", wc, err)
	}
	if !reflect.DeepEqual(wc.HolderFamilies, []string{filepath.Dir(native), link}) {
		t.Errorf("holder families %v", wc.HolderFamilies)
	}
	if !famHas(wc.CommandDirs, filepath.Dir(link)) {
		t.Errorf("CommandDirs (P) lost the link's directory: %v", wc.CommandDirs)
	}
}

// config check (and doctor, which runs it) warns when a family directory holds another executable: such a process in the session directory counts.
func TestConfigCheckWarnsWhenAFamilyDirectoryHoldsOtherBinaries(t *testing.T) {
	f := newFamTree(t)
	native := f.file(t, "v/claude/versions/2.1.333", 0o755)
	f.file(t, "v/claude/versions/2.1.339", 0o755)   // another installed version: expected
	f.file(t, "v/claude/versions/notes.txt", 0o644) // not executable: ignored
	var buf bytes.Buffer
	rep := &report{out: &buf}
	checkClaudeHolderFamilies(rep, native)
	if rep.warnings != 0 {
		t.Fatalf("a clean versions directory warned:\n%s", buf.String())
	}
	f.file(t, "v/claude/versions/rg", 0o755)
	buf.Reset()
	rep = &report{out: &buf}
	checkClaudeHolderFamilies(rep, native)
	if rep.warnings != 1 || !strings.Contains(buf.String(), "1 other executable") {
		t.Errorf("one other executable did not warn:\n%s", buf.String())
	}
	f.file(t, "v/claude/versions/helper", 0o700)
	if err := os.MkdirAll(f.p("v/claude/versions/sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	buf.Reset()
	rep = &report{out: &buf}
	checkClaudeHolderFamilies(rep, native)
	if rep.warnings != 1 || !strings.Contains(buf.String(), "2 other executable") || !strings.Contains(buf.String(), f.p("v/claude/versions")) {
		t.Errorf("want one warning naming the directory and the count:\n%s", buf.String())
	}
	// a node package directory whose only executable is the resolved entry point does not warn
	cli := f.file(t, "n/lib/node_modules/@anthropic-ai/claude-code/cli.js", 0o755)
	link := f.link(t, "n/bin/claude", cli)
	buf.Reset()
	rep = &report{out: &buf}
	checkClaudeHolderFamilies(rep, link)
	if rep.warnings != 0 || !strings.Contains(buf.String(), f.p("n/lib/node_modules/@anthropic-ai/claude-code")) {
		t.Errorf("the resolved entry point counted as another executable:\n%s", buf.String())
	}
	// the warning is part of the single_user check (config check and doctor)
	c := newCSCheck(t)
	extra := filepath.Join(filepath.Dir(c.env["CIRAK_CLAUDE_COMMAND"]), "go")
	if err := os.WriteFile(extra, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, out := c.run()
	if !strings.Contains(out, "holder scan") {
		t.Errorf("the single_user check does not report the family:\n%s", out)
	}
}

// The D74 session scan of plain single_user takes the narrowed families too (the field keeps its name; claudewire documents what it holds).
func TestTheSingleUserSessionScanTakesTheNarrowedFamilies(t *testing.T) {
	src, err := os.ReadFile("claude.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(src), `CommandDirs: claudeHolderFamilies(env("CIRAK_CLAUDE_COMMAND"))`) || strings.Contains(string(src), "claudeCommandDirs(") {
		t.Error("claude.go does not hand the narrowed families to the D74 scan")
	}
}
