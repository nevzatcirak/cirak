//go:build unix

package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/config"
)

// ADR-032 S1 (items 3 and 8, D54): the private path chain in config check and doctor, `doctor --fix`, and `doctor.acknowledge`.

func chmodT(t *testing.T, p string, m fs.FileMode) {
	t.Helper()
	if err := os.Chmod(p, m); err != nil {
		t.Fatal(err)
	}
}

// chainedLockDir points writer.lock_dir at <fixture>/home/.local/state/cirak-locks with home 0755, .local 0775, .local/state 0775 and
// a 0700 leaf: the live rc.3/rc.4 layout.
func chainedLockDir(t *testing.T, h *dh) (local, state, leaf string) {
	t.Helper()
	home := filepath.Join(h.f.dir, "home")
	local = filepath.Join(home, ".local")
	state = filepath.Join(local, "state")
	leaf = filepath.Join(state, "cirak-locks")
	if err := os.MkdirAll(leaf, 0o700); err != nil {
		t.Fatal(err)
	}
	chmodT(t, home, 0o755)
	chmodT(t, local, 0o775)
	chmodT(t, state, 0o775)
	chmodT(t, leaf, 0o700)
	h.f.write(t, strings.Replace(cleanConfig, `"lock_dir":"@LOCKS@"`, `"lock_dir":"`+leaf+`"`, 1))
	return local, state, leaf
}

func permOf(t *testing.T, p string) fs.FileMode {
	t.Helper()
	info, err := os.Lstat(p)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode().Perm()
}

func TestS1DoctorNamesTheChainComponentsNotTheLeaf(t *testing.T) {
	h := newDH(t)
	local, state, leaf := chainedLockDir(t, h)
	if code := h.run("--config", h.f.cfg); code != 2 {
		t.Fatalf("exit %d\n%s", code, h.all())
	}
	out := h.all()
	for _, want := range []string{local + " is group- or other-writable (mode 0775)", state + " is group- or other-writable (mode 0775)", "cirak doctor --fix"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, leaf+" is group") || strings.Contains(out, leaf+" must") {
		t.Errorf("the 0700 leaf is named:\n%s", out)
	}
}

func TestS1DoctorFixYesAppliesGoWAndRechecks(t *testing.T) {
	h := newDH(t)
	local, state, _ := chainedLockDir(t, h)
	h.stdin = "y\ny\n"
	if code := h.run("--config", h.f.cfg, "--fix"); code != 0 {
		t.Fatalf("exit %d after the fix\n%s", code, h.all())
	}
	if permOf(t, local) != 0o755 || permOf(t, state) != 0o755 {
		t.Fatalf("modes after the fix: %o %o (want 0755: only go-w)", permOf(t, local), permOf(t, state))
	}
	out := h.all()
	for _, want := range []string{"chmod go-w " + local + "? [y/N]", "fixed: " + local + " 0775 -> 0755", "fixed: " + state + " 0775 -> 0755", "re-check", "result: all checks pass"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

func TestS1DoctorFixDeclinedKeepsTheRefusal(t *testing.T) {
	h := newDH(t)
	local, state, _ := chainedLockDir(t, h)
	h.stdin = "n\n\n" // an empty answer is the default No
	if code := h.run("--config", h.f.cfg, "--fix"); code != 2 {
		t.Fatalf("exit %d after a declined fix\n%s", code, h.all())
	}
	if permOf(t, local) != 0o775 || permOf(t, state) != 0o775 {
		t.Fatal("a declined fix changed a mode")
	}
	if !strings.Contains(h.all(), "skipped: "+local) || !strings.Contains(h.all(), "skipped: "+state) {
		t.Errorf("the declined components are not listed:\n%s", h.all())
	}
}

func TestS1DoctorFixYesFlagAndDryRun(t *testing.T) {
	h := newDH(t)
	local, state, _ := chainedLockDir(t, h)
	if code := h.run("--config", h.f.cfg, "--fix", "--dry-run"); code != 2 {
		t.Fatalf("dry-run exit %d\n%s", code, h.all())
	}
	if permOf(t, local) != 0o775 || !strings.Contains(h.all(), "would chmod go-w "+local) {
		t.Fatalf("dry-run changed a mode or did not list it:\n%s", h.all())
	}
	h2 := newDH(t)
	h2.f = h.f
	if code := h2.run("--config", h.f.cfg, "--fix", "--yes"); code != 0 {
		t.Fatalf("--yes exit %d\n%s", code, h2.all())
	}
	if permOf(t, local) != 0o755 || permOf(t, state) != 0o755 || strings.Contains(h2.all(), "[y/N]") {
		t.Fatalf("--yes did not apply without a prompt:\n%s", h2.all())
	}
	h3 := newDH(t)
	if code := h3.run("--yes"); code != 2 || !strings.Contains(h3.all(), "--yes and --dry-run need --fix") {
		t.Fatalf("--yes without --fix: exit %d\n%s", code, h3.all())
	}
}

func TestS1DoctorFixNeverTouchesAComponentThatIsNotYours(t *testing.T) {
	h := newDH(t)
	local, state, _ := chainedLockDir(t, h)
	old := fileOwnerFn
	fileOwnerFn = func(info fs.FileInfo) (uint32, bool) {
		if info.Name() == ".local" {
			return uint32(os.Geteuid() + 4242), true // another account's group-writable directory: named, never offered
		}
		return old(info)
	}
	t.Cleanup(func() { fileOwnerFn = old })
	if code := h.run("--config", h.f.cfg, "--fix", "--yes"); code != 2 {
		t.Fatalf("exit %d\n%s", code, h.all())
	}
	if permOf(t, local) != 0o775 {
		t.Fatal("a component of another account was chmodded")
	}
	if permOf(t, state) != 0o755 || !strings.Contains(h.all(), "not yours; ask its owner: "+local) {
		t.Fatalf("own component not fixed or foreign one not named:\n%s", h.all())
	}
}

func TestS1ConfigCheckChecksTheConsolePaths(t *testing.T) {
	f := newFixture(t)
	f.write(t, cleanConfig)
	open := filepath.Join(f.dir, "shared")
	if err := os.MkdirAll(filepath.Join(open, "console"), 0o700); err != nil {
		t.Fatal(err)
	}
	chmodT(t, open, 0o775)
	for _, key := range []string{"CIRAK_CONSOLE_GATE_SECRET_FILE", "CIRAK_CONSOLE_TLS_KEY", "CIRAK_CONSOLE_TLS_CERT", "CIRAK_CONSOLE_SOCKET"} {
		env := map[string]string{key: filepath.Join(open, "console", "x")}
		out, code := check(t, f, env, "--config", f.cfg)
		if code != 2 || !strings.Contains(out, open+" is group- or other-writable") {
			t.Errorf("%s: exit %d, the console path chain is not checked:\n%s", key, code, out)
		}
	}
}

func TestS1AcknowledgeKeyIsInTheSchema(t *testing.T) {
	k, ok := config.Lookup("doctor.acknowledge")
	if !ok || k.Env != "CIRAK_DOCTOR_ACKNOWLEDGE" || k.Kind != config.List || k.List != config.Comma || !k.Guarded || k.Secret {
		t.Fatalf("doctor.acknowledge: %+v %v", k, ok)
	}
}

func TestS1AcknowledgeUnknownTokenIsARefusal(t *testing.T) {
	f := newFixture(t)
	f.write(t, strings.Replace(cleanConfig, `}}`, `},"doctor":{"acknowledge":["shared_account","everything"]}}`, 1))
	out, code := check(t, f, nil, "--config", f.cfg)
	if code != 2 || !strings.Contains(out, `doctor.acknowledge: unknown token "everything"`) {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	f.write(t, strings.Replace(cleanConfig, `}}`, `},"doctor":{"acknowledge":["shared_account"]}}`, 1))
	if out, code := check(t, f, nil, "--config", f.cfg); code != 0 {
		t.Fatalf("a known token: exit %d:\n%s", code, out)
	}
}

func TestS1AcknowledgedSharedAccount(t *testing.T) {
	useFakeClaudeCaller(t)
	c := newCSCheck(t)
	_ = os.MkdirAll(filepath.Join(c.f.home, ".ssh"), 0o700)
	c.env["CIRAK_DOCTOR_ACKNOWLEDGE"] = "shared_account"
	rep, out := runClaudeDoctor(t, c, nil, execFixed)
	if rep.warnings != 0 || rep.refused != 0 || !strings.Contains(out, "acknowledged: shared_account (this account holds ~/.ssh; the Claude read tools could reach them)") {
		t.Fatalf("warnings %d:\n%s", rep.warnings, out)
	}
	// --no-ack: the raw warning and the acknowledgement state
	var buf strings.Builder
	rep2 := &report{out: &buf}
	checkClaudeSingleUserHost(rep2, func(k string) string { return c.env[k] }, doctorDeps{uid: fakeUID, claudeRun: execFixed, noAck: true})
	if rep2.warnings != 1 || !strings.Contains(buf.String(), "this account holds ~/.ssh") || !strings.Contains(buf.String(), "acknowledgement: shared_account is configured (not applied: --no-ack)") {
		t.Fatalf("--no-ack: warnings %d:\n%s", rep2.warnings, buf.String())
	}
}

func TestS1AcknowledgementNeverHidesAnotherWarningOrARefusal(t *testing.T) {
	useFakeClaudeCaller(t)
	c := newCSCheck(t)
	_ = os.MkdirAll(filepath.Join(c.f.home, ".ssh"), 0o700)
	c.env["CIRAK_DOCTOR_ACKNOWLEDGE"] = "shared_account"
	writeFake(t, c.f.bin, "claude", c.f.rec, fakeSpec{version: "2.1.325", auth: `{"authMethod":"none"}`, authExit: 1})
	rep, out := runClaudeDoctor(t, c, nil, execFixed)
	if rep.warnings != 1 || !strings.Contains(out, "not logged in") || !strings.Contains(out, "acknowledged: shared_account") {
		t.Fatalf("an ack with another warning: warnings %d:\n%s", rep.warnings, out)
	}
	// a refusal stays a refusal
	c2 := newCSCheck(t)
	c2.env["CIRAK_DOCTOR_ACKNOWLEDGE"] = "shared_account"
	chmodT(t, c2.env["CIRAK_CLAUDE_COMMAND"], 0o777)
	rep, out = runClaudeDoctor(t, c2, nil, execFixed)
	if rep.refused != 1 {
		t.Fatalf("an ack suppressed a refusal: refused %d:\n%s", rep.refused, out)
	}
}

func TestS1DoctorNoAckFlagIsAccepted(t *testing.T) {
	h := newDH(t)
	if code := h.run("--config", h.f.cfg, "--no-ack"); code != 0 {
		t.Fatalf("exit %d\n%s", code, h.all())
	}
}
