package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// rc.2 findings R2-3 and R2-4 and the "noise" item (issue #675): the caller's own OpenCode on ANY loopback port, a
// missing workspace root created (or a correct sudo hint and a re-ask), and one line when there is no config. Fakes
// only: proc text, an lsof runner, the uid, the owner lookup and OpenCode.

const procHead = "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n"

func procLine(addr string, port int, st string, uid int) string {
	return fmt.Sprintf("   0: %s:%04X 00000000:0000 %s 00000000:00000000 00:00000000 00000000 %5d        0 12345 1 0000000000000000 100 0 0 10 0\n", addr, port, st, uid)
}

// ---- R2-3: enumerate the caller's own loopback listeners ----

func TestR23ProcNetOwnPortsKeepsOnlyTheCallersLoopbackListeners(t *testing.T) {
	text := procHead +
		procLine("0100007F", 4196, "0A", 1000) + // own, loopback IPv4
		procLine("0100007F", 4096, "0A", 0) + // foreign
		procLine("0100007F", 5000, "0A", 1001) + // another user
		procLine("0A00A8C0", 6000, "0A", 1000) + // own but a LAN address
		procLine("00000000", 7000, "0A", 1000) + // own but the wildcard: not a loopback listener
		procLine("0100007F", 8000, "01", 1000) + // own, not LISTEN
		procLine("00000000000000000000000001000000", 4300, "0A", 1000) + // own, ::1
		procLine("0000000000000000FFFF00000100007F", 4301, "0A", 1000) + // own, ::ffff:127.0.0.1
		procLine("0100007F", 4196, "0A", 1000) // duplicate
	got := procNetOwnPorts(text, 1000)
	if !reflect.DeepEqual(got, []ownPort{{4196, "127.0.0.1"}, {4300, "::1"}, {4301, "127.0.0.1"}}) {
		t.Fatalf("got %v (own, loopback, LISTEN, sorted, once)", got)
	}
	if got := procNetOwnPorts(text, 0); !reflect.DeepEqual(got, []ownPort{{4096, "127.0.0.1"}}) {
		t.Errorf("as root: got %v, want only root's own 4096", got)
	}
	if got := procNetOwnPorts(procHead+strings.Replace(procLine("0100007F", 4196, "0A", 1000), " 1000 ", "  xx  ", 1), 1000); len(got) != 0 {
		t.Errorf("a bad uid column was taken for ours: %v", got)
	}
	if got := procNetOwnPorts(procHead+procLine("0100007F", 0, "0A", 1000)+procLine("0100007F", 70000, "0A", 1000), 1000); len(got) != 0 {
		t.Errorf("an impossible port was returned: %v", got)
	}
}

func TestR23ParseLsofPortsKeepsOnlyLoopbackListeners(t *testing.T) {
	out := `COMMAND   PID USER   FD   TYPE DEVICE SIZE/OFF NODE NAME
opencode 1234 501  12u  IPv4 0x1      0t0  TCP 127.0.0.1:4196 (LISTEN)
opencode 1234 501  13u  IPv6 0x2      0t0  TCP [::1]:4197 (LISTEN)
node     2222 501  14u  IPv4 0x3      0t0  TCP *:5000 (LISTEN)
node     2222 501  15u  IPv4 0x4      0t0  TCP 192.168.1.5:5001 (LISTEN)
node     2222 501  16u  IPv4 0x5      0t0  TCP 127.0.0.1:5002->127.0.0.1:6000 (ESTABLISHED)
node     2222 501  17u  IPv4 0x6      0t0  TCP localhost:4198 (LISTEN)
node     2222 501  18u  IPv4 0x6      0t0  TCP 127.0.0.1:4196 (LISTEN)
junk line
`
	if got := parseLsofPorts(out, 501); !reflect.DeepEqual(got, []ownPort{{4196, "127.0.0.1"}, {4197, "::1"}, {4198, "127.0.0.1"}}) {
		t.Fatalf("got %v", got)
	}
}

func TestR23ProductionOwnPortsUsesAFixedLsofArgvOnMacAndProcOnLinux(t *testing.T) {
	var calls [][]string
	run := func(_ context.Context, name string, args ...string) ([]byte, error) {
		calls = append(calls, append([]string{name}, args...))
		return []byte("opencode 1 501 1u IPv4 0 0t0 TCP 127.0.0.1:4196 (LISTEN)\n"), nil
	}
	got := productionOwnPorts(501, "darwin", run)(context.Background())
	if !reflect.DeepEqual(got, []ownPort{{4196, "127.0.0.1"}}) {
		t.Fatalf("got %v", got)
	}
	if len(calls) != 1 || !reflect.DeepEqual(calls[0], []string{"lsof", "-n", "-P", "-l", "-a", "-iTCP", "-sTCP:LISTEN", "-u", "501"}) {
		t.Fatalf("lsof argv: %v", calls)
	}
	for _, c := range calls {
		for _, a := range c {
			if strings.ContainsAny(a, " ;&|$`\n") && a != "-iTCP" {
				t.Errorf("a shell metacharacter in argv %q", a)
			}
		}
	}
	failing := func(context.Context, string, ...string) ([]byte, error) { return nil, fmt.Errorf("no lsof") }
	if got := productionOwnPorts(501, "darwin", failing)(context.Background()); len(got) != 0 {
		t.Errorf("a failing lsof gave ports: %v", got)
	}
	huge := func(context.Context, string, ...string) ([]byte, error) {
		return []byte(strings.Repeat("opencode 1 501 1u IPv4 0 0t0 TCP 127.0.0.1:4196 (LISTEN)\n", 100000)), nil
	}
	if got := productionOwnPorts(501, "darwin", huge)(context.Background()); len(got) > maxOwnPorts {
		t.Errorf("unbounded output gave %d ports (cap %d)", len(got), maxOwnPorts)
	}
	if got := productionOwnPorts(501, "windows", run)(context.Background()); len(got) != 0 {
		t.Errorf("an unsupported platform gave ports: %v", got)
	}
}

func TestR23OwnServerOnANonDefaultPortIsFoundAndSelected(t *testing.T) {
	h := newIH(t)
	h.owner = map[int]ownerState{4096: ownerForeign, 4097: ownerForeign, 4196: ownerSame}
	h.server = func(u, user, pw string) openCodeProbe {
		if strings.Contains(u, ":4196") {
			return openCodeProbe{Reachable: true}
		}
		return openCodeProbe{}
	}
	d := h.deps()
	d.ownPorts = func(context.Context) []ownPort { return []ownPort{{4196, "127.0.0.1"}} }
	if code := runInit(h.s2yes(), d); code != 0 {
		t.Fatalf("exit %d\n%s", code, h.all())
	}
	if !strings.Contains(h.configJSON(), `"url": "http://127.0.0.1:4196"`) {
		t.Errorf("the own server on 4196 is not in the config:\n%s", h.configJSON())
	}
	for _, c := range h.probeCalls {
		if strings.Contains(c.url, ":4096") || strings.Contains(c.url, ":4097") {
			t.Errorf("a foreign-owned server was probed: %+v", c)
		}
		if c.user != "" || c.password != "" {
			t.Errorf("a credential was sent while detecting: %+v", c)
		}
	}
	if !strings.Contains(h.all(), "owned by another user") {
		t.Errorf("the foreign servers were not listed:\n%s", h.all())
	}
}

func TestR23OnlyTheCallersOwnListenersAreProbedAndTheBoundHolds(t *testing.T) {
	h := newIH(t)
	h.owner = map[int]ownerState{}
	many := make([]ownPort, 0, 200)
	for p := 20000; p < 20200; p++ {
		many = append(many, ownPort{p, "127.0.0.1"})
		h.owner[p] = ownerSame
	}
	d := h.deps()
	d.ownPorts = func(context.Context) []ownPort { return many }
	runInit(h.s2yes(), d)
	probed := 0
	for _, c := range h.probeCalls {
		if strings.Contains(c.url, ":2") {
			probed++
		}
	}
	if probed == 0 || probed > maxOwnProbes {
		t.Fatalf("probed %d enumerated ports, want 1..%d", probed, maxOwnProbes)
	}
	for _, c := range h.probeCalls {
		if !strings.HasPrefix(c.url, "http://127.0.0.1:") {
			t.Errorf("a non-loopback URL was probed: %q", c.url)
		}
	}
}

func TestR23NoOwnServerMeansNoDefaultPromptAndASummaryReason(t *testing.T) {
	h := newIH(t)
	ws := h.dir("ws", 0o755)
	h.tty = true
	h.owner = map[int]ownerState{4096: ownerForeign}
	h.stdin = strings.Join([]string{ws, "127.0.0.1:4197", ""}, "\n") + "\n"
	if code := h.init(); code != 0 {
		t.Fatalf("exit %d\n%s", code, h.all())
	}
	if strings.Contains(h.out.String(), "OpenCode URL [http://127.0.0.1:4096]") {
		t.Errorf("the prompt defaulted to the foreign-owned server:\n%s", h.out.String())
	}
	if !strings.Contains(h.out.String(), "none of yours was found") {
		t.Errorf("the screen does not say that no OpenCode of yours was found:\n%s", h.out.String())
	}
	if strings.Contains(s2Summary(h), "4096") {
		t.Errorf("the summary shows the foreign server:\n%s", s2Summary(h))
	}
}

func TestR23WhenNothingAtAllListensTheOldDefaultStays(t *testing.T) {
	h := newIH(t)
	ws := h.dir("ws", 0o755)
	h.tty = true
	h.owner = map[int]ownerState{}
	h.stdin = strings.Join([]string{ws, "", ""}, "\n") + "\n"
	if code := h.init(); code != 0 {
		t.Fatalf("exit %d\n%s", code, h.all())
	}
	if !strings.Contains(h.out.String(), "OpenCode URL [http://127.0.0.1:4096]") {
		t.Errorf("with no listener at all the default prompt is unchanged:\n%s", h.out.String())
	}
}

// ---- R2-4: a missing workspace root ----

func rootAnswers(h *ih, lines ...string) { h.stdin = strings.Join(lines, "\n") + "\n" }

func TestR24AMissingRootIsCreatedAfterYesWithMode0700(t *testing.T) {
	for _, answer := range []string{"Y", "y", ""} {
		h := newIH(t)
		parent := h.dir("parent", 0o755)
		root := filepath.Join(parent, "ws")
		h.tty = true
		rootAnswers(h, root, answer, "")
		if code := h.init(); code != 0 {
			t.Fatalf("answer %q: exit %d\n%s", answer, code, h.all())
		}
		st, err := os.Lstat(root)
		if err != nil || !st.IsDir() || st.Mode().Perm() != 0o700 {
			t.Fatalf("answer %q: root not created 0700: %v %v", answer, st, err)
		}
		if !strings.Contains(h.out.String(), "[Y/n]") || !strings.Contains(readF(t, h.cfgPathDefault()), root) {
			t.Errorf("answer %q: no question or the root is not in the config:\n%s", answer, h.out.String())
		}
	}
}

func TestR24NoLeavesTheRootAbsentAndReAsks(t *testing.T) {
	h := newIH(t)
	parent := h.dir("parent", 0o755)
	missing := filepath.Join(parent, "ws")
	good := h.dir("good", 0o755)
	h.tty = true
	rootAnswers(h, missing, "n", good, "")
	if code := h.init(); code != 0 {
		t.Fatalf("exit %d: the whole init was aborted instead of re-asking\n%s", code, h.all())
	}
	if exists(missing) {
		t.Error("a directory the operator refused was created")
	}
	if !strings.Contains(readF(t, h.cfgPathDefault()), good) {
		t.Errorf("the second answer is not the root:\n%s", readF(t, h.cfgPathDefault()))
	}
}

func TestR24OnlyOneLevelIsCreatedAndAMissingParentGetsTheSudoHint(t *testing.T) {
	h := newIH(t)
	base := h.dir("parent", 0o755)
	deep := filepath.Join(base, "a", "b")
	good := h.dir("good", 0o755)
	h.tty = true
	rootAnswers(h, deep, good, "")
	if code := h.init(); code != 0 {
		t.Fatalf("exit %d\n%s", code, h.all())
	}
	if exists(filepath.Join(base, "a")) {
		t.Error("a missing parent was created (no -p beyond one level)")
	}
	if !strings.Contains(h.out.String(), "sudo install -d -o "+h.opName+" -g ") || !strings.Contains(h.out.String(), "-m 0700 "+shq(deep)) {
		t.Errorf("no sudo install -d hint for a missing parent:\n%s", h.out.String())
	}
}

func TestR24AnUnwritableParentPrintsTheSudoInstallHintAndReAsks(t *testing.T) {
	h := newIH(t)
	parent := h.dir("parent", 0o755)
	root := filepath.Join(parent, "ws")
	good := h.dir("good", 0o755)
	h.tty = true
	rootAnswers(h, root, good, "")
	d := h.deps()
	d.canWrite = func(string) bool { return false }
	if code := runInit(nil, d); code != 0 {
		t.Fatalf("exit %d: init aborted instead of re-asking\n%s", code, h.all())
	}
	want := "sudo install -d -o " + h.opName + " -g operators -m 0700 " + shq(root)
	if !strings.Contains(h.out.String(), want) {
		t.Errorf("the hint is wrong, want %q:\n%s", want, h.out.String())
	}
	if exists(root) {
		t.Error("the root was created although the parent is not writable")
	}
	if !strings.Contains(readF(t, h.cfgPathDefault()), good) {
		t.Errorf("the re-asked root is not used:\n%s", readF(t, h.cfgPathDefault()))
	}
}

func TestR24TheOldChownSetfaclAdviceNeverAppearsForAnOperatorUser(t *testing.T) {
	for name, run := range map[string]func(h *ih, parent string) int{
		"interview, parent writable": func(h *ih, parent string) int {
			h.tty = true
			rootAnswers(h, filepath.Join(parent, "ws"), "n", h.dir("good", 0o755), "")
			return h.init()
		},
		"flag, root missing": func(h *ih, parent string) int {
			return h.init("--yes", "--root", filepath.Join(parent, "ws"), "--session", "ses_one", "--token-file", filepath.Join(h.base, "cfg", "token"), "--config", h.cfgPath())
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newIH(t)
			run(h, h.dir("parent", 0o755))
			for _, banned := range []string{"chown root:", "setfacl", "chmod 0710"} {
				if strings.Contains(h.all(), banned) {
					t.Errorf("the operator-mode output contains %q:\n%s", banned, h.all())
				}
			}
		})
	}
}

func TestR24ARelativeOrSymlinkedMissingRootIsStillRefused(t *testing.T) {
	h := newIH(t)
	real := h.dir("real", 0o755)
	link := filepath.Join(h.base, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(real, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	good := h.dir("good", 0o755)
	h.tty = true
	// the symlink is above an existing, writable parent: only the prefix check stops the creation through it
	rootAnswers(h, "relative/dir", filepath.Join(link, "sub", "new"), good, "")
	if code := h.init(); code != 0 {
		t.Fatalf("exit %d\n%s", code, h.all())
	}
	if exists(filepath.Join(real, "sub", "new")) {
		t.Error("a directory was created through a symlink")
	}
	if exists("relative") {
		t.Error("a relative directory was created")
	}
}

// ---- noise: one line when there is no config ----

const noConfigWant = "no config: run cirak init"

func TestR2NoConfigOneLineForEveryPerUserCommand(t *testing.T) {
	for _, sub := range []string{"start", "status"} { // stop is exempt (#678 P3-5): see TestR681StopStillWorksWithoutAConfig...
		h := newServiceHarness(t)
		h.cfg.Path = ""
		if code := runService(sub, nil, h.deps()); code == 0 {
			t.Errorf("%s with no config exited 0", sub)
		}
		if got := strings.TrimSpace(h.all()); got != noConfigWant {
			t.Errorf("%s printed %q, want exactly the one line", sub, got)
		}
		if len(h.runner.calls) != 0 {
			t.Errorf("%s touched the service manager with no config: %+v", sub, h.runner.calls)
		}
	}
	// root (#678 P3-3): the same one line, and no root warning in front of it
	rh := newServiceHarness(t)
	rh.cfg.Path = ""
	rh.uid = 0
	if code := runService("status", nil, rh.deps()); code == 0 || strings.TrimSpace(rh.all()) != noConfigWant {
		t.Errorf("root status with no config: exit %d, printed %q", code, rh.all())
	}
	c := newConnectHarness(t)
	c.cfg.Path = ""
	if code := c.run(); code == 0 {
		t.Error("connect with no config exited 0")
	}
	if got := strings.TrimSpace(c.out.String() + c.errb.String()); got != noConfigWant {
		t.Errorf("connect printed %q", got)
	}
	r := newRotHarness(t)
	r.cfg.Path = ""
	if code := r.rotate(); code == 0 {
		t.Error("token rotate with no config exited 0")
	}
	if got := strings.TrimSpace(r.all()); got != noConfigWant {
		t.Errorf("token rotate printed %q", got)
	}
}

func TestR2NoConfigButAnExplicitSourceKeepsWorkingAsToday(t *testing.T) {
	// the H6 explicit environment (no file, the daemon's own variables) and an explicit --config both stay as before
	h := newServiceHarness(t)
	h.cfg.Path = ""
	h.cfg.EnvConfigured = true
	if code := runService("status", nil, h.deps()); code != 0 || !strings.Contains(h.out.String(), "listen:") {
		t.Fatalf("status with an explicit environment: exit %d\n%s", code, h.all())
	}
	h2 := newServiceHarness(t)
	h2.cfg.Path = ""
	if code := runService("status", []string{"--config", filepath.Join(h2.base, "x.json")}, h2.deps()); code != 0 || strings.Contains(h2.all(), noConfigWant) {
		t.Fatalf("status with an explicit --config: exit %d\n%s", code, h2.all())
	}
	r := newRotHarness(t)
	r.cfg.Path = ""
	r.cfg.EnvConfigured = true
	if code := r.rotate(); code == 0 || strings.Contains(r.all(), noConfigWant) || !strings.Contains(r.all(), "no config file") {
		t.Errorf("token rotate with an explicit environment keeps its own refusal: exit %d\n%s", code, r.all())
	}
}

func TestR2DoctorWithNoConfigIsOneLineUnlessAnExplicitSourceIsGiven(t *testing.T) {
	home := t.TempDir()
	old := systemConfigPath
	systemConfigPath = filepath.Join(home, "no-system-config.json")
	t.Cleanup(func() { systemConfigPath = old })
	h := &dh{t: t, env: map[string]string{"XDG_CONFIG_HOME": filepath.Join(home, "xdg"), "HOME": home}, listen: true}
	if code := runDoctor(nil, h.deps()); code == 0 {
		t.Fatalf("doctor with no config exited 0:\n%s", h.all())
	}
	if got := strings.TrimSpace(h.out.String() + h.err.String()); got != noConfigWant {
		t.Errorf("doctor printed %q, want exactly the one line", got)
	}
	// the H6 explicit environment keeps the checks running
	h2 := &dh{t: t, env: map[string]string{"XDG_CONFIG_HOME": filepath.Join(home, "xdg"), "HOME": home, "CIRAK_ALLOWED_ROOTS": home, "CIRAK_TOKEN_FILE": filepath.Join(home, "tok")}, listen: true}
	runDoctor(nil, h2.deps())
	if strings.Contains(h2.all(), noConfigWant) {
		t.Errorf("doctor refused although the environment is explicit:\n%s", h2.all())
	}
}

func TestR2ConnectNoConfigButExplicitEnvironmentExplainsAsToday(t *testing.T) {
	c := newConnectHarness(t)
	c.cfg.Path = ""
	c.env["CIRAK_ALLOWED_ROOTS"] = c.root
	if code := c.run(); code != 0 || !strings.Contains(c.out.String(), "cannot reach 127.0.0.1") {
		t.Fatalf("connect with an explicit environment: exit %d\n%s%s", code, c.out.String(), c.errb.String())
	}
}

func TestR23AnEnumeratedPortWithAKnownDifferentOwnerIsNeverProbed(t *testing.T) {
	h := newIH(t)
	h.owner = map[int]ownerState{4300: ownerForeign, 4302: ownerNone}
	d := h.deps()
	d.ownPorts = func(context.Context) []ownPort { return []ownPort{{4300, "127.0.0.1"}, {4302, "127.0.0.1"}} }
	runInit(h.s2yes(), d)
	for _, c := range h.probeCalls {
		if strings.Contains(c.url, ":4300") || strings.Contains(c.url, ":4302") {
			t.Errorf("a listener that is not the caller's was probed: %+v", c)
		}
	}
}
