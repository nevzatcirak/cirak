package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/config"
)

// ADR-029 slice S5 (section 2 D, F row S5): `cirak token rotate`. Fakes only: a fake service runner, a fake in-flight
// probe, temp directories, a fixed clock and a fixed random source.

var rotNow = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

const oldTokenText = "OLDTOKEN-old-token-old-token-old-token-old-token-old-token-old-1"

type rotHarness struct {
	*serviceHarness
	tokenDir string
	oldPath  string
	rand     []byte
}

func newRotHarness(t *testing.T) *rotHarness {
	t.Helper()
	h := &rotHarness{serviceHarness: newServiceHarness(t)}
	markedUserUnit(t, h.serviceHarness) // the service the restart path acts on is cirak's own (R672-FIX-1)
	h.tokenDir = filepath.Join(h.base, "cfg")
	if err := os.MkdirAll(h.tokenDir, 0o700); err != nil {
		t.Fatal(err)
	}
	h.oldPath = filepath.Join(h.tokenDir, "token")
	if err := os.WriteFile(h.oldPath, []byte(oldTokenText+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.cfg.Path = filepath.Join(h.tokenDir, "config.json")
	h.cfg.TokenFile = h.oldPath
	h.cfg.TokenExpires = "2026-12-01T00:00:00Z"
	h.cfg.TokenMaxLifetime = "168h"
	h.cfg.AdminSocket = filepath.Join(h.base, "admin.sock")
	h.writeConfig(map[string]any{
		"server":  map[string]any{"listen": "127.0.0.1:8080"},
		"token":   map[string]any{"file": h.oldPath, "expires": h.cfg.TokenExpires},
		"harness": map[string]any{"opencode": map[string]any{"url": "http://127.0.0.1:4096"}},
		"acl":     map[string]any{"roots": []string{"/srv/demo"}},
		"writer":  map[string]any{"lock_dir": filepath.Join(h.base, "locks")},
		"limits":  map[string]any{"token_max_lifetime": "168h"},
	})
	h.rand = make([]byte, 512)
	for i := range h.rand {
		h.rand[i] = byte(i*13 + 5)
	}
	return h
}

func (h *rotHarness) writeConfig(m map[string]any) {
	h.t.Helper()
	b, _ := json.MarshalIndent(m, "", "  ")
	if err := os.WriteFile(h.cfg.Path, append(b, '\n'), 0o600); err != nil {
		h.t.Fatal(err)
	}
}

func (h *rotHarness) deps2() tokenDeps {
	return tokenDeps{serviceDeps: h.deps(), now: func() time.Time { return rotNow }, random: bytes.NewReader(h.rand)}
}

func (h *rotHarness) rotate(args ...string) int {
	h.t.Helper()
	return runToken(append([]string{"rotate"}, args...), h.deps2())
}

func (h *rotHarness) all() string { return h.out.String() + h.errb.String() }

func (h *rotHarness) tokenFiles() []string {
	ents, _ := os.ReadDir(h.tokenDir)
	var out []string
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), "token") {
			out = append(out, e.Name())
		}
	}
	return out
}

func (h *rotHarness) newTokenPath() string {
	for _, n := range h.tokenFiles() {
		if n != "token" {
			return filepath.Join(h.tokenDir, n)
		}
	}
	return ""
}

func (h *rotHarness) configToken() (file, expires string) {
	h.t.Helper()
	var m map[string]map[string]any
	if err := json.Unmarshal([]byte(readF(h.t, h.cfg.Path)), &m); err != nil {
		h.t.Fatal(err)
	}
	f, _ := m["token"]["file"].(string)
	e, _ := m["token"]["expires"].(string)
	return f, e
}

func (h *rotHarness) activeService() {
	h.runner.output["systemctl --user show-environment"] = "A=b\n"
	h.runner.output["systemctl --user is-active cirak.service"] = "active\n"
}

var base64urlTok = regexp.MustCompile(`^[A-Za-z0-9_-]{64}$`)

// ---- the rotation itself ----

func TestS5RotateWritesANewFileAndLeavesTheOldOneUntouched(t *testing.T) {
	h := newRotHarness(t)
	oldInfo, _ := os.Lstat(h.oldPath)
	if code := h.rotate(); code != 0 {
		t.Fatalf("exit %d: %s", code, h.all())
	}
	np := h.newTokenPath()
	if np == "" || np == h.oldPath {
		t.Fatalf("no new token file next to the old one: %v", h.tokenFiles())
	}
	if filepath.Dir(np) != h.tokenDir || mode(t, np) != 0o600 {
		t.Errorf("the new file must be next to the old one with mode 0600: %s %v", np, mode(t, np))
	}
	if tok := strings.TrimSpace(readF(t, np)); !base64urlTok.MatchString(tok) || tok == oldTokenText {
		t.Errorf("the new token is not a fresh 64-character token: %q", tok)
	}
	// the old file: same bytes, same mode, same modification time (it was never opened for writing)
	if readF(t, h.oldPath) != oldTokenText+"\n" || mode(t, h.oldPath) != 0o600 {
		t.Error("the old token file changed")
	}
	if newInfo, _ := os.Lstat(h.oldPath); !newInfo.ModTime().Equal(oldInfo.ModTime()) {
		t.Error("the old token file was touched")
	}
	// the config points at the new file with the 168 h deadline
	f, e := h.configToken()
	if f != np || e != rotNow.Add(168*time.Hour).Format(time.RFC3339) {
		t.Errorf("config token.file/expires: %q %q (want %q and %s)", f, e, np, rotNow.Add(168*time.Hour).Format(time.RFC3339))
	}
	if _, err := config.Parse([]byte(readF(t, h.cfg.Path))); err != nil {
		t.Errorf("the rewritten config does not parse: %v", err)
	}
	// a backup of the old config exists and still names the old token
	var backups []string
	ents, _ := os.ReadDir(h.tokenDir)
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), "config.json.bak-") {
			backups = append(backups, e.Name())
		}
	}
	if len(backups) != 1 || !strings.Contains(readF(t, filepath.Join(h.tokenDir, backups[0])), h.oldPath) {
		t.Errorf("expected one config backup naming the old token file: %v", backups)
	}
}

func TestS5RotateNeverPrintsAnyToken(t *testing.T) {
	h := newRotHarness(t)
	if code := h.rotate(); code != 0 {
		t.Fatalf("exit %d: %s", code, h.all())
	}
	newTok := strings.TrimSpace(readF(t, h.newTokenPath()))
	for _, secret := range []string{newTok, oldTokenText, newTok[:24], newTok[len(newTok)-24:]} {
		if strings.Contains(h.all(), secret) {
			t.Fatalf("a token (or a long part of one) reached the output: %s", h.all())
		}
	}
	// the new file's path is named, so the operator knows where it is
	if !strings.Contains(h.out.String(), h.newTokenPath()) {
		t.Errorf("the new token path is not named: %s", h.out.String())
	}
}

func TestS5RotateNeverWritesTheOldPathEvenIfTheNameCollides(t *testing.T) {
	h := newRotHarness(t)
	// the first candidate name already exists: it must never be overwritten
	first := filepath.Join(h.tokenDir, "token-"+stamp(rotNow))
	if err := os.WriteFile(first, []byte("PRE-EXISTING\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := h.rotate(); code != 0 {
		t.Fatalf("exit %d: %s", code, h.all())
	}
	if readF(t, first) != "PRE-EXISTING\n" {
		t.Error("an existing file was overwritten")
	}
	f, _ := h.configToken()
	if f == first || f == h.oldPath {
		t.Errorf("the config points at an old or existing file: %s", f)
	}
	if readF(t, f) == "" || strings.TrimSpace(readF(t, f)) == oldTokenText {
		t.Error("the new file is empty or holds the old token")
	}
}

func TestS5RotateTellsWhatRotationCosts(t *testing.T) {
	h := newRotHarness(t)
	if code := h.rotate(); code != 0 {
		t.Fatalf("exit %d: %s", code, h.all())
	}
	for _, want := range []string{"next Bridge restart", "remove the connector", "old token", "cirak stop"} {
		if !strings.Contains(h.out.String(), want) {
			t.Errorf("the cost text lacks %q:\n%s", want, h.out.String())
		}
	}
}

func TestS5RotateExpiryIsBoundedByTheTokenLifetime(t *testing.T) {
	for _, c := range []struct{ max, want string }{{"24h", "24h"}, {"168h", "168h"}, {"720h", "168h"}} {
		h := newRotHarness(t)
		h.cfg.TokenMaxLifetime = c.max
		if code := h.rotate(); code != 0 {
			t.Fatalf("%s: exit %d: %s", c.max, code, h.all())
		}
		_, e := h.configToken()
		d, _ := time.ParseDuration(c.want)
		if e != rotNow.Add(d).Format(time.RFC3339) {
			t.Errorf("max %s: expires %s, want now+%s", c.max, e, c.want)
		}
	}
}

func TestS5RotateKeepsEveryOtherConfigKey(t *testing.T) {
	h := newRotHarness(t)
	before := readF(t, h.cfg.Path)
	if code := h.rotate(); code != 0 {
		t.Fatalf("exit %d: %s", code, h.all())
	}
	var b, a map[string]any
	_ = json.Unmarshal([]byte(before), &b)
	_ = json.Unmarshal([]byte(readF(t, h.cfg.Path)), &a)
	delete(b, "token")
	delete(a, "token")
	bj, _ := json.Marshal(b)
	aj, _ := json.Marshal(a)
	if string(bj) != string(aj) {
		t.Errorf("another key changed:\n before %s\n after  %s", bj, aj)
	}
}

// ---- refusals: nothing written ----

func TestS5RotateRefusesWhatItCannotDoSafely(t *testing.T) {
	cases := map[string]func(h *rotHarness){
		"no config file":          func(h *rotHarness) { h.cfg.Path = "" },
		"a systemd credential":    func(h *rotHarness) { h.cfg.TokenCredential = true },
		"no token file in config": func(h *rotHarness) { h.cfg.TokenFile = "" },
		"a group-writable token directory": func(h *rotHarness) {
			if err := os.Chmod(h.tokenDir, 0o770); err != nil {
				h.t.Fatal(err)
			}
		},
		"a relative token path":              func(h *rotHarness) { h.cfg.TokenFile = "token" },
		"token.file from the environment":    func(h *rotHarness) { h.cfg.TokenElsewhere = []string{"token.file"} },
		"token.expires from the environment": func(h *rotHarness) { h.cfg.TokenElsewhere = []string{"token.expires"} },
	}
	for name, mod := range cases {
		t.Run(name, func(t *testing.T) {
			h := newRotHarness(t)
			mod(h)
			cfgBefore := ""
			if h.cfg.Path != "" {
				cfgBefore = readF(t, h.cfg.Path)
			}
			files := strings.Join(h.tokenFiles(), ",")
			if code := h.rotate(); code != 1 {
				t.Fatalf("exit %d: %s", code, h.all())
			}
			if h.cfg.Path != "" && readF(t, h.cfg.Path) != cfgBefore {
				t.Error("the config changed")
			}
			if strings.Join(h.tokenFiles(), ",") != files {
				t.Errorf("a token file appeared: %v", h.tokenFiles())
			}
		})
	}
}

func TestS5RotateFailureLeavesNothingBehind(t *testing.T) {
	h := newRotHarness(t)
	// the config cannot be replaced (it is a symlink): the new token file must not stay
	real := h.cfg.Path + ".real"
	if err := os.Rename(h.cfg.Path, real); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, h.cfg.Path); err != nil {
		t.Fatal(err)
	}
	if code := h.rotate(); code != 1 {
		t.Fatalf("exit %d: %s", code, h.all())
	}
	if got := h.tokenFiles(); len(got) != 1 || got[0] != "token" {
		t.Errorf("a new token file stayed after a failed rotation: %v", got)
	}
	if readF(t, h.oldPath) != oldTokenText+"\n" {
		t.Error("the old token changed")
	}
}

func TestS5TokenUsage(t *testing.T) {
	for _, args := range [][]string{nil, {"bogus"}, {"rotate", "extra"}, {"rotate", "--bogus"}} {
		h := newRotHarness(t)
		if code := runToken(args, h.deps2()); code != 2 {
			t.Errorf("%v: exit %d, want 2: %s", args, code, h.all())
		}
	}
}

// ---- the restart guard ----

func TestS5RestartIsBlockedByTheGuardWhileAnExecutionIsInFlight(t *testing.T) {
	h := newRotHarness(t)
	h.activeService()
	h.probeN = 2
	cfgBefore := readF(t, h.cfg.Path)
	if code := h.rotate("--restart"); code != 1 || !strings.Contains(h.errb.String(), "in flight") {
		t.Fatalf("exit %d: %s", code, h.all())
	}
	if readF(t, h.cfg.Path) != cfgBefore || len(h.tokenFiles()) != 1 {
		t.Error("something was written although the restart is refused")
	}
	for _, c := range h.runner.calls {
		if c.kind == "run" {
			t.Errorf("a service command ran: %+v", c)
		}
	}
}

func TestS5RestartIsBlockedWhenTheAnswerCannotBeObtained(t *testing.T) {
	h := newRotHarness(t)
	h.activeService()
	h.probeErr = os.ErrNotExist
	if code := h.rotate("--restart"); code != 1 || !strings.Contains(h.errb.String(), "cannot determine") {
		t.Fatalf("exit %d: %s", code, h.all())
	}
	if len(h.tokenFiles()) != 1 {
		t.Error("a token file was written")
	}
	h2 := newRotHarness(t)
	h2.activeService()
	h2.cfg.AdminSocket = "" // the default setup: no admin socket
	if code := h2.rotate("--restart"); code != 1 || !strings.Contains(h2.errb.String(), "cannot determine") {
		t.Fatalf("no admin socket: exit %d: %s", code, h2.all())
	}
}

func TestS5ForceRestartsAfterWritingWithFixedArgv(t *testing.T) {
	h := newRotHarness(t)
	h.activeService()
	h.probeN = 2
	if code := h.rotate("--restart", "--force"); code != 0 {
		t.Fatalf("exit %d: %s", code, h.all())
	}
	if !h.runner.has("run", "systemctl", "--user", "stop", "cirak.service") {
		t.Errorf("the service was not stopped: %+v", h.runner.calls)
	}
	if !h.runner.has("run", "systemctl", "--user", "enable", "--now", "cirak.service") {
		t.Errorf("the service was not started: %+v", h.runner.calls)
	}
	if hasShell(h.runner.calls) {
		t.Error("a shell was used")
	}
	stopAt, startAt := -1, -1
	for i, c := range h.runner.calls {
		if c.kind == "run" && len(c.args) > 1 && c.args[1] == "stop" {
			stopAt = i
		}
		if c.kind == "run" && len(c.args) > 1 && c.args[1] == "enable" {
			startAt = i
		}
	}
	if stopAt < 0 || startAt < 0 || stopAt > startAt {
		t.Errorf("stop must come before start: %+v", h.runner.calls)
	}
	if len(h.tokenFiles()) != 2 {
		t.Errorf("the rotation was not written: %v", h.tokenFiles())
	}
	if !strings.Contains(h.out.String(), "remove the connector") {
		t.Error("the restart must still tell the connector must be added again")
	}
}

func TestS5NoRestartFlagNeverRunsAServiceCommand(t *testing.T) {
	h := newRotHarness(t)
	h.activeService()
	h.probeN = 5 // in flight, but nothing is restarted, so the guard is not the point
	if code := h.rotate(); code != 0 {
		t.Fatalf("exit %d: %s", code, h.all())
	}
	for _, c := range h.runner.calls {
		if c.kind == "run" {
			t.Errorf("a service command ran without --restart: %+v", c)
		}
	}
	if !strings.Contains(h.out.String(), "cirak stop") {
		t.Errorf("the restart command is not named: %s", h.out.String())
	}
}

func TestS5InteractiveAnswerDecidesTheRestart(t *testing.T) {
	for _, c := range []struct {
		answer  string
		restart bool
	}{{"n\n", false}, {"\n", false}, {"y\n", true}, {"yes\n", true}} {
		h := newRotHarness(t)
		h.activeService()
		h.isTTY = true
		h.stdin = c.answer
		if code := h.rotate(); code != 0 {
			t.Fatalf("%q: exit %d: %s", c.answer, code, h.all())
		}
		if got := h.runner.has("run", "systemctl", "--user", "stop", "cirak.service"); got != c.restart {
			t.Errorf("%q: stopped=%v, want %v", c.answer, got, c.restart)
		}
	}
	// the guard still applies to a yes
	h := newRotHarness(t)
	h.activeService()
	h.isTTY = true
	h.stdin = "y\n"
	h.probeN = 1
	if code := h.rotate(); code != 1 || len(h.tokenFiles()) != 1 {
		t.Fatalf("a yes while an execution is in flight: exit %d files %v: %s", code, h.tokenFiles(), h.all())
	}
}

func TestS5InactiveServiceNeedsNoGuardAndNoStop(t *testing.T) {
	h := newRotHarness(t)
	h.runner.output["systemctl --user show-environment"] = "A=b\n"
	h.runner.output["systemctl --user is-active cirak.service"] = "inactive\n"
	h.cfg.AdminSocket = ""
	if code := h.rotate("--restart"); code != 0 {
		t.Fatalf("exit %d: %s", code, h.all())
	}
	// task #1491: --restart on a stopped service starts it (no stop, no guard: nothing is running); the old "nothing to restart" is gone
	for _, c := range h.runner.calls {
		if c.kind == "run" && len(c.args) > 1 && c.args[1] == "stop" {
			t.Errorf("a stop ran for an inactive service: %+v", c)
		}
	}
	if !strings.Contains(h.out.String(), "not running") {
		t.Errorf("the output must say the service is not running: %s", h.out.String())
	}
}
