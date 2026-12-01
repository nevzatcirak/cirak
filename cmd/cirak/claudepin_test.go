//go:build unix

package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/config"
)

// init --update-claude-pin (ADR-021 A1 section 5): re-detect, show, guard, ask, write only the pin keys.

type pinEnv struct {
	*claudeIH
	inflight    int
	inflightErr error
	calls       int
	sock        string
}

// newPinEnv runs `init --yes --claude` once so a real single-user config exists, then returns an environment
// whose service deps read that config.
func newPinEnv(t *testing.T) *pinEnv {
	t.Helper()
	c := newClaudeIH(t, goodSpec())
	if code := c.init(c.yesArgs("--claude")...); code != 0 {
		t.Fatalf("setup init exit %d:\n%s", code, c.all())
	}
	c.out.Reset()
	c.errb.Reset()
	p := &pinEnv{claudeIH: c, sock: "/run/cirak-test/admin.sock"}
	c.extra = func(d *initDeps) {
		d.loadService = p.load
		d.inFlight = func(context.Context, string) (int, error) { p.calls++; return p.inflight, p.inflightErr }
	}
	return p
}

func (p *pinEnv) load(f serveFlags) (serviceConfig, error) {
	file, err := config.Parse([]byte(readF(p.t, p.cfgPath())))
	if err != nil {
		return serviceConfig{}, err
	}
	g := file.EnvForm
	return serviceConfig{Path: p.cfgPath(), AdminSocket: p.sock, ClaudeMode: g("harness.claude.mode"), ClaudeCommand: g("harness.claude.command"),
		ClaudeVersions: g("harness.claude.versions"), ClaudeHome: g("harness.claude.home")}, nil
}

func (p *pinEnv) setClaude(spec fakeSpec) {
	writeFake(p.t, filepath.Dir(p.script), "claude", p.rec, spec)
}

func (p *pinEnv) cfgMap() map[string]any {
	var m map[string]any
	if err := json.Unmarshal([]byte(readF(p.t, p.cfgPath())), &m); err != nil {
		p.t.Fatal(err)
	}
	return m
}

func (p *pinEnv) newVersion() fakeSpec {
	s := goodSpec()
	s.version = "2.1.330 (Claude Code)"
	return s
}

func TestUpdatePinWritesOnlyThePinKeysAfterConfirmation(t *testing.T) {
	p := newPinEnv(t)
	before := p.cfgMap()
	beforeBytes := readF(t, p.cfgPath())
	p.setClaude(p.newVersion())
	if code := p.init("--update-claude-pin", "--yes", "--config", p.cfgPath()); code != 0 {
		t.Fatalf("exit %d:\n%s", code, p.all())
	}
	out := p.out.String()
	for _, want := range []string{"claude code  2.1.325 -> 2.1.330 (" + p.script + " -> " + p.script + ")", "backup: ", "cirak stop", "cirak start"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	after := p.cfgMap()
	claude := after["harness"].(map[string]any)["claude"].(map[string]any)
	if claude["versions"] != "2.1.330" || claude["command"] != p.script {
		t.Fatalf("the pin keys: %v", claude)
	}
	// every other key is byte-for-byte the same value
	delete(claude, "versions")
	delete(claude, "command")
	bclaude := before["harness"].(map[string]any)["claude"].(map[string]any)
	delete(bclaude, "versions")
	delete(bclaude, "command")
	a, _ := json.Marshal(after)
	b, _ := json.Marshal(before)
	if string(a) != string(b) {
		t.Errorf("another key changed:\n%s\n%s", a, b)
	}
	matches, _ := filepath.Glob(p.cfgPath() + ".*")
	if len(matches) != 1 {
		t.Fatalf("one backup of the old config expected, got %v", matches)
	}
	if got, _ := os.ReadFile(matches[0]); string(got) != beforeBytes {
		t.Error("the backup is not the old config")
	}
	if mode(t, p.cfgPath()) != 0o600 {
		t.Error("config mode")
	}
}

func TestUpdatePinAsksAndDefaultsToNo(t *testing.T) {
	cases := []struct {
		name, stdin string
		tty         bool
		wantCode    int
		wantPinned  bool
	}{
		{"n", "n\n", true, 1, false},
		{"empty answer", "\n", true, 1, false},
		{"y", "y\n", true, 0, true},
		{"no terminal and no --yes", "y\n", false, 2, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := newPinEnv(t)
			p.setClaude(p.newVersion())
			p.tty, p.stdin = tc.tty, tc.stdin
			before := readF(t, p.cfgPath())
			code := p.init("--update-claude-pin", "--config", p.cfgPath())
			if code != tc.wantCode {
				t.Fatalf("exit %d, want %d:\n%s", code, tc.wantCode, p.all())
			}
			if tc.tty && !strings.Contains(p.out.String(), "Pin the new version? [y/N] ") {
				t.Errorf("the prompt is missing:\n%s", p.out.String())
			}
			if pinned := readF(t, p.cfgPath()) != before; pinned != tc.wantPinned {
				t.Errorf("config changed = %v, want %v", pinned, tc.wantPinned)
			}
		})
	}
}

func TestUpdatePinHonoursTheRestartGuard(t *testing.T) {
	t.Run("in flight", func(t *testing.T) {
		p := newPinEnv(t)
		p.setClaude(p.newVersion())
		p.inflight = 2
		before := readF(t, p.cfgPath())
		if code := p.init("--update-claude-pin", "--yes", "--config", p.cfgPath()); code == 0 || !strings.Contains(p.errb.String(), "2 execution(s) in flight") || readF(t, p.cfgPath()) != before {
			t.Fatalf("exit %d, the config must not change:\n%s", code, p.all())
		}
		if code := p.init("--update-claude-pin", "--yes", "--force", "--config", p.cfgPath()); code != 0 || !strings.Contains(readF(t, p.cfgPath()), "2.1.330") {
			t.Fatalf("--force overrides the guard (exit %d):\n%s", code, p.all())
		}
	})
	t.Run("answer unobtainable", func(t *testing.T) {
		p := newPinEnv(t)
		p.setClaude(p.newVersion())
		p.inflightErr = errors.New("socket gone")
		before := readF(t, p.cfgPath())
		if code := p.init("--update-claude-pin", "--yes", "--config", p.cfgPath()); code == 0 || readF(t, p.cfgPath()) != before {
			t.Fatalf("exit %d:\n%s", code, p.all())
		}
	})
	t.Run("the guard runs before the question", func(t *testing.T) {
		p := newPinEnv(t)
		p.setClaude(p.newVersion())
		p.inflight, p.tty, p.stdin = 1, true, "y\n"
		if code := p.init("--update-claude-pin", "--config", p.cfgPath()); code == 0 || strings.Contains(p.out.String(), "Pin the new version?") {
			t.Fatalf("a refused guard must not ask (exit %d):\n%s", code, p.all())
		}
	})
}

func TestUpdatePinRefusals(t *testing.T) {
	t.Run("new version unreadable", func(t *testing.T) {
		p := newPinEnv(t)
		s := goodSpec()
		s.version = "banana"
		p.setClaude(s)
		before := readF(t, p.cfgPath())
		if code := p.init("--update-claude-pin", "--yes", "--config", p.cfgPath()); code == 0 || readF(t, p.cfgPath()) != before || !strings.Contains(p.errb.String(), "unreadable") {
			t.Fatalf("exit %d:\n%s", code, p.all())
		}
		if m, _ := filepath.Glob(p.cfgPath() + ".*"); len(m) != 0 || strings.Contains(p.out.String(), "backup:") {
			t.Fatalf("an unreadable version must stop before anything is written (backups %v):\n%s", m, p.all())
		}
	})
	t.Run("untrusted binary is not run and not pinned", func(t *testing.T) {
		p := newPinEnv(t)
		p.setClaude(p.newVersion())
		_ = os.Chmod(p.script, 0o775)
		_ = os.Remove(p.rec)
		before := readF(t, p.cfgPath())
		if code := p.init("--update-claude-pin", "--yes", "--config", p.cfgPath()); code == 0 || readF(t, p.cfgPath()) != before || readOrEmpty(p.rec) != "" {
			t.Fatalf("exit %d:\n%s", code, p.all())
		}
	})
	t.Run("root", func(t *testing.T) {
		p := newPinEnv(t)
		p.setClaude(p.newVersion())
		claudeEffectiveUID = func(int) int { return 0 }
		if code := p.init("--update-claude-pin", "--yes", "--config", p.cfgPath()); code == 0 || !strings.Contains(p.errb.String(), "not offered to root (D44 Q4); nothing to re-pin") {
			t.Fatalf("exit %d:\n%s", code, p.all())
		}
	})
	t.Run("not in single-user mode", func(t *testing.T) {
		p := newPinEnv(t)
		old := p.extra
		p.extra = func(d *initDeps) {
			old(d)
			d.loadService = func(serveFlags) (serviceConfig, error) {
				s, _ := p.load(serveFlags{})
				s.ClaudeMode = ""
				return s, nil
			}
		}
		if code := p.init("--update-claude-pin", "--yes", "--config", p.cfgPath()); code == 0 || !strings.Contains(p.errb.String(), "not single_user") {
			t.Fatalf("exit %d:\n%s", code, p.all())
		}
	})
	t.Run("the pin comes from the environment", func(t *testing.T) {
		p := newPinEnv(t)
		p.setClaude(p.newVersion())
		old := p.extra
		p.extra = func(d *initDeps) {
			old(d)
			d.loadService = func(serveFlags) (serviceConfig, error) {
				s, _ := p.load(serveFlags{})
				s.ClaudeElsewhere = []string{"harness.claude.versions"}
				return s, nil
			}
		}
		before := readF(t, p.cfgPath())
		if code := p.init("--update-claude-pin", "--yes", "--config", p.cfgPath()); code == 0 || readF(t, p.cfgPath()) != before || !strings.Contains(p.errb.String(), "harness.claude.versions") {
			t.Fatalf("exit %d:\n%s", code, p.all())
		}
	})
	t.Run("no config file", func(t *testing.T) {
		p := newPinEnv(t)
		old := p.extra
		p.extra = func(d *initDeps) {
			old(d)
			d.loadService = func(serveFlags) (serviceConfig, error) { return serviceConfig{}, nil }
		}
		if code := p.init("--update-claude-pin", "--yes"); code == 0 {
			t.Fatalf("exit %d:\n%s", code, p.all())
		}
	})
}

func TestUpdatePinSameVersionAndDowngrade(t *testing.T) {
	p := newPinEnv(t)
	before := readF(t, p.cfgPath())
	if code := p.init("--update-claude-pin", "--yes", "--config", p.cfgPath()); code != 0 || !strings.Contains(p.out.String(), "already pinned") || readF(t, p.cfgPath()) != before {
		t.Fatalf("an unchanged pin writes nothing (exit %d):\n%s", code, p.all())
	}
	if m, _ := filepath.Glob(p.cfgPath() + ".*"); len(m) != 0 {
		t.Errorf("no backup for a no-op: %v", m)
	}
	s := goodSpec()
	s.version = "2.0.9"
	p.setClaude(s)
	p.out.Reset()
	if code := p.init("--update-claude-pin", "--yes", "--config", p.cfgPath()); code != 0 || !strings.Contains(p.out.String(), "2.1.325 -> 2.0.9") || !strings.Contains(p.out.String(), "downgrade") {
		t.Fatalf("the direction is shown (exit %d):\n%s", code, p.all())
	}
}

func TestUpdatePinRollsBackAConfigThatNoLongerChecks(t *testing.T) {
	p := newPinEnv(t)
	p.setClaude(p.newVersion())
	old := generatedConfigCheck
	generatedConfigCheck = func(rep *report, f serveFlags, g func(string) string, e []string, uid int, pe bool) {
		rep.refuse("forced refusal")
	}
	t.Cleanup(func() { generatedConfigCheck = old })
	before := readF(t, p.cfgPath())
	if code := p.init("--update-claude-pin", "--yes", "--config", p.cfgPath()); code == 0 || readF(t, p.cfgPath()) != before {
		t.Fatalf("a result that does not check is restored (exit %d):\n%s", code, p.all())
	}
}
