package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/admin"
	"github.com/nevzatcirak/cirak/internal/execution"
)

// S3 acceptance harness: a fake runner records the exact argv, nothing here
// touches systemd, launchd, the real home or a real service.

type serviceCall struct {
	kind string // "run" or "output"
	name string
	args []string
}

type fakeServiceRunner struct {
	calls  []serviceCall
	output map[string]string
	errs   map[string]error
}

func (f *fakeServiceRunner) key(name string, args []string) string {
	return name + " " + strings.Join(args, " ")
}

func (f *fakeServiceRunner) Run(_ context.Context, name string, args ...string) error {
	f.calls = append(f.calls, serviceCall{kind: "run", name: name, args: append([]string(nil), args...)})
	return f.errs[f.key(name, args)]
}

func (f *fakeServiceRunner) Output(_ context.Context, name string, args ...string) ([]byte, error) {
	f.calls = append(f.calls, serviceCall{kind: "output", name: name, args: append([]string(nil), args...)})
	if err := f.errs[f.key(name, args)]; err != nil {
		return []byte(f.output[f.key(name, args)]), err
	}
	return []byte(f.output[f.key(name, args)]), nil
}

func (f *fakeServiceRunner) has(kind, name string, args ...string) bool {
	for _, c := range f.calls {
		if c.kind != kind || c.name != name {
			continue
		}
		if strings.Join(c.args, "\x00") == strings.Join(args, "\x00") {
			return true
		}
	}
	return false
}

type serviceHarness struct {
	t       *testing.T
	base    string
	home    string
	exe     string
	out     bytes.Buffer
	errb    bytes.Buffer
	runner  *fakeServiceRunner
	cfg     serviceConfig
	loadErr error

	probeN    int
	probeErr  error
	probeCall int
	// probeUnres is the list of unresolved executions whose child is gone that the admin status carries (R4-INFLIGHT)
	probeUnres []execution.UnresolvedRun
	// probeRuns is the bounded list of in-flight runs the admin status carries (#3211)
	probeRuns []execution.InFlightRun

	execArgv []string
	execEnv  []string
	execErr  error

	uid      int
	userName string // the account name serviceDeps.userName carries; "" unless a test sets it
	goos     string
	stdin    string
	isTTY    bool
	env      map[string]string
	// procExe is /proc/<pid>/exe of the fake units (task #1099)
	procExe map[int]string
	// procNet is the fake /proc/net table reader (ADR-038 Q6 c); nil: not asked
	procNet func(string) ([]byte, error)
}

func newServiceHarness(t *testing.T) *serviceHarness {
	t.Helper()
	base := t.TempDir()
	home := filepath.Join(base, "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(base, "cirak")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return &serviceHarness{
		t: t, base: base, home: home, exe: exe,
		runner: &fakeServiceRunner{output: map[string]string{}, errs: map[string]error{}},
		cfg: serviceConfig{
			Path:   filepath.Join(base, "config.json"),
			Listen: "127.0.0.1:8080",
		},
		// A test runs as a normal user: the production uid here is often 0 (the
		// harness user), and the root-refusal test sets 0 explicitly.
		uid: 1000, goos: "linux", isTTY: true, env: map[string]string{},
	}
}

func (h *serviceHarness) deps() serviceDeps {
	return serviceDeps{
		goos:       h.goos,
		uid:        h.uid,
		userName:   h.userName,
		getenv:     func(k string) string { return h.env[k] },
		home:       func() (string, error) { return h.home, nil },
		executable: func() (string, error) { return h.exe, nil },
		stdin:      strings.NewReader(h.stdin),
		stdout:     &h.out,
		stderr:     &h.errb,
		isTTY:      h.isTTY,
		runner:     h.runner,
		exec: func(argv0 string, argv, env []string) error {
			h.execArgv, h.execEnv = append([]string(nil), argv...), append([]string(nil), env...)
			return h.execErr
		},
		load:    func(serveFlags) (serviceConfig, error) { return h.cfg, h.loadErr },
		procNet: h.procNet,
		procExe: func(pid int) (string, error) {
			if e, ok := h.procExe[pid]; ok {
				return e, nil
			}
			return "", os.ErrNotExist
		},
		probe: func(context.Context, string) (int, error) {
			h.probeCall++
			return h.probeN, h.probeErr
		},
		probeDetail: func(context.Context, string) (admin.Status, error) {
			h.probeCall++
			return admin.Status{InFlight: h.probeN, Unresolved: h.probeUnres, InFlightRuns: h.probeRuns}, h.probeErr
		},
	}
}

func (h *serviceHarness) all() string { return h.out.String() + h.errb.String() }

func (h *serviceHarness) run(args ...string) int {
	h.t.Helper()
	return runService(h.t.Name(), args, h.deps())
}

func hasShell(calls []serviceCall) bool {
	for _, c := range calls {
		switch c.name {
		case "sh", "bash", "/bin/sh", "/bin/bash":
			return true
		}
	}
	return false
}

func TestS3StartWritesUserUnitAndRunsFixedArgv(t *testing.T) {
	h := newServiceHarness(t)
	code := runService("start", nil, h.deps())
	if code != 0 {
		t.Fatalf("start exit %d\n%s%s", code, h.out.String(), h.errb.String())
	}
	unit := filepath.Join(h.home, ".config", "systemd", "user", "cirak.service")
	data, err := os.ReadFile(unit)
	if err != nil {
		t.Fatalf("no user unit: %v", err)
	}
	for _, want := range []string{
		userServiceMarker,
		"WantedBy=default.target\n",
		"ExecStart=" + h.exe + " serve\n",
		"Environment=CIRAK_CONFIG=" + h.cfg.Path + "\n",
	} {
		if !strings.Contains(string(data), want) {
			t.Errorf("the user unit lacks %q:\n%s", want, data)
		}
	}
	if strings.Contains(string(data), "User=") || strings.Contains(string(data), "Group=") {
		t.Errorf("a user unit names User= or Group=:\n%s", data)
	}
	if !h.runner.has("output", "systemctl", "--user", "show-environment") {
		t.Errorf("the user manager was not checked: %+v", h.runner.calls)
	}
	if !h.runner.has("run", "systemctl", "--user", "daemon-reload") {
		t.Errorf("no daemon-reload: %+v", h.runner.calls)
	}
	if !h.runner.has("run", "systemctl", "--user", "enable", "--now", "cirak.service") {
		t.Errorf("no enable --now: %+v", h.runner.calls)
	}
	if hasShell(h.runner.calls) {
		t.Fatalf("a command ran through a shell: %+v", h.runner.calls)
	}
}

func TestS3StartFallsBackToForegroundWithoutUserManager(t *testing.T) {
	h := newServiceHarness(t)
	h.runner.errs["systemctl --user show-environment"] = errors.New("Failed to connect to bus")
	if code := runService("start", nil, h.deps()); code != 0 {
		t.Fatalf("start exit %d\n%s%s", code, h.out.String(), h.errb.String())
	}
	if len(h.execArgv) != 2 || h.execArgv[0] != h.exe || h.execArgv[1] != "serve" {
		t.Fatalf("foreground exec argv = %q, want [%q serve]", h.execArgv, h.exe)
	}
	if h.runner.has("run", "systemctl", "--user", "enable", "--now", "cirak.service") {
		t.Fatalf("a foreground start still enabled a unit: %+v", h.runner.calls)
	}
	if !strings.Contains(h.out.String(), "foreground") {
		t.Fatalf("the fallback does not say it is foreground: %q", h.out.String())
	}
}

func TestS3StopBlocksAnInFlightExecutionWithoutForce(t *testing.T) {
	h := newServiceHarness(t)
	markedUserUnit(t, h) // R672-FIX-1: stop acts only on a service file cirak wrote
	h.cfg.AdminSocket = filepath.Join(h.base, "admin.sock")
	h.runner.output["systemctl --user is-active cirak.service"] = "active\n"
	h.probeN = 1
	if code := runService("stop", nil, h.deps()); code == 0 {
		t.Fatalf("stop with an execution in flight exited 0: %s%s", h.out.String(), h.errb.String())
	}
	if h.probeCall == 0 {
		t.Fatal("stop did not ask the Bridge")
	}
	if h.runner.has("run", "systemctl", "--user", "stop", "cirak.service") {
		t.Fatalf("stop ran though an execution was in flight: %+v", h.runner.calls)
	}
	if !strings.Contains(h.errb.String()+h.out.String(), "in flight") {
		t.Fatalf("the refusal does not say in flight: %s%s", h.out.String(), h.errb.String())
	}
}

func TestS3StopBlocksAnUnknownInFlightAnswer(t *testing.T) {
	h := newServiceHarness(t)
	markedUserUnit(t, h) // R672-FIX-1: stop acts only on a service file cirak wrote
	h.cfg.AdminSocket = filepath.Join(h.base, "admin.sock")
	h.runner.output["systemctl --user is-active cirak.service"] = "active\n"
	h.probeErr = errors.New("admin socket unreachable")
	if code := runService("stop", nil, h.deps()); code == 0 {
		t.Fatalf("stop with an unknown answer exited 0: %s%s", h.out.String(), h.errb.String())
	}
	if h.runner.has("run", "systemctl", "--user", "stop", "cirak.service") {
		t.Fatalf("stop ran on an unknown answer: %+v", h.runner.calls)
	}
	if !strings.Contains(h.errb.String()+h.out.String(), "cannot determine") {
		t.Fatalf("the refusal does not say it cannot determine the state: %s%s", h.out.String(), h.errb.String())
	}
}

func TestS3StopForceBypassesTheGuard(t *testing.T) {
	h := newServiceHarness(t)
	markedUserUnit(t, h) // R672-FIX-1: stop acts only on a service file cirak wrote
	h.cfg.AdminSocket = filepath.Join(h.base, "admin.sock")
	h.runner.output["systemctl --user is-active cirak.service"] = "active\n"
	h.probeN = 1
	if code := runService("stop", []string{"--force"}, h.deps()); code != 0 {
		t.Fatalf("stop --force exit %d\n%s%s", code, h.out.String(), h.errb.String())
	}
	if h.probeCall != 0 {
		t.Fatalf("stop --force still asked the Bridge")
	}
	if !h.runner.has("run", "systemctl", "--user", "stop", "cirak.service") {
		t.Fatalf("stop --force did not stop: %+v", h.runner.calls)
	}
}

func TestS3UninstallRemovesOnlyMarkedFilesAndListsThemFirst(t *testing.T) {
	h := newServiceHarness(t)
	unit := filepath.Join(h.home, ".config", "systemd", "user", "cirak.service")
	if err := os.MkdirAll(filepath.Dir(unit), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(unit, []byte(userServiceMarker+"\n[Unit]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	unrelated := filepath.Join(h.base, "unrelated.conf")
	if err := os.WriteFile(unrelated, []byte("not cirak's"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.cfg.TokenFile = filepath.Join(h.base, "token")
	writeCirakConfigFile(t, h.cfg.Path)
	writeCirakTokenFile(t, h.cfg.TokenFile)
	h.cfg.OverlayDir = filepath.Join(h.home, ".local", "state", "cirak", "overlay")
	h.cfg.LockDir = filepath.Join(h.home, ".local", "state", "cirak", "writer-locks")
	for _, p := range []string{h.cfg.OverlayDir, h.cfg.LockDir} {
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	h.cfg.AdminSocket = filepath.Join(h.base, "admin.sock")
	h.runner.output["systemctl --user is-active cirak.service"] = "active\n"
	h.stdin = "yes\n"
	if code := runService("uninstall", []string{"--purge", "--yes"}, h.deps()); code != 0 {
		t.Fatalf("uninstall exit %d\n%s%s", code, h.out.String(), h.errb.String())
	}
	for _, p := range []string{unit, h.cfg.Path, h.cfg.TokenFile, h.cfg.OverlayDir, h.cfg.LockDir} {
		if _, err := os.Lstat(p); err == nil {
			t.Errorf("uninstall left %s", p)
		}
	}
	if _, err := os.Stat(unrelated); err != nil {
		t.Errorf("uninstall removed a file it did not write: %s", unrelated)
	}
	if !h.runner.has("run", "systemctl", "--user", "disable", "--now", "cirak.service") {
		t.Errorf("uninstall did not stop the user service: %+v", h.runner.calls)
	}
	out := h.out.String()
	if strings.Index(out, "will remove") < 0 || strings.Index(out, "will remove") > strings.Index(out, unit) {
		t.Errorf("the files are not listed before removal:\n%s", out)
	}
}

func TestS3UninstallLeavesAnUnmarkedServiceFileAlone(t *testing.T) {
	h := newServiceHarness(t)
	unit := filepath.Join(h.home, ".config", "systemd", "user", "cirak.service")
	if err := os.MkdirAll(filepath.Dir(unit), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(unit, []byte("[Unit]\nDescription=someone else\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code := runService("uninstall", []string{"--yes"}, h.deps()); code != 0 {
		t.Fatalf("uninstall exit %d\n%s%s", code, h.out.String(), h.errb.String())
	}
	if _, err := os.Stat(unit); err != nil {
		t.Fatalf("uninstall removed an unmarked unit: %v", err)
	}
	for _, c := range h.runner.calls {
		if c.kind == "run" && strings.Contains(strings.Join(c.args, " "), "disable") {
			t.Fatalf("uninstall disabled or stopped a service it did not write: %+v", h.runner.calls)
		}
	}
}

func TestS3StatusDoesNotPrintTheToken(t *testing.T) {
	h := newServiceHarness(t)
	const secret = "SECRET-TOKEN-VALUE-0123456789abcdef"
	h.cfg.TokenFile = filepath.Join(h.base, "token")
	if err := os.WriteFile(h.cfg.TokenFile, []byte(secret+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.cfg.TokenExpires = "2026-12-01T00:00:00Z"
	h.cfg.AdminSocket = filepath.Join(h.base, "admin.sock")
	h.runner.output["systemctl --user is-active cirak.service"] = "active\n"
	if code := runService("status", nil, h.deps()); code != 0 {
		t.Fatalf("status exit %d\n%s%s", code, h.out.String(), h.errb.String())
	}
	if strings.Contains(h.out.String(), secret) || strings.Contains(h.errb.String(), secret) {
		t.Fatalf("status printed the token:\n%s%s", h.out.String(), h.errb.String())
	}
	if !strings.Contains(h.out.String(), "token expiry") {
		t.Fatalf("status has no token expiry line:\n%s", h.out.String())
	}
}

func TestS3UserUnitRenderer(t *testing.T) {
	u, err := renderUserUnit(userUnitOptions{Binary: "/usr/bin/cirak", ConfigPath: "/home/o/.config/cirak/config.json"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{userServiceMarker, "WantedBy=default.target\n", "ExecStart=/usr/bin/cirak serve\n", "Restart=no\n"} {
		if !strings.Contains(u, want) {
			t.Errorf("renderUserUnit lacks %q:\n%s", want, u)
		}
	}
	if strings.Contains(u, "User=") || strings.Contains(u, "Group=") {
		t.Errorf("renderUserUnit names User= or Group=:\n%s", u)
	}
	if _, err := renderUserUnit(userUnitOptions{Binary: "/a;b", ConfigPath: "/c"}); err == nil {
		t.Fatal("renderUserUnit accepted a shell metacharacter in the binary")
	}
}

func TestS3ServiceCommandsRejectAPositionalUnitName(t *testing.T) {
	h := newServiceHarness(t)
	if code := runService("start", []string{"evil.service"}, h.deps()); code != 2 {
		t.Fatalf("start with a positional unit name exited %d, want 2", code)
	}
	if len(h.runner.calls) != 0 {
		t.Fatalf("a positional unit name reached the runner: %+v", h.runner.calls)
	}
}

func TestS3StopProceedsWhenNoExecutionIsInFlight(t *testing.T) {
	h := newServiceHarness(t)
	markedUserUnit(t, h) // R672-FIX-1: stop acts only on a service file cirak wrote
	h.cfg.AdminSocket = filepath.Join(h.base, "admin.sock")
	h.runner.output["systemctl --user is-active cirak.service"] = "active\n"
	h.probeN = 0
	if code := runService("stop", nil, h.deps()); code != 0 {
		t.Fatalf("stop exit %d\n%s%s", code, h.out.String(), h.errb.String())
	}
	if !h.runner.has("run", "systemctl", "--user", "stop", "cirak.service") {
		t.Fatalf("stop did not stop: %+v", h.runner.calls)
	}
}

func TestS3StartWritesLaunchAgentAndBootstraps(t *testing.T) {
	h := newServiceHarness(t)
	h.goos = "darwin"
	if code := runService("start", nil, h.deps()); code != 0 {
		t.Fatalf("start exit %d\n%s%s", code, h.out.String(), h.errb.String())
	}
	plist := filepath.Join(h.home, "Library", "LaunchAgents", agentLabel+".plist")
	data, err := os.ReadFile(plist)
	if err != nil {
		t.Fatalf("no LaunchAgent: %v", err)
	}
	if !strings.Contains(string(data), userServiceMarker) {
		t.Errorf("the LaunchAgent lacks the marker:\n%s", data)
	}
	if !strings.Contains(string(data), "<key>CIRAK_CONFIG</key>") {
		t.Errorf("the LaunchAgent lacks CIRAK_CONFIG:\n%s", data)
	}
	if !strings.Contains(string(data), "<key>KeepAlive</key>\n\t<false/>") || strings.Contains(string(data), "<key>KeepAlive</key>\n\t<true/>") {
		t.Errorf("the start LaunchAgent must not keep alive (ADR-010 item 4):\n%s", data)
	}
	if !h.runner.has("run", "launchctl", "bootstrap", "gui/1000", plist) {
		t.Fatalf("launchctl bootstrap argv: %+v", h.runner.calls)
	}
}

func TestS3UninstallNeedsConfirmationWithoutYes(t *testing.T) {
	h := newServiceHarness(t)
	unit := filepath.Join(h.home, ".config", "systemd", "user", "cirak.service")
	if err := os.MkdirAll(filepath.Dir(unit), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(unit, []byte(userServiceMarker+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	h.cfg.AdminSocket = filepath.Join(h.base, "admin.sock")
	h.runner.output["systemctl --user is-active cirak.service"] = "active\n"
	h.stdin = "n\n"
	if code := runService("uninstall", nil, h.deps()); code != 0 {
		t.Fatalf("uninstall exit %d\n%s%s", code, h.out.String(), h.errb.String())
	}
	if _, err := os.Stat(unit); err != nil {
		t.Fatalf("a declined uninstall removed the unit: %v", err)
	}
	if !strings.Contains(h.out.String(), "nothing removed") {
		t.Fatalf("the decline is not reported: %q", h.out.String())
	}
	if h.runner.has("run", "systemctl", "--user", "disable", "--now", "cirak.service") {
		t.Fatalf("a declined uninstall stopped the service: %+v", h.runner.calls)
	}
}

func TestS3ProductionRunnerDoesNotUseAShell(t *testing.T) {
	// A shell would split "a;b" into two commands; an argv runner passes it as
	// one argument. No service manager is involved.
	out, err := (execServiceRunner{}).Output(context.Background(), "printf", "%s", "a;b")
	if err != nil || string(out) != "a;b" {
		t.Fatalf("execServiceRunner.Output = %q, %v; it may have run through a shell", out, err)
	}
}

func writeCirakConfigFile(t *testing.T, p string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	data := `{"harness":{"opencode":{"url":"http://127.0.0.1:4096"}},"acl":{"roots":["/tmp"],"sessions":["ses_a"]},"token":{"file":"/tmp/token"}}`
	if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func writeCirakTokenFile(t *testing.T, p string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(strings.Repeat("a", 64)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func markedUserUnit(t *testing.T, h *serviceHarness) string {
	t.Helper()
	unit := filepath.Join(h.home, ".config", "systemd", "user", "cirak.service")
	if err := os.MkdirAll(filepath.Dir(unit), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(unit, []byte(userServiceMarker+"\n[Unit]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return unit
}

// C's P2-1 RED test: a config whose lock_dir is a populated working directory and
// whose overlay_dir is HOME must not make --purge delete either.
func TestS3PurgeCannotReachOutsideCiraksOwnFiles(t *testing.T) {
	h := newServiceHarness(t)
	unit := markedUserUnit(t, h)
	writeCirakConfigFile(t, h.cfg.Path)
	h.cfg.TokenFile = filepath.Join(h.base, "token")
	writeCirakTokenFile(t, h.cfg.TokenFile)
	working := filepath.Join(h.base, "working")
	if err := os.MkdirAll(working, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(working, "held.lock"), []byte("lock"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h.home, "keep"), []byte("home"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.cfg.LockDir = working
	h.cfg.OverlayDir = h.home
	h.cfg.AdminSocket = filepath.Join(h.base, "admin.sock")
	h.runner.output["systemctl --user is-active cirak.service"] = "active\n"
	h.stdin = "yes\n"
	h.isTTY = true
	if code := runService("uninstall", []string{"--purge"}, h.deps()); code != 0 {
		t.Fatalf("uninstall exit %d\n%s%s", code, h.out.String(), h.errb.String())
	}
	for _, p := range []string{unit, h.cfg.Path, h.cfg.TokenFile} {
		if _, err := os.Lstat(p); err == nil {
			t.Errorf("a file cirak wrote was left: %s", p)
		}
	}
	for _, p := range []string{working, filepath.Join(working, "held.lock"), h.home, filepath.Join(h.home, "keep")} {
		if _, err := os.Lstat(p); err != nil {
			t.Errorf("uninstall removed something outside its own files: %s (%v)", p, err)
		}
	}
}

func TestS3PurgeNeedsTypedYesEvenWithYes(t *testing.T) {
	h := newServiceHarness(t)
	unit := markedUserUnit(t, h)
	h.stdin = "y\n"
	h.isTTY = true
	if code := runService("uninstall", []string{"--purge", "--yes"}, h.deps()); code != 0 {
		t.Fatalf("uninstall exit %d\n%s%s", code, h.out.String(), h.errb.String())
	}
	if _, err := os.Stat(unit); err != nil {
		t.Fatalf("--yes alone confirmed a purge: %v", err)
	}
}

func TestS3StartRefusesAnUnmarkedUserUnit(t *testing.T) {
	h := newServiceHarness(t)
	unit := filepath.Join(h.home, ".config", "systemd", "user", "cirak.service")
	if err := os.MkdirAll(filepath.Dir(unit), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(unit, []byte("[Unit]\nDescription=someone else\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code := runService("start", nil, h.deps()); code != 1 {
		t.Fatalf("start exit %d, want 1\n%s%s", code, h.out.String(), h.errb.String())
	}
	if !strings.Contains(h.all(), "not written by cirak start") {
		t.Fatalf("the refusal does not name the marker: %s", h.all())
	}
	if h.runner.has("run", "systemctl", "--user", "daemon-reload") || h.runner.has("run", "systemctl", "--user", "enable", "--now", "cirak.service") {
		t.Fatalf("a foreign unit was enabled: %+v", h.runner.calls)
	}
}

func TestS3UninstallDisablesAnInactiveUnitAndReloads(t *testing.T) {
	h := newServiceHarness(t)
	unit := markedUserUnit(t, h)
	h.runner.output["systemctl --user is-active cirak.service"] = "inactive\n"
	if code := runService("uninstall", []string{"--yes"}, h.deps()); code != 0 {
		t.Fatalf("uninstall exit %d\n%s%s", code, h.out.String(), h.errb.String())
	}
	if _, err := os.Stat(unit); err == nil {
		t.Fatalf("uninstall left the marked unit")
	}
	if !h.runner.has("run", "systemctl", "--user", "disable", "cirak.service") {
		t.Errorf("uninstall did not disable an inactive unit: %+v", h.runner.calls)
	}
	if h.runner.has("run", "systemctl", "--user", "disable", "--now", "cirak.service") {
		t.Errorf("an inactive unit was stopped with --now: %+v", h.runner.calls)
	}
	if !h.runner.has("run", "systemctl", "--user", "daemon-reload") {
		t.Errorf("uninstall did not daemon-reload after removing the unit: %+v", h.runner.calls)
	}
}

func TestS3StopFailsClosedOnUnreadableIsActive(t *testing.T) {
	h := newServiceHarness(t)
	markedUserUnit(t, h) // R672-FIX-1: stop acts only on a service file cirak wrote
	h.runner.errs["systemctl --user is-active cirak.service"] = errors.New("permission denied")
	if code := runService("stop", nil, h.deps()); code != 1 {
		t.Fatalf("stop exit %d, want 1\n%s%s", code, h.out.String(), h.errb.String())
	}
	if h.runner.has("run", "systemctl", "--user", "stop", "cirak.service") {
		t.Fatalf("stop ran on an unreadable is-active: %+v", h.runner.calls)
	}
	if !strings.Contains(h.errb.String()+h.out.String(), "is-active") {
		t.Fatalf("the refusal does not name is-active: %s%s", h.out.String(), h.errb.String())
	}
}

func TestS3UninstallRefusesNonTTYWithoutYes(t *testing.T) {
	h := newServiceHarness(t)
	unit := markedUserUnit(t, h)
	h.isTTY = false
	if code := runService("uninstall", nil, h.deps()); code != 1 {
		t.Fatalf("uninstall exit %d, want 1\n%s%s", code, h.out.String(), h.errb.String())
	}
	if _, err := os.Stat(unit); err != nil {
		t.Fatalf("non-TTY uninstall removed the unit: %v", err)
	}
	if len(h.runner.calls) != 0 {
		t.Fatalf("non-TTY uninstall touched the service manager: %+v", h.runner.calls)
	}
}

func TestS3UninstallAcceptsAnInitLaunchAgentMarker(t *testing.T) {
	h := newServiceHarness(t)
	h.goos = "darwin"
	plist := filepath.Join(h.home, "Library", "LaunchAgents", agentLabel+".plist")
	if err := os.MkdirAll(filepath.Dir(plist), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(plist, []byte("<!-- Written by \"cirak init\" (ADR-027 section 2 item 5). -->\n<plist version=\"1.0\"><dict/></plist>\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	h.runner.errs["launchctl print gui/1000/"+agentLabel] = errors.New("not found")
	if code := runService("uninstall", []string{"--yes"}, h.deps()); code != 0 {
		t.Fatalf("uninstall exit %d\n%s%s", code, h.out.String(), h.errb.String())
	}
	if _, err := os.Stat(plist); err == nil {
		t.Fatalf("an init-written LaunchAgent was left")
	}
}

func TestS3StatusNamesRootAdmission(t *testing.T) {
	h := newServiceHarness(t)
	h.cfg.RootAdmission = true
	h.cfg.Roots = []string{"/srv/ws"}
	h.runner.output["systemctl --user is-active cirak.service"] = "inactive\n"
	if code := runService("status", nil, h.deps()); code != 0 {
		t.Fatalf("status exit %d\n%s%s", code, h.out.String(), h.errb.String())
	}
	if !strings.Contains(h.out.String(), "root admission") || !strings.Contains(h.out.String(), "/srv/ws") {
		t.Errorf("status does not name root admission and the root:\n%s", h.out.String())
	}
	if strings.Contains(h.out.String(), "sessions: 0") {
		t.Errorf("status still prints the misleading explicit-list count:\n%s", h.out.String())
	}
}

func TestS3PurgeLeavesAPopulatedLockDirectory(t *testing.T) {
	h := newServiceHarness(t)
	unit := markedUserUnit(t, h)
	h.cfg.LockDir = filepath.Join(h.home, ".local", "state", "cirak", "writer-locks")
	if err := os.MkdirAll(h.cfg.LockDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h.cfg.LockDir, "held.lock"), []byte("lock"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.stdin = "yes\n"
	h.isTTY = true
	if code := runService("uninstall", []string{"--purge"}, h.deps()); code != 0 {
		t.Fatalf("uninstall exit %d\n%s%s", code, h.out.String(), h.errb.String())
	}
	if _, err := os.Stat(filepath.Join(h.cfg.LockDir, "held.lock")); err != nil {
		t.Fatalf("a writer lock file was unlinked: %v", err)
	}
	if !strings.Contains(h.out.String(), "left in place") {
		t.Fatalf("the lock directory was not reported as left: %s", h.out.String())
	}
	if _, err := os.Stat(unit); err == nil {
		t.Fatalf("the marked unit was left")
	}
}

func TestS3PurgeWithoutTTYRefuses(t *testing.T) {
	h := newServiceHarness(t)
	unit := markedUserUnit(t, h)
	h.isTTY = false
	if code := runService("uninstall", []string{"--purge", "--yes"}, h.deps()); code != 1 {
		t.Fatalf("uninstall exit %d, want 1\n%s%s", code, h.out.String(), h.errb.String())
	}
	if _, err := os.Stat(unit); err != nil {
		t.Fatalf("a non-TTY purge removed the unit without a typed yes: %v", err)
	}
}

func TestS3InitPlistKeepsItsD30KeepAlive(t *testing.T) {
	p, err := renderPlist(plistOptions{Label: agentLabel, Binary: "/usr/local/bin/cirak", ConfigPath: "/Users/op/cfg.json", LogDir: "/Users/op/Logs"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(p, "<key>KeepAlive</key>\n\t<true/>") {
		t.Fatalf("the init --install-service plist lost its D30 KeepAlive:\n%s", p)
	}
}

func TestS3PurgeRefusesAnAncestorOfHome(t *testing.T) {
	h := newServiceHarness(t)
	state := filepath.Join(h.base, "state")
	h.env["XDG_STATE_HOME"] = state
	overlay := filepath.Join(state, "cirak", "overlay")
	h.home = filepath.Join(overlay, "home")
	if err := os.MkdirAll(h.home, 0o700); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(h.home, "keep")
	if err := os.WriteFile(keep, []byte("home"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.cfg.OverlayDir = overlay
	h.isTTY = true
	h.stdin = "yes\n"
	if code := runService("uninstall", []string{"--purge"}, h.deps()); code != 0 {
		t.Fatalf("uninstall exit %d\n%s%s", code, h.out.String(), h.errb.String())
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("an ancestor of HOME was removed: %v", err)
	}
	if !strings.Contains(h.out.String(), "left in place") {
		t.Fatalf("the refused ancestor target is not named: %s", h.out.String())
	}
}

func TestS3PurgeRefusesAnotherAppsOverlay(t *testing.T) {
	h := newServiceHarness(t)
	state := filepath.Join(h.base, "state")
	h.env["XDG_STATE_HOME"] = state
	overlay := filepath.Join(state, "otherapp", "overlay")
	if err := os.MkdirAll(overlay, 0o700); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(overlay, "keep")
	if err := os.WriteFile(keep, []byte("other app"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.cfg.OverlayDir = overlay
	h.isTTY = true
	h.stdin = "yes\n"
	if code := runService("uninstall", []string{"--purge"}, h.deps()); code != 0 {
		t.Fatalf("uninstall exit %d\n%s%s", code, h.out.String(), h.errb.String())
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("another application's overlay was removed: %v", err)
	}
	if !strings.Contains(h.out.String(), "left in place") {
		t.Fatalf("the refused overlay is not named: %s", h.out.String())
	}
}

func TestS3PurgeRefusedConfigIsNamed(t *testing.T) {
	h := newServiceHarness(t)
	real := filepath.Join(h.base, "real")
	link := filepath.Join(h.base, "link")
	if err := os.MkdirAll(real, 0o700); err != nil {
		t.Fatal(err)
	}
	writeCirakConfigFile(t, filepath.Join(real, "config.json"))
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	h.cfg.Path = filepath.Join(link, "config.json")
	h.isTTY = true
	if code := runService("uninstall", []string{"--purge"}, h.deps()); code != 0 {
		t.Fatalf("uninstall exit %d\n%s%s", code, h.out.String(), h.errb.String())
	}
	if _, err := os.Stat(filepath.Join(real, "config.json")); err != nil {
		t.Fatalf("a config behind a symlink was removed: %v", err)
	}
	if !strings.Contains(h.out.String(), "left in place") {
		t.Fatalf("the refused config is not named: %s", h.out.String())
	}
}

func TestS3PurgeRechecksThePathBeforeRemoving(t *testing.T) {
	h := newServiceHarness(t)
	state := filepath.Join(h.base, "state")
	h.env["XDG_STATE_HOME"] = state
	overlay := filepath.Join(state, "cirak", "overlay")
	if err := os.MkdirAll(overlay, 0o700); err != nil {
		t.Fatal(err)
	}
	h.cfg.OverlayDir = overlay
	s := &service{d: h.deps(), cfg: h.cfg}
	targets, _ := s.purgeTargets()
	if len(targets) != 1 || targets[0].kind != "overlay" {
		t.Fatalf("targets: %+v", targets)
	}
	victim := filepath.Join(h.base, "victim", "overlay")
	if err := os.MkdirAll(victim, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(state, "cirak"), filepath.Join(state, "cirak-old")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(h.base, "victim"), filepath.Join(state, "cirak")); err != nil {
		t.Fatal(err)
	}
	if s.stillSafe(targets[0]) {
		t.Fatal("a checked overlay that changed hands is still considered safe")
	}
}
