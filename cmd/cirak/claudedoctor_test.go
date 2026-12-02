//go:build unix

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// doctor lines of ADR-021 A1 section 5: read-only, stat-only, never a file under ~/.claude.

func runClaudeDoctor(t *testing.T, c *csCheck, unit *unitContext, run claudeRunner) (*report, string) {
	t.Helper()
	var buf bytes.Buffer
	rep := &report{out: &buf}
	d := doctorDeps{uid: fakeUID, claudeRun: run, unit: unit}
	checkClaudeSingleUserHost(rep, func(k string) string { return c.env[k] }, d)
	return rep, buf.String()
}

func TestDoctorClaudeLines(t *testing.T) {
	useFakeClaudeCaller(t)
	t.Run("not single_user prints nothing", func(t *testing.T) {
		c := newCSCheck(t)
		delete(c.env, "CIRAK_CLAUDE_MODE")
		if _, out := runClaudeDoctor(t, c, nil, execFixed); out != "" {
			t.Fatalf("output:\n%s", out)
		}
	})
	t.Run("pin equals the found version", func(t *testing.T) {
		c := newCSCheck(t)
		rep, out := runClaudeDoctor(t, c, nil, execFixed)
		for _, want := range []string{"claude code (single_user): pinned 2.1.325 at " + c.env["CIRAK_CLAUDE_COMMAND"], "still a regular executable file", "the current version 2.1.325 equals the pin", "auth status reports a subscription login (claude.ai)"} {
			if !strings.Contains(out, want) {
				t.Errorf("lacks %q:\n%s", want, out)
			}
		}
		if rep.refused != 0 || rep.warnings != 0 {
			t.Errorf("refused %d warnings %d:\n%s", rep.refused, rep.warnings, out)
		}
	})
	t.Run("the CLI changed since it was pinned", func(t *testing.T) {
		c := newCSCheck(t)
		s := goodSpec()
		s.version = "2.1.330"
		writeFake(t, c.f.bin, "claude", c.f.rec, s)
		rep, out := runClaudeDoctor(t, c, nil, execFixed)
		if rep.warnings == 0 || !strings.Contains(out, "pinned 2.1.325, found 2.1.330") || !strings.Contains(out, "IDENTITY_MISMATCH") || !strings.Contains(out, "cirak init --update-claude-pin") {
			t.Fatalf("the verdict is missing:\n%s", out)
		}
	})
	t.Run("the pinned path is no longer trusted: refused and not run", func(t *testing.T) {
		c := newCSCheck(t)
		_ = os.Chmod(c.env["CIRAK_CLAUDE_COMMAND"], 0o775)
		rep, out := runClaudeDoctor(t, c, nil, execFixed)
		if rep.refused == 0 || !strings.Contains(out, "re-pin") || readOrEmpty(c.f.rec) != "" {
			t.Fatalf("refused %d, rec %q:\n%s", rep.refused, readOrEmpty(c.f.rec), out)
		}
	})
	t.Run("not logged in, unverified login, unreadable version", func(t *testing.T) {
		for name, tc := range map[string]struct {
			spec      fakeSpec
			want      string
			unverif   bool
			warnCount int
		}{
			"not logged in": {fakeSpec{version: "2.1.325", auth: `{"authMethod":"none"}`, authExit: 1}, "not logged in (run claude to log in)", false, 1},
			"unverified":    {fakeSpec{version: "2.1.325", auth: `?`, authExit: 1}, "login status UNVERIFIED", true, 1},
			"unreadable":    {fakeSpec{version: "banana", auth: `{}`}, "the current version is unreadable", true, 1},
		} {
			c := newCSCheck(t)
			writeFake(t, c.f.bin, "claude", c.f.rec, tc.spec)
			rep, out := runClaudeDoctor(t, c, nil, execFixed)
			if !strings.Contains(out, tc.want) || rep.warnings != tc.warnCount || rep.refused != 0 || strings.Contains(out, "UNVERIFIED") != tc.unverif {
				t.Errorf("%s: warnings %d refused %d:\n%s", name, rep.warnings, rep.refused, out)
			}
		}
	})
	t.Run("under --from-unit the CLI is not run", func(t *testing.T) {
		c := newCSCheck(t)
		rep, out := runClaudeDoctor(t, c, &unitContext{}, execFixed)
		if rep.warnings == 0 || !strings.Contains(out, "UNVERIFIED") || readOrEmpty(c.f.rec) != "" {
			t.Fatalf("rec %q:\n%s", readOrEmpty(c.f.rec), out)
		}
	})
	t.Run("the stat-only account warning", func(t *testing.T) {
		c := newCSCheck(t)
		_ = os.MkdirAll(filepath.Join(c.f.home, ".ssh"), 0o700)
		rep, out := runClaudeDoctor(t, c, nil, execFixed)
		if rep.warnings != 1 || !strings.Contains(out, "this account holds ~/.ssh") {
			t.Fatalf("warnings %d:\n%s", rep.warnings, out)
		}
	})
}
