package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// R676-FIX-3 (#685, maintainer finding R2-9): a config that changed after the service started is never silently
// ignored: `start` refuses (and names `cirak restart`), `status` says so, and `cirak restart` applies it through the
// restart guard. Fakes only: the runner, the in-flight probe, the dial and temp files.

func r685Harness(t *testing.T) *serviceHarness {
	t.Helper()
	h := newServiceHarness(t)
	markedUserUnit(t, h)
	h.cfg.AdminSocket = filepath.Join(h.base, "admin.sock")
	if err := os.WriteFile(h.cfg.Path, []byte(`{"server":{"listen":"127.0.0.1:8080"}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return h
}

func r685Edit(t *testing.T, h *serviceHarness, body string) {
	t.Helper()
	if err := os.WriteFile(h.cfg.Path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

const r685Active = "systemctl --user is-active cirak.service"

func r685Started(t *testing.T, h *serviceHarness) {
	t.Helper()
	h.runner.output[r685Active] = "inactive\n"
	h.runner.errs[r685Active] = errors.New("exit status 3")
	if code := runService("start", nil, h.deps()); code != 0 {
		t.Fatalf("first start: %s", h.all())
	}
	delete(h.runner.errs, r685Active)
	h.runner.output[r685Active] = "active\n"
	h.runner.calls = nil
	h.out.Reset()
	h.errb.Reset()
}

// ---- item 1: start on a running service whose config changed ----

func TestR685StartOnARunningServiceWithAChangedConfigRefusesAndNamesRestart(t *testing.T) {
	h := r685Harness(t)
	r685Started(t, h)
	r685Edit(t, h, `{"server":{"listen":"172.18.0.1:8444"}}`+"\n")
	if code := runService("start", nil, h.deps()); code == 0 {
		t.Fatalf("start went on over a stale running service:\n%s", h.all())
	}
	if h.runner.has("run", "systemctl", "--user", "enable", "--now", "cirak.service") {
		t.Error("enable --now ran on the already-running unit")
	}
	if !strings.Contains(h.errb.String(), "cirak restart") || !strings.Contains(h.errb.String(), "older config") {
		t.Errorf("the refusal does not name `cirak restart`:\n%s", h.errb.String())
	}
}

func TestR685StartOnARunningServiceWithTheSameConfigIsStillIdempotent(t *testing.T) {
	h := r685Harness(t)
	r685Started(t, h)
	if code := runService("start", nil, h.deps()); code != 0 {
		t.Fatalf("start of an up-to-date running service: exit %d\n%s", code, h.all())
	}
	if !h.runner.has("run", "systemctl", "--user", "enable", "--now", "cirak.service") {
		t.Errorf("no enable --now: %+v", h.runner.calls)
	}
}

func TestR685WithNoRecordOfTheStartTheOldBehaviourStaysAndNothingIsClaimed(t *testing.T) {
	h := r685Harness(t)
	h.runner.output[r685Active] = "active\n"
	if code := runService("start", nil, h.deps()); code != 0 {
		t.Fatalf("exit %d\n%s", code, h.all())
	}
	if err := runService("status", nil, h.deps()); err != 0 {
		t.Fatalf("status: %s", h.all())
	}
	if !strings.Contains(h.out.String(), "applied: unknown") || strings.Contains(h.out.String(), "applied: yes") {
		t.Errorf("a service started before the record must be reported unknown, never yes:\n%s", h.out.String())
	}
}

func TestR685NeverActsOnAnUnmarkedUnit(t *testing.T) {
	h := newServiceHarness(t)
	unit := filepath.Join(h.home, ".config", "systemd", "user", "cirak.service")
	if err := os.MkdirAll(filepath.Dir(unit), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(unit, []byte("[Unit]\nDescription=someone else\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	h.runner.output[r685Active] = "active\n"
	for _, sub := range []string{"restart"} {
		runService(sub, []string{"--force"}, h.deps())
	}
	for _, c := range h.runner.calls {
		if c.kind == "run" || strings.Contains(strings.Join(c.args, " "), "is-active") {
			t.Fatalf("restart acted on a unit cirak did not write: %+v", c)
		}
	}
}

// ---- item 2: status says when the running process does not use the current config ----

func TestR685StatusReportsAStaleConfigAndWhetherTheListenAddressIsListening(t *testing.T) {
	h := r685Harness(t)
	r685Started(t, h)
	d := h.deps()
	var dialed []string
	d.dial = func(addr string) error {
		dialed = append(dialed, addr)
		return errors.New("connection refused")
	}
	if code := runService("status", nil, d); code != 0 {
		t.Fatalf("status: %s", h.all())
	}
	out := h.out.String()
	if !strings.Contains(out, "applied: yes") || !strings.Contains(out, "running: yes") {
		t.Errorf("an up-to-date service:\n%s", out)
	}
	if !strings.Contains(out, "listening: no (nothing answers on 127.0.0.1:8080)") || len(dialed) != 1 || dialed[0] != "127.0.0.1:8080" {
		t.Errorf("the listen probe: %q (dialed %v)\n%s", out, dialed, out)
	}
	h.out.Reset()
	r685Edit(t, h, `{"server":{"listen":"172.18.0.1:8444"}}`+"\n")
	h.cfg.Listen = "172.18.0.1:8444" // what the production loader reads from the file now
	d = h.deps()
	d.dial = func(string) error { return nil }
	runService("status", nil, d)
	out = h.out.String()
	if !strings.Contains(out, "applied: no") || !strings.Contains(out, "cirak restart") {
		t.Errorf("a stale service is not reported:\n%s", out)
	}
	if !strings.Contains(out, "listen: 172.18.0.1:8444") {
		t.Errorf("status no longer shows the configured listen address:\n%s", out)
	}
}

func TestR685StatusDoesNotProbeAServiceThatIsNotRunning(t *testing.T) {
	h := r685Harness(t)
	h.runner.output[r685Active] = "inactive\n"
	h.runner.errs[r685Active] = errors.New("exit status 3")
	d := h.deps()
	d.dial = func(string) error { t.Error("dialled although the service is not running"); return nil }
	runService("status", nil, d)
	if strings.Contains(h.out.String(), "applied:") || strings.Contains(h.out.String(), "listening:") {
		t.Errorf("apply/listen lines for a service that is not running:\n%s", h.out.String())
	}
}

func TestR685TheListenProbeDialsLoopbackForAWildcardAddress(t *testing.T) {
	for in, want := range map[string]string{"0.0.0.0:8080": "127.0.0.1:8080", ":8080": "127.0.0.1:8080", "[::]:8080": "[::1]:8080", "172.18.0.1:8444": "172.18.0.1:8444", "127.0.0.1:9": "127.0.0.1:9"} {
		if got := probeAddress(in); got != want {
			t.Errorf("probeAddress(%q) = %q, want %q", in, got, want)
		}
	}
}

// ---- item 3: cirak restart ----

func TestR685RestartStopsThroughTheGuardThenStartsAndRecordsTheNewConfig(t *testing.T) {
	h := r685Harness(t)
	r685Started(t, h)
	r685Edit(t, h, `{"server":{"listen":"172.18.0.1:8444"}}`+"\n")
	h.probeN = 0
	if code := runService("restart", nil, h.deps()); code != 0 {
		t.Fatalf("restart: exit %d\n%s", code, h.all())
	}
	stop, start := -1, -1
	for i, c := range h.runner.calls {
		if c.kind == "run" && strings.Join(c.args, " ") == "--user stop cirak.service" {
			stop = i
		}
		if c.kind == "run" && strings.Join(c.args, " ") == "--user enable --now cirak.service" {
			start = i
		}
	}
	if stop < 0 || start < 0 || stop > start {
		t.Errorf("restart is not stop then start: %+v", h.runner.calls)
	}
	if h.probeCall == 0 {
		t.Error("the restart guard was not asked")
	}
	h.out.Reset()
	d := h.deps()
	d.dial = func(string) error { return nil }
	runService("status", nil, d)
	if !strings.Contains(h.out.String(), "applied: yes") {
		t.Errorf("after a restart the new config is applied:\n%s", h.out.String())
	}
}

func TestR685RestartIsRefusedWhileAnExecutionIsInFlightUnlessForced(t *testing.T) {
	for name, set := range map[string]func(h *serviceHarness){
		"in flight": func(h *serviceHarness) { h.probeN = 2 },
		"unknown":   func(h *serviceHarness) { h.probeErr = errors.New("socket gone") },
		"no socket": func(h *serviceHarness) { h.cfg.AdminSocket = "" },
	} {
		t.Run(name, func(t *testing.T) {
			h := r685Harness(t)
			r685Started(t, h)
			set(h)
			if code := runService("restart", nil, h.deps()); code == 0 {
				t.Fatalf("restart ignored the guard:\n%s", h.all())
			}
			if h.runner.has("run", "systemctl", "--user", "stop", "cirak.service") || h.runner.has("run", "systemctl", "--user", "enable", "--now", "cirak.service") {
				t.Errorf("a refused restart touched the service: %+v", h.runner.calls)
			}
			if !strings.Contains(h.errb.String(), "--force") {
				t.Errorf("the refusal does not name --force: %s", h.errb.String())
			}
			// --force overrides
			if code := runService("restart", []string{"--force"}, h.deps()); code != 0 {
				t.Fatalf("restart --force: %s", h.all())
			}
			if !h.runner.has("run", "systemctl", "--user", "stop", "cirak.service") {
				t.Errorf("--force did not stop: %+v", h.runner.calls)
			}
		})
	}
}

func TestR685RestartOfAServiceThatIsNotRunningJustStartsIt(t *testing.T) {
	h := r685Harness(t)
	h.runner.output[r685Active] = "inactive\n"
	h.runner.errs[r685Active] = errors.New("exit status 3")
	if code := runService("restart", nil, h.deps()); code != 0 {
		t.Fatalf("exit %d\n%s", code, h.all())
	}
	if h.runner.has("run", "systemctl", "--user", "stop", "cirak.service") {
		t.Error("stopped a service that was not running")
	}
	if !h.runner.has("run", "systemctl", "--user", "enable", "--now", "cirak.service") {
		t.Errorf("no start: %+v", h.runner.calls)
	}
}

func TestR685RestartInRootSystemScopeAndOnLaunchd(t *testing.T) {
	t.Run("root system unit", func(t *testing.T) {
		h := newServiceHarness(t)
		sysDir, _ := d40Dirs(t, h)
		noUserManager(h)
		h.uid = 0
		h.cfg.AdminSocket = filepath.Join(h.base, "admin.sock")
		if err := os.WriteFile(h.cfg.Path, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if code := runService("start", nil, h.deps()); code != 0 {
			t.Fatalf("start: %s", h.all())
		}
		if _, err := os.Stat(filepath.Join(sysDir, "cirak-root.service")); err != nil {
			t.Fatal(err)
		}
		h.runner.output["systemctl is-active cirak-root.service"] = "active\n"
		h.runner.calls = nil
		if code := runService("restart", nil, h.deps()); code != 0 {
			t.Fatalf("restart: %s", h.all())
		}
		if !h.runner.has("run", "systemctl", "stop", "cirak-root.service") || !h.runner.has("run", "systemctl", "enable", "--now", "cirak-root.service") {
			t.Errorf("root's own unit was not restarted: %+v", h.runner.calls)
		}
	})
	t.Run("launchd agent", func(t *testing.T) {
		h := newServiceHarness(t)
		h.goos = "darwin"
		h.cfg.AdminSocket = filepath.Join(h.base, "admin.sock")
		if err := os.WriteFile(h.cfg.Path, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if code := runService("start", nil, h.deps()); code != 0 {
			t.Fatalf("start: %s", h.all())
		}
		h.runner.calls = nil
		if code := runService("restart", nil, h.deps()); code != 0 {
			t.Fatalf("restart: %s", h.all())
		}
		target := "gui/1000/" + agentLabel
		if !h.runner.has("run", "launchctl", "bootout", target) || !h.runner.has("run", "launchctl", "bootstrap", "gui/1000", filepath.Join(h.home, "Library", "LaunchAgents", agentLabel+".plist")) {
			t.Errorf("the agent was not restarted: %+v", h.runner.calls)
		}
	})
}

func TestR685RestartWithNoConfigIsTheOneLineAndRestartIsListedAndDispatched(t *testing.T) {
	h := newServiceHarness(t)
	h.cfg.Path = ""
	if code := runService("restart", nil, h.deps()); code == 0 || strings.TrimSpace(h.all()) != noConfigWant {
		t.Fatalf("exit %d, printed %q", code, h.all())
	}
	listed := false
	for _, c := range commandHelp {
		listed = listed || c.name == "restart"
	}
	if !listed {
		t.Error("restart is not in the command list")
	}
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(src), `"restart"`) {
		t.Error("main.go does not dispatch restart")
	}
}

// ---- item 4: init --force over a running service prints the next step ----

func TestR685InitForceOverAnExistingConfigPrintsTheRestartStep(t *testing.T) {
	h := newIH(t)
	p := h.cfgPathDefault()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(`{"server":{"listen":"127.0.0.1:8080"}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := h.init(h.yesArgs("--config", p, "--force")...); code != 0 {
		t.Fatalf("exit %d\n%s", code, h.all())
	}
	if !strings.Contains(h.out.String(), "cirak restart") || !strings.Contains(h.out.String(), "already running") {
		t.Errorf("no restart step after replacing a config:\n%s", h.out.String())
	}
	// a first init (nothing replaced) does not talk about a restart
	h2 := newIH(t)
	if code := h2.init(h2.yesArgs()...); code != 0 {
		t.Fatalf("exit %d\n%s", code, h2.all())
	}
	if strings.Contains(h2.out.String(), "cirak restart") {
		t.Errorf("a first init mentions restart:\n%s", h2.out.String())
	}
}

func TestR685ARecordOfAnotherConfigFileIsNeverComparedWithThisOne(t *testing.T) {
	h := r685Harness(t)
	r685Started(t, h)
	other := filepath.Join(h.base, "other.json")
	if err := os.WriteFile(other, []byte(`{"server":{"listen":"127.0.0.1:9999"}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.cfg.Path = other // the record names the first file: it says nothing about this one
	if code := runService("start", nil, h.deps()); code != 0 {
		t.Fatalf("start over a record of another config must not be refused: %s", h.all())
	}
	h.out.Reset()
	runService("status", nil, h.deps())
	if !strings.Contains(h.out.String(), "applied: unknown") {
		t.Errorf("a record of another config file was compared:\n%s", h.out.String())
	}
}
