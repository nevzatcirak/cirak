package releasecheck

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// TRIAL-FIX-6 (#3122): the first install gives a working Claude Code adapter, with the person's OWN copy of Claude Code and no Claude login or token in Cirak's hands. The copy goes into the parts
// (bin/claude, built by the pinned image from a read-only mount), the template asks for it (claude_cli), CIRAK_CLAUDE_VERSION is the pin the first start writes as harness.claude.versions, and the plan says
// in one line when and how it gets there.

func (f *fi) withClaude(t *testing.T) string {
	t.Helper()
	p := filepath.Join(f.dir, "my-claude")
	if err := os.WriteFile(p, []byte("\x7fELF stand-in: the script looks at the first four bytes only; the build of the parts checks the rest\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestTheFirstInstallPutsTheOwnCopyOfClaudeCodeIntoThePartsAndPinsIt(t *testing.T) {
	f := newFI(t)
	bin := f.withClaude(t)
	code, out := f.run("y\n", args("--claude-binary", bin, "--claude-version", "2.1.4")...)
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	if !strings.Contains(out, "Claude Code: YOUR OWN copy ("+bin+", version 2.1.4)") || !strings.Contains(out, "Cirak holds no Claude login or token") {
		t.Errorf("the plan does not say in one line when and how Claude Code gets there:\n%s", out)
	}
	calls := f.calls()
	if !strings.Contains(calls, "-v "+bin+":/in/claude:ro") || !strings.Contains(calls, "workspace apps build --out /out/apps --claude /in/claude --from-release v0.9.0") || strings.Contains(calls, "--without-claude") {
		t.Errorf("the parts were not built with the person's copy, read-only:\n%s", calls)
	}
	if i, err := os.Stat(filepath.Join(f.apps(), "bin", "claude")); err != nil || !i.Mode().IsRegular() || i.Mode().Perm() != 0o755 {
		t.Errorf("bin/claude in the parts: %v %v", i, err)
	}
	tpls, err := workspace.ParseTemplates([]byte(read2(t, filepath.Join(f.dir, "workspaces.json"))))
	if err != nil {
		t.Fatal(err)
	}
	def, ok := tpls.Lookup("default")
	if !ok || !def.Apps.ClaudeCLI || !def.Apps.Agent {
		t.Errorf("the template's apps: %+v (found %v)", def.Apps, ok)
	}
	if env := read2(t, filepath.Join(f.dir, ".env")); !strings.Contains(env, "\nCIRAK_CLAUDE_VERSION=2.1.4\n") {
		t.Errorf(".env does not pin the version:\n%s", env)
	}
}

func TestWithoutTheOwnCopyTheAdapterStaysOffAndThePlanSaysSo(t *testing.T) {
	f := newFI(t)
	code, out := f.run("y\n", args()...)
	if code != 0 || !strings.Contains(out, "Claude Code: NOT set up") || !strings.Contains(out, "claude_off") {
		t.Fatalf("exit %d\n%s", code, out)
	}
	tpls, err := workspace.ParseTemplates([]byte(read2(t, filepath.Join(f.dir, "workspaces.json"))))
	if err != nil {
		t.Fatal(err)
	}
	if def, _ := tpls.Lookup("default"); def.Apps.ClaudeCLI {
		t.Error("the template asks for Claude Code that is not in the parts")
	}
	if env := read2(t, filepath.Join(f.dir, ".env")); !strings.Contains(env, "\nCIRAK_CLAUDE_VERSION=\n") {
		t.Errorf(".env does not leave the pin empty:\n%s", env)
	}
}

func TestTheOwnCopyOfClaudeCodeIsCheckedBeforeAnythingIsChanged(t *testing.T) {
	for name, tc := range map[string]func(f *fi, bin string) []string{
		"the file without the version": func(f *fi, bin string) []string { return []string{"--claude-binary", bin} },
		"the version without the file": func(f *fi, bin string) []string { return []string{"--claude-version", "2.1.4"} },
		"a version that is not one": func(f *fi, bin string) []string {
			return []string{"--claude-binary", bin, "--claude-version", "latest"}
		},
		"a version with a payload": func(f *fi, bin string) []string {
			return []string{"--claude-binary", bin, "--claude-version", "2.1.4;touch${IFS}x"}
		},
		"a file that is not there": func(f *fi, bin string) []string {
			return []string{"--claude-binary", bin + "-no", "--claude-version", "2.1.4"}
		},
		"a link": func(f *fi, bin string) []string {
			l := bin + "-link"
			_ = os.Symlink(bin, l)
			return []string{"--claude-binary", l, "--claude-version", "2.1.4"}
		},
		"a path that is not clean": func(f *fi, bin string) []string {
			return []string{"--claude-binary", f.dir + "/../" + filepath.Base(f.dir) + "/my-claude", "--claude-version", "2.1.4"}
		},
		"a script, not an ELF program": func(f *fi, bin string) []string {
			p := bin + "-sh"
			_ = os.WriteFile(p, []byte("#!/bin/sh\necho 2.1.4\n"), 0o755)
			return []string{"--claude-binary", p, "--claude-version", "2.1.4"}
		},
		"a relative path": func(f *fi, bin string) []string {
			return []string{"--claude-binary", "my-claude", "--claude-version", "2.1.4"}
		},
		"an upgrade that names the file": func(f *fi, bin string) []string {
			return []string{"upgrade", "--image", "x", "--claude-binary", bin, "--claude-version", "2.1.4"}
		},
	} {
		f := newFI(t)
		bin := f.withClaude(t)
		code, out := f.run("y\n", append(args(), tc(f, bin)...)...)
		if code == 0 || !f.nothingRan() {
			t.Errorf("%s: exit %d, calls %q:\n%s", name, code, f.calls(), out)
		}
	}
}

// an upgrade builds the new parts with the copy that is in the old ones (it is the person's, Cirak has no other), and the pin in the configuration stays
func TestAnUpgradeCarriesTheCopyOfClaudeCodeIntoTheNewParts(t *testing.T) {
	f := newFI(t)
	bin := f.withClaude(t)
	if code, out := f.run("y\n", args("--claude-binary", bin, "--claude-version", "2.1.4")...); code != 0 {
		t.Fatalf("install: exit %d\n%s", code, out)
	}
	f.state("imageversion", "cirak v0.9.1\n")
	code, out := f.run("y\n", "upgrade", "--image", newImage)
	if code != 0 {
		t.Fatalf("upgrade: exit %d\n%s", code, out)
	}
	if !strings.Contains(out, "your own copy of Claude Code, "+f.apps()+"/bin/claude, goes into them unchanged") {
		t.Errorf("the upgrade's plan does not say where the copy comes from:\n%s", out)
	}
	next := filepath.Join(filepath.Dir(f.apps()), "apps-v0.9.1")
	if b, err := os.ReadFile(filepath.Join(next, "bin", "claude")); err != nil || !strings.HasPrefix(string(b), "\x7fELF stand-in") {
		t.Errorf("the new parts' bin/claude: %q %v", b, err)
	}
}

func TestTheComposeFileAndTheEnvExampleCarryThePin(t *testing.T) {
	compose := read(t, "deploy/cirak-container/compose.workspaces.yaml")
	if !strings.Contains(compose, "      - --claude-version\n      - ${CIRAK_CLAUDE_VERSION:-}\n") {
		t.Error("cirak-init is not given CIRAK_CLAUDE_VERSION (empty: the adapter stays off)")
	}
	if !strings.Contains(read(t, "deploy/cirak-container/.env.example"), "\n# CIRAK_CLAUDE_VERSION=\n") {
		t.Error(".env.example has no CIRAK_CLAUDE_VERSION line for the script to set")
	}
	for _, p := range []string{"README.md", "docs/deploy/CIRAK_CONTAINER.md"} {
		if d := strings.Join(strings.Fields(read(t, p)), " "); !strings.Contains(d, "--claude-binary") || !strings.Contains(d, "claude_off") {
			t.Errorf("%s does not say how Claude Code gets there and what happens without it", p)
		}
	}
}

// the trial's stand-in must be what the build of the parts takes: an ELF program (stage 3 of the run on #3133 stopped at "not an ELF program")
func TestTheTrialsStandInForClaudeCodeIsAnELFProgram(t *testing.T) {
	src := read(t, trialText)
	if !strings.Contains(src, `cp /usr/bin/true "$TRIAL/claude"`) || strings.Contains(src, `> "$TRIAL/claude"`) {
		t.Error("the trial's stand-in for Claude Code is not a copy of an ELF program of the runner")
	}
}
