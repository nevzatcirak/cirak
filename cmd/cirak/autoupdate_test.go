package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// Task #1308 (D85 item 1): `cirak autoupdate on|off|status`. Opt-in only: it writes a timer that runs `cirak upgrade --channel <c> --if-idle` as the service user, nothing else.
// systemd user timer on Linux, a launchd agent on macOS, a clear refusal elsewhere. The tests run over a temp HOME and a fake service manager.

type fakeSvcRunner struct {
	mu      sync.Mutex
	calls   []string
	failOn  string            // a call prefix that fails
	outputs map[string]string // a call prefix -> its Output
}

func (r *fakeSvcRunner) rec(name string, args []string) string {
	c := name + " " + strings.Join(args, " ")
	r.mu.Lock()
	r.calls = append(r.calls, c)
	r.mu.Unlock()
	return c
}

func (r *fakeSvcRunner) Run(_ context.Context, name string, args ...string) error {
	c := r.rec(name, args)
	if r.failOn != "" && strings.HasPrefix(c, r.failOn) {
		return os.ErrInvalid
	}
	return nil
}

func (r *fakeSvcRunner) Output(_ context.Context, name string, args ...string) ([]byte, error) {
	c := r.rec(name, args)
	if r.failOn != "" && strings.HasPrefix(c, r.failOn) {
		return nil, os.ErrInvalid
	}
	for p, o := range r.outputs {
		if strings.HasPrefix(c, p) {
			return []byte(o), nil
		}
	}
	return nil, nil
}

func (r *fakeSvcRunner) has(prefix string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, c := range r.calls {
		if strings.HasPrefix(c, prefix) {
			return true
		}
	}
	return false
}

type auRig struct {
	t    *testing.T
	home string
	exe  string
	run  *fakeSvcRunner
	out  bytes.Buffer
	err  bytes.Buffer
	goos string
	uid  int
}

func newAURig(t *testing.T) *auRig {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(base, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(bin, "cirak")
	if err := os.WriteFile(exe, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(base, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	return &auRig{t: t, home: home, exe: exe, run: &fakeSvcRunner{outputs: map[string]string{}}, goos: "linux", uid: 1004}
}

func (r *auRig) deps() autoupdateDeps {
	return autoupdateDeps{goos: r.goos, uid: r.uid, getenv: func(string) string { return "" }, home: func() (string, error) { return r.home, nil },
		executable: func() (string, error) { return r.exe, nil }, runner: r.run, stdout: &r.out, stderr: &r.err}
}

func (r *auRig) do(args ...string) int { return runAutoupdate(args, r.deps()) }

func (r *auRig) unit(name string) string {
	return filepath.Join(r.home, ".config", "systemd", "user", name)
}

func (r *auRig) read(p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		r.t.Fatal(err)
	}
	return string(b)
}

func TestAutoupdateOnWritesTheTimerAndEnablesIt(t *testing.T) {
	r := newAURig(t)
	if code := r.do("on", "--channel", "rc"); code != 0 {
		t.Fatalf("exit %d:\n%s%s", code, r.out.String(), r.err.String())
	}
	svc, tim := r.read(r.unit("cirak-autoupdate.service")), r.read(r.unit("cirak-autoupdate.timer"))
	for _, want := range []string{"Type=oneshot", "ExecStart=" + r.exe + " upgrade --channel rc --if-idle", "cirak autoupdate"} {
		if !strings.Contains(svc, want) {
			t.Errorf("the service unit lacks %q:\n%s", want, svc)
		}
	}
	for _, want := range []string{"OnCalendar=daily", "Persistent=true", "RandomizedDelaySec=", "WantedBy=timers.target"} {
		if !strings.Contains(tim, want) {
			t.Errorf("the timer unit lacks %q:\n%s", want, tim)
		}
	}
	// nothing but the one upgrade command: no --force, no --yes, no shell
	for _, bad := range []string{"--force", "--allow-root", "/bin/sh", "bash", "Environment="} {
		if strings.Contains(svc, bad) {
			t.Errorf("the service unit carries %q:\n%s", bad, svc)
		}
	}
	for _, want := range []string{"systemctl --user daemon-reload", "systemctl --user enable --now cirak-autoupdate.timer"} {
		if !r.run.has(want) {
			t.Errorf("no call %q: %v", want, r.run.calls)
		}
	}
	for _, p := range []string{r.unit("cirak-autoupdate.service"), r.unit("cirak-autoupdate.timer")} {
		if fi, err := os.Stat(p); err != nil || fi.Mode().Perm()&0o022 != 0 {
			t.Errorf("%s mode: %v %v", p, fi, err)
		}
	}
}

func TestAutoupdateDefaultsToTheStableChannelAndRefusesAnotherOne(t *testing.T) {
	r := newAURig(t)
	if code := r.do("on"); code != 0 || !strings.Contains(r.read(r.unit("cirak-autoupdate.service")), "upgrade --channel stable --if-idle") {
		t.Fatalf("default: exit and unit wrong:\n%s", r.err.String())
	}
	for _, bad := range []string{"beta", "", "RC", "rc --force"} {
		r2 := newAURig(t)
		if code := r2.do("on", "--channel", bad); code != 2 || len(r2.run.calls) != 0 {
			t.Errorf("--channel %q: exit %d calls %v", bad, code, r2.run.calls)
		}
		if _, err := os.Stat(r2.unit("cirak-autoupdate.service")); err == nil {
			t.Errorf("--channel %q wrote a unit", bad)
		}
	}
}

func TestAutoupdateStatusAndOff(t *testing.T) {
	r := newAURig(t)
	if code := r.do("status"); code != 0 || !strings.Contains(r.out.String(), "off") {
		t.Fatalf("status before: %d %s", code, r.out.String())
	}
	r.do("on", "--channel", "rc")
	r.out.Reset()
	r.run.outputs["systemctl --user is-enabled"] = "enabled\n"
	r.run.outputs["systemctl --user is-active"] = "active\n"
	if code := r.do("status"); code != 0 || !strings.Contains(r.out.String(), "on") || !strings.Contains(r.out.String(), "rc") {
		t.Fatalf("status on: %d %s", code, r.out.String())
	}
	r.out.Reset()
	if code := r.do("off"); code != 0 {
		t.Fatalf("off: %d %s%s", code, r.out.String(), r.err.String())
	}
	for _, p := range []string{r.unit("cirak-autoupdate.service"), r.unit("cirak-autoupdate.timer")} {
		if _, err := os.Stat(p); err == nil {
			t.Errorf("%s is still there", p)
		}
	}
	if !r.run.has("systemctl --user disable --now cirak-autoupdate.timer") {
		t.Errorf("the timer was not disabled: %v", r.run.calls)
	}
	// off when nothing is installed is fine and says so
	r3 := newAURig(t)
	if code := r3.do("off"); code != 0 {
		t.Errorf("off with nothing: %d %s", code, r3.err.String())
	}
}

func TestAutoupdateOnAgainChangesTheChannelAndNeverTouchesAForeignUnit(t *testing.T) {
	r := newAURig(t)
	r.do("on", "--channel", "rc")
	if code := r.do("on", "--channel", "stable"); code != 0 || !strings.Contains(r.read(r.unit("cirak-autoupdate.service")), "--channel stable") {
		t.Fatalf("re-on: %d\n%s", code, r.err.String())
	}
	r2 := newAURig(t)
	if err := os.MkdirAll(filepath.Dir(r2.unit("x")), 0o755); err != nil {
		t.Fatal(err)
	}
	foreign := "[Service]\nExecStart=/bin/true\n"
	if err := os.WriteFile(r2.unit("cirak-autoupdate.service"), []byte(foreign), 0o644); err != nil {
		t.Fatal(err)
	}
	if code := r2.do("on"); code == 0 || r2.read(r2.unit("cirak-autoupdate.service")) != foreign || r2.run.has("systemctl --user enable") {
		t.Fatalf("a unit cirak did not write was replaced (exit %d)", code)
	}
	if code := r2.do("off"); r2.read(r2.unit("cirak-autoupdate.service")) != foreign {
		t.Fatalf("off removed a foreign unit (exit %d)", code)
	}
}

func TestAutoupdateRefusals(t *testing.T) {
	t.Run("root", func(t *testing.T) {
		r := newAURig(t)
		r.uid = 0
		if code := r.do("on"); code == 0 || len(r.run.calls) != 0 || !strings.Contains(r.err.String(), "service user") {
			t.Fatalf("exit %d calls %v:\n%s", code, r.run.calls, r.err.String())
		}
	})
	t.Run("no systemd user manager", func(t *testing.T) {
		r := newAURig(t)
		r.run.failOn = "systemctl --user show-environment"
		if code := r.do("on"); code == 0 || r.run.has("systemctl --user enable") || !strings.Contains(r.err.String(), "user manager") {
			t.Fatalf("exit %d:\n%s", code, r.err.String())
		}
		if _, err := os.Stat(r.unit("cirak-autoupdate.timer")); err == nil {
			t.Error("a unit was written without a manager to run it")
		}
	})
	t.Run("another platform", func(t *testing.T) {
		r := newAURig(t)
		r.goos = "windows"
		if code := r.do("on"); code == 0 || !strings.Contains(r.err.String(), "windows") || len(r.run.calls) != 0 {
			t.Fatalf("exit %d:\n%s", code, r.err.String())
		}
	})
	t.Run("a package-managed binary", func(t *testing.T) {
		r := newAURig(t)
		d := r.deps()
		d.executable = func() (string, error) { return "/opt/homebrew/bin/cirak", nil }
		if code := runAutoupdate([]string{"on"}, d); code == 0 || !strings.Contains(r.err.String(), "brew upgrade cirak") {
			t.Fatalf("exit %d:\n%s", code, r.err.String())
		}
	})
	t.Run("a path that needs quoting", func(t *testing.T) {
		r := newAURig(t)
		d := r.deps()
		d.executable = func() (string, error) { return r.exe, nil }
		odd := filepath.Join(filepath.Dir(r.exe), "my bin")
		if err := os.MkdirAll(odd, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(odd, "cirak"), []byte("x"), 0o755); err != nil {
			t.Fatal(err)
		}
		d.executable = func() (string, error) { return filepath.Join(odd, "cirak"), nil }
		if code := runAutoupdate([]string{"on"}, d); code == 0 {
			t.Fatalf("a binary path with a space was written into a unit")
		}
	})
	t.Run("usage", func(t *testing.T) {
		for _, a := range [][]string{{}, {"enable"}, {"on", "extra"}, {"status", "--channel", "rc"}, {"off", "--channel", "rc"}} {
			r := newAURig(t)
			if code := r.do(a...); code != 2 || len(r.run.calls) != 0 {
				t.Errorf("%v: exit %d calls %v", a, code, r.run.calls)
			}
		}
	})
}

func TestAutoupdateOnMacWritesALaunchdAgent(t *testing.T) {
	r := newAURig(t)
	r.goos = "darwin"
	if code := r.do("on", "--channel", "rc"); code != 0 {
		t.Fatalf("exit %d:\n%s%s", code, r.out.String(), r.err.String())
	}
	plist := filepath.Join(r.home, "Library", "LaunchAgents", "com.nevzatcirak.cirak.autoupdate.plist")
	data := r.read(plist)
	for _, want := range []string{"<string>com.nevzatcirak.cirak.autoupdate</string>", "<string>" + r.exe + "</string>", "<string>upgrade</string>", "<string>--channel</string>", "<string>rc</string>", "<string>--if-idle</string>", "StartCalendarInterval", "cirak autoupdate"} {
		if !strings.Contains(data, want) {
			t.Errorf("the plist lacks %q:\n%s", want, data)
		}
	}
	for _, bad := range []string{"RunAtLoad</key>\n\t<true/>", "KeepAlive", "--force"} {
		if strings.Contains(data, bad) {
			t.Errorf("the plist carries %q", bad)
		}
	}
	if !r.run.has("launchctl bootstrap gui/1004 " + plist) {
		t.Errorf("not bootstrapped: %v", r.run.calls)
	}
	r.run.calls = nil
	if code := r.do("off"); code != 0 || !r.run.has("launchctl bootout gui/1004/com.nevzatcirak.cirak.autoupdate") {
		t.Fatalf("off: %d %v", code, r.run.calls)
	}
	if _, err := os.Stat(plist); err == nil {
		t.Error("the plist is still there")
	}
}
