package main

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
)

// R676-FIX-4 (#695): the P2 and P3 findings of reviews #686 (B) and #687 (C) on PR #676. Fakes only: no real lsof,
// no real service manager, no network.

// ---- B P2-1: the macOS enumeration fallback is address-aware ----

func TestR695ASummaryEditToTheOtherAddressOnTheSamePortGetsNoCredential(t *testing.T) {
	for _, typed := range []string{"http://127.0.0.1:4196", "http://localhost:4196", "http://[::2]:4196"} {
		h := macHarness(t)
		h.ownerFn = func(int) ownerState { return ownerUnknown } // no /proc owner lookup, as on macOS
		ws := h.dir("ws", 0o755)
		h.tty = true
		h.stdin = strings.Join([]string{ws, "opencode", typed, ""}, "\n") + "\n"
		d := h.deps()
		d.ownPorts = func(context.Context) []ownPort { return []ownPort{{4196, "::1"}} } // the caller's own listener is on [::1]
		d.listenUID = func(int) int { return -1 }
		runInit(nil, d)
		if len(h.probeCalls) == 0 || strings.Contains(h.all(), "needs a terminal") {
			t.Fatalf("typed %s: the wizard did not run:\n%s", typed, h.all())
		}
		if !strings.Contains(h.all(), "4196") {
			t.Fatalf("typed %s: the typed URL was never reached:\n%s", typed, h.all())
		}
		for _, c := range h.probeCalls {
			if c.password != "" && strings.Contains(c.url, "4196") && !strings.Contains(c.url, "[::1]") {
				t.Fatalf("typed %s: the credential reached another address on the caller's port: %+v", typed, c)
			}
		}
	}
}

func TestR695TheEnumerationStillConfirmsTheSameAddress(t *testing.T) {
	for _, own := range []ownPort{{4196, "127.0.0.1"}, {4196, "::1"}} {
		h := macHarness(t)
		h.ownerFn = func(int) ownerState { return ownerUnknown }
		host := own.Host
		if host == "::1" {
			host = "[::1]"
		}
		h.server = serverOn(host+":4196", "envuser", "envpw")
		d := h.deps()
		d.ownPorts = func(context.Context) []ownPort { return []ownPort{own} }
		d.listenUID = func(int) int { return -1 }
		if code := runInit(h.s2yes(), d); code != 0 {
			t.Fatalf("%v: exit %d\n%s", own, code, h.all())
		}
		last := h.probeCalls[len(h.probeCalls)-1]
		if last.password != "envpw" || !strings.Contains(last.url, host+":4196") {
			t.Errorf("%v: the own listener did not get the credential at its own address: %+v", own, h.probeCalls)
		}
	}
}

func TestR695UrlIPNormalisesOnlyTheTwoLoopbackLiterals(t *testing.T) {
	for in, want := range map[string]string{
		"http://127.0.0.1:4196": "127.0.0.1", "http://[::1]:4196": "::1", "http://localhost:4196": "",
		"http://0.0.0.0:4196": "", "http://[::ffff:127.0.0.1]:4196": "", "http://127.0.0.2:4196": "", "::": "",
	} {
		if got := urlLoopbackIP(in); got != want {
			t.Errorf("urlLoopbackIP(%q) = %q, want %q", in, got, want)
		}
	}
}

// ---- B P3-1: a root's admin socket never lives under XDG_RUNTIME_DIR (the system unit has no RuntimeDirectory=) ----

func TestR695RootsAdminSocketIsUnderTheStateDirectoryNotTheRuntimeDirectory(t *testing.T) {
	w := &wizard{d: initDeps{uid: 0, goos: "linux", getenv: func(k string) string {
		if k == "XDG_RUNTIME_DIR" {
			return "/run/user/0"
		}
		return ""
	}}}
	if got, want := w.adminSocketPath("/root/.local/state"), "/root/.local/state/cirak/run/admin.sock"; got != want {
		t.Errorf("root admin socket %q, want %q", got, want)
	}
	w.d.uid = 1000
	if got, want := w.adminSocketPath("/home/u/.local/state"), "/run/user/0/cirak/admin.sock"; got != want {
		t.Errorf("a normal user keeps the runtime directory: %q, want %q", got, want)
	}
}

// ---- C F1: lsof is asked for the caller's listeners only (-a) and the parser drops other uids ----

func TestR695LsofIsAndedAndNumericAndAForeignUidRowIsNeverOwn(t *testing.T) {
	var argv []string
	run := func(_ context.Context, name string, args ...string) ([]byte, error) {
		argv = append([]string{name}, args...)
		// a selector OR (lsof without -a) would print the other user's listener too: the parser must drop it
		return []byte("COMMAND PID USER FD TYPE DEVICE SIZE/OFF NODE NAME\n" +
			"opencode 1 501 1u IPv4 0 0t0 TCP 127.0.0.1:4196 (LISTEN)\n" +
			"opencode 2 502 1u IPv4 0 0t0 TCP 127.0.0.1:4197 (LISTEN)\n" +
			"opencode 3 bob 1u IPv4 0 0t0 TCP 127.0.0.1:4198 (LISTEN)\n" +
			"opencode 4 0 1u IPv6 0 0t0 TCP [::1]:4199 (LISTEN)\n"), nil
	}
	got := productionOwnPorts(501, "darwin", run)(context.Background())
	if !reflect.DeepEqual(got, []ownPort{{4196, "127.0.0.1"}}) {
		t.Fatalf("another user's listener is in the own list: %v", got)
	}
	has := map[string]bool{}
	for _, a := range argv {
		has[a] = true
	}
	if !has["-a"] || !has["-l"] {
		t.Errorf("lsof must AND its selectors (-a) and print numeric uids (-l): %v", argv)
	}
}

func TestR695AForeignUidRowGetsNoCredentialEndToEnd(t *testing.T) {
	h := macHarness(t)
	h.ownerFn = func(int) ownerState { return ownerUnknown }
	d := h.deps()
	d.ownPorts = productionOwnPorts(os.Geteuid(), "darwin", func(context.Context, string, ...string) ([]byte, error) {
		return []byte("opencode 9 " + "424242" + " 1u IPv4 0 0t0 TCP 127.0.0.1:4196 (LISTEN)\n"), nil
	})
	d.listenUID = func(int) int { return -1 }
	runInit(h.s2yes(), d)
	for _, c := range h.probeCalls {
		if c.password != "" {
			t.Fatalf("a credential reached another user's listener: %+v", c)
		}
	}
}

// ---- C F2 / F3: the new workspace root is created 0700 and secured without following a swapped-in symlink ----

func TestR695TheRootIsCreatedWithModeZeroSevenHundredAndSecuredAgainstAStrippingUmask(t *testing.T) {
	old := syscall.Umask(0)
	defer syscall.Umask(old)
	var atHook os.FileMode
	newDirHook = func(p string) {
		if st, err := os.Lstat(p); err == nil {
			atHook = st.Mode().Perm()
		}
	}
	defer func() { newDirHook = nil }()
	dir := t.TempDir()
	root := filepath.Join(dir, "ws")
	if err := createPrivateRoot(root, os.Geteuid()); err != nil {
		t.Fatal(err)
	}
	if atHook != 0o700 {
		t.Errorf("the directory existed with mode %o before it was secured, want 0700 from the start", atHook)
	}
	if st, _ := os.Lstat(root); st.Mode().Perm() != 0o700 {
		t.Errorf("mode %o", st.Mode().Perm())
	}
	syscall.Umask(0o300) // a umask that strips the owner's bits: Mkdir alone leaves 0400
	root2 := filepath.Join(dir, "ws2")
	if err := createPrivateRoot(root2, os.Geteuid()); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Lstat(root2); st.Mode().Perm() != 0o700 {
		t.Errorf("a stripping umask left mode %o, want 0700", st.Mode().Perm())
	}
}

func TestR695ASymlinkSwappedInAfterMkdirIsNeverChmodded(t *testing.T) {
	dir := t.TempDir()
	victim := filepath.Join(dir, "victim")
	if err := os.Mkdir(victim, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(victim, 0o755); err != nil {
		t.Fatal(err)
	}
	newDirHook = func(p string) { // the attacker swaps the new directory for a symlink to a directory the caller owns
		_ = os.Remove(p)
		_ = os.Symlink(victim, p)
	}
	defer func() { newDirHook = nil }()
	err := createPrivateRoot(filepath.Join(dir, "ws"), os.Geteuid())
	if err == nil {
		t.Error("the swap was not noticed")
	}
	if st, _ := os.Stat(victim); st.Mode().Perm() != 0o755 {
		t.Errorf("the symlink target's mode was changed to %o", st.Mode().Perm())
	}
}

// ---- C F4: the unit's CIRAK_CONFIG line must be a line, not a comment ----

func TestR695ACommentedConfigLineDoesNotSuppressTheWarning(t *testing.T) {
	home := t.TempDir()
	cfg := filepath.Join(home, "cirak.json")
	unit := filepath.Join(home, ".config", "systemd", "user", "cirak.service")
	if err := os.MkdirAll(filepath.Dir(unit), 0o755); err != nil {
		t.Fatal(err)
	}
	env := func(string) string { return "" }
	homeFn := func() (string, error) { return home, nil }
	write := func(body string) {
		if err := os.WriteFile(unit, []byte("# "+userServiceMarker+"\n"+body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("[Service]\n# Environment=CIRAK_CONFIG=" + cfg + "\n")
	if isOwnUserService(cfg, env, homeFn) {
		t.Error("a commented-out Environment line was accepted")
	}
	write("[Service]\n  Environment=CIRAK_CONFIG=" + cfg + "x\n")
	if isOwnUserService(cfg, env, homeFn) {
		t.Error("a longer path with the same prefix was accepted")
	}
	write("[Service]\nEnvironment=CIRAK_CONFIG=" + cfg + "\n")
	if !isOwnUserService(cfg, env, homeFn) {
		t.Error("the real line was refused")
	}
}

// ---- C F5: the replace question names the lifecycle file when one exists ----

func TestR695TheReplaceQuestionNamesTheLifecycleFile(t *testing.T) {
	h := newIH(t)
	p := existingConfig(t, h)
	lc := filepath.Join(filepath.Dir(p), "lifecycle.json")
	if err := os.WriteFile(lc, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.tty = true
	h.stdin = "n\n"
	h.init()
	if !strings.Contains(h.out.String(), lc) {
		t.Errorf("the question does not name %s:\n%s", lc, h.out.String())
	}
}

// ---- B P3-3: notOurs tells an unreadable service file from an absent one ----

func TestR695NotOursSaysWhenTheServiceFileCannotBeReadAndWhenItIsAbsent(t *testing.T) {
	dir := t.TempDir()
	old := systemUnitDir
	systemUnitDir = dir
	defer func() { systemUnitDir = old }()
	s := &service{}
	s.d.uid, s.d.userName = 0, "root"
	msg, ok := s.notOurs(serviceSystemdSystem)
	if !ok || !strings.Contains(msg, "no service file at") {
		t.Errorf("an absent file: %q %v", msg, ok)
	}
	// a directory where the file should be: ReadFile fails with a non-"not exist" error, as EACCES would
	if err := os.Mkdir(filepath.Join(dir, s.unitFileName(serviceSystemdSystem)), 0o755); err != nil {
		t.Fatal(err)
	}
	msg, ok = s.notOurs(serviceSystemdSystem)
	if !ok || strings.Contains(msg, "no service file") || !strings.Contains(msg, "could not be read") {
		t.Errorf("an unreadable file was reported as absent: %q %v", msg, ok)
	}
}

func TestR695ADirectoryNotOwnedByTheCallerIsRefusedBeforeItsModeIsSet(t *testing.T) {
	err := createPrivateRoot(filepath.Join(t.TempDir(), "ws"), os.Geteuid()+4242)
	if err == nil || !strings.Contains(err.Error(), "not owned by you") {
		t.Errorf("a directory owned by another uid was accepted: %v", err)
	}
}
