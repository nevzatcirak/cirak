package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// R676-FIX-1 (#681): the P2 and P3s of review #678 on PR #676 and the maintainer's R2-5..R2-8 findings. Fakes only.

// ---- #678 P2-1: macOS own ports are not discarded by the /proc-only owner re-read ----

func ownPortsDeps(h *ih, ports ...ownPort) initDeps {
	d := h.deps()
	d.ownPorts = func(context.Context) []ownPort { return ports }
	return d
}

func serverOn(urlPart string, user, pw string) func(u, usr, p string) openCodeProbe {
	return func(u, usr, p string) openCodeProbe {
		if !strings.Contains(u, urlPart) {
			return openCodeProbe{}
		}
		if user == "" || (usr == user && p == pw) {
			return openCodeProbe{Reachable: true}
		}
		return openCodeProbe{Unauthorized: true}
	}
}

func TestR681MacOwnPortIsChosenWhenTheOwnerCannotBeRead(t *testing.T) {
	h := newIH(t)
	h.owner = map[int]ownerState{4196: ownerUnknown, 4096: ownerNone}
	h.server = serverOn(":4196", "", "")
	if code := runInit(h.s2yes(), ownPortsDeps(h, ownPort{Port: 4196, Host: "127.0.0.1"})); code != 0 {
		t.Fatalf("exit %d\n%s", code, h.all())
	}
	if !strings.Contains(h.configJSON(), `"url": "http://127.0.0.1:4196"`) {
		t.Errorf("the lsof-listed own port was not chosen:\n%s", h.configJSON())
	}
}

func TestR681MacOwnPortCanReceiveTheCredentialBecauseTheEnumerationConfirmsIt(t *testing.T) {
	h := newIH(t)
	h.owner = map[int]ownerState{4196: ownerUnknown}
	h.server = serverOn(":4196", "envuser", "envpw")
	h.env["OPENCODE_SERVER_USERNAME"] = "envuser"
	h.env["OPENCODE_SERVER_PASSWORD_FILE"] = h.pwFile("envpw\n")
	if code := runInit(h.s2yes(), ownPortsDeps(h, ownPort{Port: 4196, Host: "127.0.0.1"})); code != 0 {
		t.Fatalf("exit %d\n%s", code, h.all())
	}
	if last := h.probeCalls[len(h.probeCalls)-1]; last.password != "envpw" {
		t.Errorf("the own server did not get the credential: %+v", h.probeCalls)
	}
	// and only after the unauthenticated signature probe
	if h.probeCalls[0].user != "" || h.probeCalls[0].password != "" {
		t.Errorf("the first probe carried a credential: %+v", h.probeCalls)
	}
}

func TestR681AnUnknownOwnerPortThatTheEnumerationNoLongerListsGetsNoCredential(t *testing.T) {
	h := newIH(t)
	h.owner = map[int]ownerState{4196: ownerUnknown}
	h.server = serverOn(":4196", "envuser", "envpw")
	h.env["OPENCODE_SERVER_USERNAME"] = "envuser"
	h.env["OPENCODE_SERVER_PASSWORD_FILE"] = h.pwFile("envpw\n")
	calls := 0
	d := h.deps()
	d.ownPorts = func(context.Context) []ownPort {
		calls++
		if calls == 1 {
			return []ownPort{{Port: 4196, Host: "127.0.0.1"}}
		}
		return nil // the listener left the caller's list before the credential would go out
	}
	runInit(h.s2yes(), d)
	for _, c := range h.probeCalls {
		if c.password != "" {
			t.Fatalf("a credential was sent to a port that is no longer the caller's: %+v", c)
		}
	}
}

func TestR681AKnownForeignOrAbsentOwnerIsStillNeverProbedAndUnknownIsProvenanceAccepted(t *testing.T) {
	h := newIH(t)
	h.owner = map[int]ownerState{4300: ownerForeign, 4301: ownerUnknown, 4302: ownerNone}
	d := ownPortsDeps(h, ownPort{4300, "127.0.0.1"}, ownPort{4301, "127.0.0.1"}, ownPort{4302, "127.0.0.1"})
	runInit(h.s2yes(), d)
	probed := map[string]bool{}
	for _, c := range h.probeCalls {
		probed[c.url] = true
	}
	if probed["http://127.0.0.1:4300"] || probed["http://127.0.0.1:4302"] {
		t.Errorf("a port with a known different owner, or none, was probed: %v", probed)
	}
	if !probed["http://127.0.0.1:4301"] {
		t.Errorf("the enumerated port with an unreadable owner was not probed: %v", probed)
	}
}

// ---- #678 P3-1: a ::1-only listener is probed on ::1 ----

func TestR681AnIPv6OnlyListenerIsProbedOnItsOwnAddress(t *testing.T) {
	h := newIH(t)
	h.owner = map[int]ownerState{4300: ownerSame}
	h.server = serverOn("[::1]:4300", "", "")
	if code := runInit(h.s2yes(), ownPortsDeps(h, ownPort{Port: 4300, Host: "::1"})); code != 0 {
		t.Fatalf("exit %d\n%s", code, h.all())
	}
	if !strings.Contains(h.configJSON(), `"url": "http://[::1]:4300"`) {
		t.Errorf("the v6-only own server was not chosen:\n%s", h.configJSON())
	}
}

func TestR681ParsersCarryTheAddressFamily(t *testing.T) {
	text := procHead + procLine("0100007F", 4196, "0A", 1000) + procLine("00000000000000000000000001000000", 4300, "0A", 1000) +
		procLine("0000000000000000FFFF00000100007F", 4301, "0A", 1000)
	want := []ownPort{{4196, "127.0.0.1"}, {4300, "::1"}, {4301, "127.0.0.1"}}
	if got := procNetOwnPorts(text, 1000); !reflect.DeepEqual(got, want) {
		t.Errorf("proc: got %v want %v", got, want)
	}
	out := "node 1 1000 1u IPv4 0 0t0 TCP 127.0.0.1:4196 (LISTEN)\nnode 1 1000 2u IPv6 0 0t0 TCP [::1]:4300 (LISTEN)\nnode 1 1000 3u IPv4 0 0t0 TCP localhost:4301 (LISTEN)\n"
	if got := parseLsofPorts(out, 1000); !reflect.DeepEqual(got, want) {
		t.Errorf("lsof: got %v want %v", got, want)
	}
}

// ---- R2-5: an existing config is detected at the start ----

func existingConfig(t *testing.T, h *ih) string {
	t.Helper()
	p := h.cfgPathDefault()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(`{"server":{"listen":"127.0.0.1:8080"}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestR681AnExistingConfigIsOfferedForReplacementBeforeAnyQuestion(t *testing.T) {
	h := newIH(t)
	old := existingConfig(t, h)
	h.tty = true
	h.stdin = "\n" // the default answer: no
	if code := h.init(); code != 1 {
		t.Fatalf("exit %d, want 1 (declined)\n%s", code, h.all())
	}
	if got := readF(t, old); !strings.Contains(got, "8080") || strings.Contains(got, "root") {
		t.Errorf("the config changed: %s", got)
	}
	out := h.out.String()
	if !strings.Contains(out, old) || !strings.Contains(out, "Replace it") || !strings.Contains(out, "[y/N]") {
		t.Errorf("no replace question naming the file:\n%s", out)
	}
	if strings.Contains(out, "Workspace root") || len(h.probeCalls) != 0 {
		t.Errorf("the interview ran before the question was answered (probes %d):\n%s", len(h.probeCalls), out)
	}
	if !strings.Contains(h.all(), "nothing was changed") {
		t.Errorf("the refusal does not say nothing changed:\n%s", h.all())
	}
}

func TestR681YesToTheReplaceQuestionBacksUpAndReplacesTheConfig(t *testing.T) {
	h := newIH(t)
	old := existingConfig(t, h)
	ws := h.dir("ws", 0o755)
	h.tty = true
	h.stdin = strings.Join([]string{"y", ws, ""}, "\n") + "\n"
	if code := h.init(); code != 0 {
		t.Fatalf("exit %d\n%s", code, h.all())
	}
	if !strings.Contains(readF(t, old), ws) {
		t.Errorf("the config was not replaced:\n%s", readF(t, old))
	}
	baks, _ := filepath.Glob(old + ".bak-*")
	if len(baks) != 1 || !strings.Contains(readF(t, baks[0]), "8080") {
		t.Errorf("no backup of the old config: %v", baks)
	}
	if strings.Count(h.out.String(), "replaced after a backup") != 0 {
		t.Errorf("the replacement was asked twice:\n%s", h.out.String())
	}
}

func TestR681AnExistingConfigWithYesFailsAtOnceAndForceKeepsItsMeaning(t *testing.T) {
	h := newIH(t)
	existingConfig(t, h)
	if code := h.init(h.yesArgs("--config", h.cfgPathDefault())...); code != 1 {
		t.Fatalf("exit %d\n%s", code, h.all())
	}
	if len(h.probeCalls) != 0 || !strings.Contains(h.errb.String(), "already exists") || !strings.Contains(h.errb.String(), "--force") {
		t.Errorf("--yes without --force must stop before probing (probes %d): %s", len(h.probeCalls), h.errb.String())
	}
	h2 := newIH(t)
	old := existingConfig(t, h2)
	if code := h2.init(h2.yesArgs("--config", old, "--force")...); code != 0 {
		t.Fatalf("--force: exit %d\n%s", code, h2.all())
	}
	if baks, _ := filepath.Glob(old + ".bak-*"); len(baks) != 1 {
		t.Errorf("--force made no backup: %v", baks)
	}
}

// ---- R2-6: no false "a service should use /etc/cirak/config.json" for a user service init wrote ----

func TestR681TheSystemConfigWarningIsSuppressedForAUserServiceCirakWrote(t *testing.T) {
	home := t.TempDir()
	cfgDir := filepath.Join(home, ".config", "cirak")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(cfgDir, "config.json")
	if err := os.WriteFile(cfg, []byte(`{"server":{"listen":"127.0.0.1:8080"}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	unit := filepath.Join(home, ".config", "systemd", "user", "cirak.service")
	if err := os.MkdirAll(filepath.Dir(unit), 0o755); err != nil {
		t.Fatal(err)
	}
	env := func(k string) string {
		switch k {
		case "INVOCATION_ID":
			return "abc"
		case "CIRAK_CONFIG":
			return cfg
		}
		return ""
	}
	load := func() []string {
		l, err := loadEffective(serveFlags{}, env, uint32(os.Geteuid()), func() (string, error) { return home, nil })
		if err != nil {
			t.Fatal(err)
		}
		return l.warnings
	}
	has := func(ws []string) bool {
		for _, w := range ws {
			if strings.Contains(w, "a service should use") {
				return true
			}
		}
		return false
	}
	// a unit cirak wrote, naming this config: no warning
	if err := os.WriteFile(unit, []byte(userUnitHeader+"[Service]\nEnvironment=CIRAK_CONFIG="+cfg+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if has(load()) {
		t.Errorf("a user service that cirak wrote still gets the system-config warning: %v", load())
	}
	// a unit somebody else wrote: kept
	if err := os.WriteFile(unit, []byte("[Service]\nEnvironment=CIRAK_CONFIG="+cfg+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !has(load()) {
		t.Errorf("an unmarked unit lost the warning: %v", load())
	}
	// no user unit at all (a system unit running as this user): kept
	_ = os.Remove(unit)
	if !has(load()) {
		t.Errorf("a system unit lost the warning: %v", load())
	}
	// a marked unit that names a DIFFERENT config: kept
	if err := os.WriteFile(unit, []byte(userUnitHeader+"[Service]\nEnvironment=CIRAK_CONFIG=/elsewhere/config.json\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !has(load()) {
		t.Errorf("a unit for another config suppressed the warning: %v", load())
	}
}

// ---- R2-7: init configures a per-user admin socket ----

func adminSocketOf(t *testing.T, h *ih) string {
	t.Helper()
	var m struct {
		Writer struct {
			AdminSocket string `json:"admin_socket"`
		} `json:"writer"`
	}
	if err := json.Unmarshal([]byte(readF(t, h.cfgPathDefault())), &m); err != nil {
		t.Fatal(err)
	}
	return m.Writer.AdminSocket
}

func interactiveInit(h *ih, extra ...string) int {
	ws := h.dir("ws", 0o755)
	h.cwd = ws
	h.tty = true
	h.stdin = "\n\n"
	return h.init(extra...)
}

// adminDirOf is the directory init configures for the admin socket: $XDG_RUNTIME_DIR/cirak for a user, the state
// directory's cirak/run for root (#686 P3-1: root's system unit has no RuntimeDirectory=).
func adminDirOf(t *testing.T, h *ih, run string) string {
	t.Helper()
	if os.Geteuid() == 0 {
		parent := filepath.Join(h.base, "xdg-state", "cirak")
		if err := os.MkdirAll(parent, 0o700); err != nil {
			t.Fatal(err)
		}
		return filepath.Join(parent, "run")
	}
	return filepath.Join(run, "cirak")
}

func TestR681Admin(t *testing.T) {
	t.Run("xdg", func(t *testing.T) {
		h := newIH(t)
		run := h.dir("run", 0o700)
		h.env["XDG_RUNTIME_DIR"] = run
		if code := interactiveInit(h); code != 0 {
			t.Fatalf("exit %d\n%s", code, h.all())
		}
		want := filepath.Join(run, "cirak", "admin.sock")
		if os.Geteuid() == 0 {
			want = filepath.Join(h.base, "xdg-state", "cirak", "run", "admin.sock")
		}
		if got := adminSocketOf(t, h); got != want {
			t.Fatalf("admin_socket %q, want %q", got, want)
		}
		if st, err := os.Lstat(filepath.Dir(want)); err != nil || !st.IsDir() || st.Mode().Perm() != 0o700 {
			t.Errorf("the socket directory is not a 0700 directory: %v %v", st, err)
		}
		if !strings.Contains(h.out.String(), "result: clean") {
			t.Errorf("the generated config does not check clean:\n%s", h.out.String())
		}
	})
	t.Run("state", func(t *testing.T) {
		h := newIH(t)
		if code := interactiveInit(h); code != 0 {
			t.Fatalf("exit %d\n%s", code, h.all())
		}
		want := filepath.Join(h.base, "xdg-state", "cirak", "run", "admin.sock")
		if got := adminSocketOf(t, h); got != want {
			t.Fatalf("admin_socket %q, want %q", got, want)
		}
		if st, err := os.Lstat(filepath.Dir(want)); err != nil || st.Mode().Perm() != 0o700 {
			t.Errorf("directory: %v %v", st, err)
		}
	})
	t.Run("mac", func(t *testing.T) {
		h := newIH(t)
		h.goos = "darwin"
		h.env["XDG_RUNTIME_DIR"] = h.dir("run", 0o700)
		if code := interactiveInit(h); code != 0 {
			t.Fatalf("exit %d\n%s", code, h.all())
		}
		if got, want := adminSocketOf(t, h), filepath.Join(h.base, "xdg-state", "cirak", "run", "admin.sock"); got != want {
			t.Fatalf("admin_socket %q, want %q", got, want)
		}
	})
	t.Run("long", func(t *testing.T) {
		h := newIH(t)
		run := h.dir(strings.Repeat("d", 90), 0o700)
		h.env["XDG_RUNTIME_DIR"] = run
		if os.Geteuid() == 0 { // root uses the state directory: make that one long
			st := h.dir(strings.Repeat("s", 90), 0o700)
			h.env["XDG_STATE_HOME"] = st
		}
		if code := interactiveInit(h); code != 0 {
			t.Fatalf("exit %d\n%s", code, h.all())
		}
		if got := adminSocketOf(t, h); got != "" {
			t.Errorf("a path too long for a unix socket was written: %q", got)
		}
		if !strings.Contains(h.out.String(), "too long") {
			t.Errorf("no note:\n%s", h.out.String())
		}
	})
}

func TestR681AdminDir(t *testing.T) {
	cases := map[string]func(h *ih, run string){
		"symlink": func(h *ih, run string) {
			real := h.dir("real", 0o700)
			if err := os.Symlink(real, adminDirOf(t, h, run)); err != nil {
				t.Fatal(err)
			}
		},
		"wide": func(h *ih, run string) {
			dir := adminDirOf(t, h, run)
			if err := os.Mkdir(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, set := range cases {
		t.Run(name, func(t *testing.T) {
			h := newIH(t)
			run := h.dir("run", 0o700)
			h.env["XDG_RUNTIME_DIR"] = run
			set(h, run)
			if code := interactiveInit(h); code == 0 {
				t.Fatalf("init went on with %s:\n%s", name, h.all())
			}
			if exists(h.cfgPathDefault()) {
				t.Error("a config was written although the admin socket directory was refused")
			}
		})
	}
	t.Run("foreign", func(t *testing.T) {
		h := newIH(t)
		run := h.dir("run", 0o700)
		h.env["XDG_RUNTIME_DIR"] = run
		if err := os.Mkdir(filepath.Join(run, "cirak"), 0o700); err != nil {
			t.Fatal(err)
		}
		d := h.deps()
		d.uid = os.Geteuid() + 4242
		orig := d.lookup
		d.lookup = func(name string) (userInfo, error) {
			u, err := orig(name)
			if name == "" {
				u.UID = d.uid
			}
			return u, err
		}
		ws := h.dir("ws", 0o755)
		h.cwd = ws
		h.tty = true
		h.stdin = "\n\n"
		if code := runInit(nil, d); code == 0 {
			t.Fatalf("init went on with a directory owned by another uid:\n%s", h.all())
		}
		if exists(h.cfgPathDefault()) {
			t.Error("a config was written")
		}
	})
}

func TestR681Guard(t *testing.T) {
	h := newIH(t)
	h.env["XDG_RUNTIME_DIR"] = h.dir("run", 0o700)
	if code := interactiveInit(h); code != 0 {
		t.Fatalf("exit %d\n%s", code, h.all())
	}
	env := func(k string) string {
		if k == "CIRAK_CONFIG" {
			return h.cfgPathDefault()
		}
		return ""
	}
	cfg, err := productionServiceDeps(env).load(serveFlags{})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AdminSocket != adminSocketOf(t, h) || cfg.AdminSocket == "" {
		t.Errorf("the service layer sees admin socket %q", cfg.AdminSocket)
	}
}

func TestR681AUserServiceCreatesTheRuntimeDirectoryAndTheForegroundCreatesTheSocketDirectory(t *testing.T) {
	data, err := renderUserUnit(userUnitOptions{Binary: "/usr/bin/cirak", ConfigPath: "/c.json"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(data, "RuntimeDirectory=cirak\n") || !strings.Contains(data, "RuntimeDirectoryMode=0700\n") {
		t.Errorf("the user unit does not create $XDG_RUNTIME_DIR/cirak:\n%s", data)
	}
	h := newServiceHarness(t)
	noUserManagerFor(h)
	run := filepath.Join(h.base, "run")
	if err := os.Mkdir(run, 0o700); err != nil {
		t.Fatal(err)
	}
	h.cfg.AdminSocket = filepath.Join(run, "cirak", "admin.sock")
	if code := runService("start", nil, h.deps()); code != 0 {
		t.Fatalf("start: %s", h.all())
	}
	if st, err := os.Lstat(filepath.Join(run, "cirak")); err != nil || st.Mode().Perm() != 0o700 {
		t.Errorf("the foreground start did not create the 0700 socket directory: %v %v", st, err)
	}
}

// ---- R2-8: the linger hint is skipped when linger is already on ----

func TestR681TheLingerHintIsSkippedWhenLingerIsOn(t *testing.T) {
	for name, tc := range map[string]struct {
		out     string
		err     error
		wantMsg bool
	}{
		"on":         {out: "Linger=yes\n", wantMsg: false},
		"off":        {out: "Linger=no\n", wantMsg: true},
		"garbage":    {out: "whatever\n", wantMsg: true},
		"unreadable": {err: os.ErrPermission, wantMsg: true},
	} {
		t.Run(name, func(t *testing.T) {
			h := newServiceHarness(t)
			h.runner.output["loginctl show-user 1000 -p Linger"] = tc.out
			if tc.err != nil {
				h.runner.errs["loginctl show-user 1000 -p Linger"] = tc.err
			}
			if code := runService("start", nil, h.deps()); code != 0 {
				t.Fatalf("start: %s", h.all())
			}
			if got := strings.Contains(h.out.String(), "loginctl enable-linger"); got != tc.wantMsg {
				t.Errorf("hint printed=%v want %v:\n%s", got, tc.wantMsg, h.out.String())
			}
			if !h.runner.has("output", "loginctl", "show-user", "1000", "-p", "Linger") {
				t.Errorf("linger was not asked with the fixed argv: %+v", h.runner.calls)
			}
			if hasShell(h.runner.calls) {
				t.Errorf("a shell ran: %+v", h.runner.calls)
			}
		})
	}
}

// ---- #678 P3-5: stop is exempt from the no-config gate ----

func TestR681StopStillWorksWithoutAConfigAndTokenRotateStaysGated(t *testing.T) {
	h := newServiceHarness(t)
	markedUserUnit(t, h)
	h.cfg.Path = ""
	h.runner.output["systemctl --user is-active cirak.service"] = "active\n"
	if code := runService("stop", []string{"--force"}, h.deps()); code != 0 {
		t.Fatalf("stop --force with no config: exit %d\n%s", code, h.all())
	}
	if !h.runner.has("run", "systemctl", "--user", "stop", "cirak.service") {
		t.Errorf("the marked unit was not stopped: %+v", h.runner.calls)
	}
	if strings.Contains(h.all(), noConfigWant) {
		t.Errorf("stop printed the no-config line:\n%s", h.all())
	}
	r := newRotHarness(t)
	r.cfg.Path = ""
	if code := r.rotate(); code == 0 || strings.TrimSpace(r.all()) != noConfigWant {
		t.Errorf("token rotate must stay gated: exit %d %q", code, r.all())
	}
}

// ---- #678 P3-6: the --yes hint refuses a symlinked prefix too ----

func TestR681TheNonInteractiveHintNeverSuggestsCreatingThroughASymlink(t *testing.T) {
	h := newIH(t)
	real := h.dir("real", 0o755)
	if err := os.Mkdir(filepath.Join(real, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(h.base, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(link, "sub", "new")
	a := h.yesArgs()
	a[2] = root
	if code := h.init(a...); code != 1 {
		t.Fatalf("exit %d\n%s", code, h.all())
	}
	out := h.out.String()
	if strings.Contains(out, "mkdir -m 0700") || strings.Contains(out, "install -d") {
		t.Errorf("a creation command through a symlink was printed:\n%s", out)
	}
	if !strings.Contains(out, "symbolic link") {
		t.Errorf("the output does not explain the symlink:\n%s", out)
	}
}

func noUserManagerFor(h *serviceHarness) {
	h.runner.errs["systemctl --user show-environment"] = os.ErrNotExist
}
