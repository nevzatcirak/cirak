package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// SETTINGS-S1 (2/3, D202 DQ-SETTINGS-4): `cirak upgrade` asks the NEW program's `config check` before the swap, and stays on the old one with the reason when it is refused, so that nobody is
// left with a Cirak that does not start.
func TestUpgradeStaysOnTheOldOneWhenTheNewProgramRefusesTheConfiguration(t *testing.T) {
	h := newUpHarness(t)
	h.buildRelease("v0.3.0", true)
	var asked []byte
	d := h.deps()
	d.newConfigCheck = func(_ context.Context, binary []byte) configAnswer {
		asked = binary
		return configAnswer{Refused: true, Lines: []string{"REFUSED  config floor (D200 (8)): acl.roots: root_holds_protected (token.file)"}}
	}
	code := runUpgrade([]string{"--from-dir", h.relDir, "--version", "v0.3.0"}, d)
	if code == 0 {
		t.Fatalf("exit 0:\n%s", h.all())
	}
	if len(asked) == 0 || !strings.Contains(string(asked), "echo cirak v0.3.0") {
		t.Errorf("the new program was not the one asked: %q", asked)
	}
	if h.stopCalls != 0 || h.startCalls != 0 {
		t.Errorf("the service was touched: stop %d start %d", h.stopCalls, h.startCalls)
	}
	if string(h.installedBytes()) != "old-binary-v0.2.0" {
		t.Errorf("the binary was replaced: %s", h.installedBytes())
	}
	if _, err := os.Stat(h.exe + ".old"); err == nil {
		t.Error("an .old was made: the swap began")
	}
	all := h.all()
	if !strings.Contains(all, "acl.roots: root_holds_protected (token.file)") || !strings.Contains(all, "v0.3.0 refuses this configuration") || !strings.Contains(all, "staying on v0.2.0") {
		t.Errorf("the reason is not said:\n%s", all)
	}
	audit := strings.Join(h.auditLines(), "\n")
	if !strings.Contains(audit, "config-refused") {
		t.Errorf("not audited:\n%s", audit)
	}
}

func TestUpgradeGoesOnWhenTheNewProgramAcceptsOrOnlyWarns(t *testing.T) {
	for name, ans := range map[string]configAnswer{"clean": {}, "warnings": {Lines: []string{"warning  x"}}} {
		h := newUpHarness(t)
		h.buildRelease("v0.3.0", true)
		d := h.deps()
		d.newConfigCheck = func(context.Context, []byte) configAnswer { return ans }
		if code := runUpgrade([]string{"--from-dir", h.relDir, "--version", "v0.3.0"}, d); code != 0 {
			t.Errorf("%s: exit %d:\n%s", name, code, h.all())
		}
		if h.stopCalls != 1 || h.startCalls != 1 || !strings.Contains(string(h.installedBytes()), "echo cirak v0.3.0") {
			t.Errorf("%s: not replaced", name)
		}
	}
}

// When the new program cannot be asked at all (it does not run here), the upgrade goes on as before and says so: the rollback of the start is still there.
func TestUpgradeGoesOnAndSaysSoWhenTheNewProgramCannotBeAsked(t *testing.T) {
	h := newUpHarness(t)
	h.buildRelease("v0.3.0", true)
	d := h.deps()
	d.newConfigCheck = func(context.Context, []byte) configAnswer {
		return configAnswer{Err: errors.New("exec: permission denied")}
	}
	if code := runUpgrade([]string{"--from-dir", h.relDir, "--version", "v0.3.0"}, d); code != 0 {
		t.Fatalf("exit %d:\n%s", code, h.all())
	}
	if !strings.Contains(h.all(), "could not be asked") || !strings.Contains(strings.Join(h.auditLines(), "\n"), "config-check-unavailable") {
		t.Errorf("not said:\n%s\n%v", h.all(), h.auditLines())
	}
}

// The production deps ask it; the test deps do not (nothing is executed in a test).
func TestTheProductionUpgradeAsksTheNewProgramAndTheTestDepsDoNot(t *testing.T) {
	if productionUpgradeDeps(func(string) string { return "" }).newConfigCheck == nil {
		t.Error("the production upgrade does not ask the new program's config check")
	}
	if newUpHarness(t).deps().newConfigCheck != nil {
		t.Error("a test harness executes the new program")
	}
}

func TestTheAnswerOfTheNewProgramIsReadFromItsExitCodeAndItsRefusedLines(t *testing.T) {
	for _, c := range []struct {
		code    int
		out     string
		refused bool
	}{
		{0, "result: clean\n", false}, {1, "warning  a\nresult: warnings (exit 1)\n", false}, {2, "ok  fine\nREFUSED  one\nREFUSED  two\nresult: refused (exit 2)\n", true},
	} {
		ans := configAnswerOf(c.code, c.out)
		if ans.Refused != c.refused {
			t.Errorf("code %d: %+v", c.code, ans)
		}
		if c.refused && (len(ans.Lines) != 2 || ans.Lines[0] != "REFUSED  one") {
			t.Errorf("lines: %v", ans.Lines)
		}
	}
	if ans := configAnswerOf(3, "boom"); ans.Err == nil {
		t.Error("an unknown exit code is a program that could not be asked")
	}
}

// The real runner, with stub programs written by the test into a temporary directory: the exit code is the answer, only REFUSED lines are kept, a program that does not run is "could not be asked",
// and the directory is gone afterwards.
func TestExecNewConfigCheckRunsTheProgramAndReadsItsExitCode(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	ctx := context.Background()
	if a := execNewConfigCheck(ctx, []byte("#!/bin/sh\nprintf 'ok  fine\\nREFUSED  config floor: acl.roots: root_is_protected (/)\\n'\nexit 2\n")); !a.Refused || len(a.Lines) != 1 || !strings.HasPrefix(a.Lines[0], "REFUSED") {
		t.Errorf("refused: %+v", a)
	}
	if a := execNewConfigCheck(ctx, []byte("#!/bin/sh\necho result: clean\nexit 0\n")); a.Refused || a.Err != nil {
		t.Errorf("clean: %+v", a)
	}
	if a := execNewConfigCheck(ctx, []byte("#!/bin/sh\nexit 1\n")); a.Refused || a.Err != nil {
		t.Errorf("warnings: %+v", a)
	}
	if a := execNewConfigCheck(ctx, []byte("#!/bin/sh\nexit 7\n")); a.Err == nil {
		t.Errorf("a strange exit: %+v", a)
	}
	if a := execNewConfigCheck(ctx, []byte("not a program")); a.Err == nil {
		t.Errorf("a file that does not run: %+v", a)
	}
	if left, _ := filepath.Glob(filepath.Join(os.Getenv("TMPDIR"), "cirak-upgrade-check-*")); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
	// a program that makes a great deal of output: cut at the bound, the exit code still read
	big := "#!/bin/sh\nawk 'BEGIN{for(i=0;i<200000;i++) print \"REFUSED  line\"}'\nexit 2\n"
	if a := execNewConfigCheck(ctx, []byte(big)); !a.Refused || len(a.Lines) > 70000 {
		t.Errorf("big: refused %v, %d lines", a.Refused, len(a.Lines))
	}
}

// The new program is asked in the environment of the upgrade, so it reads the same configuration the service does.
func TestTheNewProgramIsAskedInTheEnvironmentOfTheUpgrade(t *testing.T) {
	t.Setenv("CIRAK_UPGRADE_PROBE", "seen")
	a := execNewConfigCheck(context.Background(), []byte("#!/bin/sh\n[ \"$CIRAK_UPGRADE_PROBE\" = seen ] && exit 2\nexit 0\n"))
	if !a.Refused {
		t.Errorf("the environment was not passed: %+v", a)
	}
}
