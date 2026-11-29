package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// H6-FIX-1: under a unit's ProtectHome the home is inaccessible, so the probe of the per-user candidate fails with
// EACCES. Root passes every permission check, so these tests make the probe fail by injection (lstatFn); the
// ENOTDIR cases use the real file system.

// denyUnder makes every probe at or below dir fail with err, like a directory the process cannot traverse.
func denyUnder(t *testing.T, dir string, err error) {
	t.Helper()
	old := lstatFn
	lstatFn = func(p string) (os.FileInfo, error) {
		if p == dir || strings.HasPrefix(p, dir+string(filepath.Separator)) {
			return nil, &os.PathError{Op: "lstat", Path: p, Err: err}
		}
		return os.Lstat(p)
	}
	t.Cleanup(func() { lstatFn = old })
}

func noSystemFile(t *testing.T, d string) {
	t.Helper()
	old := systemConfigPath
	systemConfigPath = filepath.Join(d, "etc", "config.json")
	t.Cleanup(func() { systemConfigPath = old })
}

func TestDiscoveryToleratesAnInaccessiblePerUserHome(t *testing.T) {
	d := privDir(t)
	noSystemFile(t, d)
	h := filepath.Join(d, "home", "svc")
	want := filepath.Join(h, ".config", "cirak", "config.json")
	denyUnder(t, filepath.Join(d, "home"), syscall.EACCES)
	ld, err := loadEffective(serveFlags{}, envFn(nil), uint32(os.Geteuid()), home(h))
	if err != nil {
		t.Fatalf("an inaccessible per-user home refused the start: %v", err)
	}
	if ld.path != "" || !strings.Contains(ld.describePath(), "no config file") {
		t.Fatalf("a skipped candidate was used: %q", ld.path)
	}
	lines := ld.skipLines()
	if len(lines) != 1 || !strings.Contains(lines[0], want) || !strings.Contains(lines[0], "permission denied") {
		t.Fatalf("want exactly one line naming the path and the reason, got %q", lines)
	}
	if len(ld.skipped) != 1 || ld.skipped[0].Path != want {
		t.Fatalf("skipped: %+v", ld.skipped)
	}
	// the XDG form of the candidate is tolerated the same way
	x := filepath.Join(d, "home", "xdg")
	ld, err = loadEffective(serveFlags{}, envFn(map[string]string{"XDG_CONFIG_HOME": x}), uint32(os.Geteuid()), home(h))
	if err != nil || len(ld.skipped) != 1 || ld.skipped[0].Path != filepath.Join(x, "cirak", "config.json") {
		t.Fatalf("%+v %v", ld, err)
	}
	// EPERM is the same case
	denyUnder(t, filepath.Join(d, "home"), syscall.EPERM)
	if ld, err = loadEffective(serveFlags{}, envFn(nil), uint32(os.Geteuid()), home(h)); err != nil || len(ld.skipped) != 1 {
		t.Fatalf("EPERM: %+v %v", ld, err)
	}
}

func TestDiscoveryWarningIsValueFreeAndLoggedOnce(t *testing.T) {
	d := privDir(t)
	noSystemFile(t, d)
	denyUnder(t, filepath.Join(d, "home"), syscall.EACCES)
	ld, err := loadEffective(serveFlags{}, envFn(nil), uint32(os.Geteuid()), home(filepath.Join(d, "home", "svc")))
	if err != nil {
		t.Fatal(err)
	}
	if len(ld.warnings) != 0 {
		t.Fatalf("the skip went into the shared warnings (doctor would exit 1 for a benign case): %q", ld.warnings)
	}
	if n := len(ld.skipLines()); n != 1 {
		t.Fatalf("%d lines", n)
	}
}

// A system file the process cannot even reach is not "absent": the file an operator put there may configure the
// start, so skipping it would start on defaults. It stays fatal.
func TestDiscoveryRefusesAnInaccessibleSystemFile(t *testing.T) {
	d := privDir(t)
	noSystemFile(t, d)
	denyUnder(t, filepath.Dir(systemConfigPath), syscall.EACCES)
	_, err := loadEffective(serveFlags{}, envFn(nil), uint32(os.Geteuid()), home(d))
	if err == nil || !strings.Contains(err.Error(), systemConfigPath) || !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("an unreachable system file must refuse the start: %v", err)
	}
}

// A file that exists and is readable by the probe but breaks the file rules stays fatal, system or per-user.
func TestDiscoveryStillRefusesAnExistingBadFile(t *testing.T) {
	d := privDir(t)
	noSystemFile(t, d)
	writeFile(t, systemConfigPath, "{}", 0o600)
	// owned by someone else than the process user: the unreadable-system-file case (root cannot be denied a read)
	if _, err := loadEffective(serveFlags{}, envFn(nil), uint32(os.Geteuid())+1, home(d)); err == nil || !strings.Contains(err.Error(), "owned by") {
		t.Fatalf("a system file of another owner: %v", err)
	}
	// a per-user file with mode 0644
	if err := os.Remove(systemConfigPath); err != nil {
		t.Fatal(err)
	}
	user := filepath.Join(d, ".config", "cirak", "config.json")
	writeFile(t, user, "{}", 0o644)
	if _, err := loadEffective(serveFlags{}, envFn(nil), uint32(os.Geteuid()), home(d)); err == nil || !strings.Contains(err.Error(), "0600") {
		t.Fatalf("a per-user file with mode 0644: %v", err)
	}
}

func TestExplicitConfigStaysStrict(t *testing.T) {
	d := privDir(t)
	noSystemFile(t, d)
	p := filepath.Join(d, "home", "explicit.json")
	denyUnder(t, filepath.Join(d, "home"), syscall.EACCES)
	if _, err := loadEffective(serveFlags{config: p}, envFn(nil), uint32(os.Geteuid()), home(d)); err == nil || !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("--config with EACCES: %v", err)
	}
	if _, err := loadEffective(serveFlags{}, envFn(map[string]string{"CIRAK_CONFIG": p}), uint32(os.Geteuid()), home(d)); err == nil || !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("CIRAK_CONFIG with EACCES: %v", err)
	}
}

// A component that is a regular file cannot hold a config file: ENOTDIR means absent, with a note (real file system).
func TestDiscoveryToleratesAComponentThatIsAFile(t *testing.T) {
	d := privDir(t)
	noSystemFile(t, d)
	writeFile(t, filepath.Join(d, "afile"), "x", 0o600)
	h := filepath.Join(d, "afile", "home")
	ld, err := loadEffective(serveFlags{}, envFn(nil), uint32(os.Geteuid()), home(h))
	if err != nil || ld.path != "" || len(ld.skipped) != 1 || !strings.Contains(ld.skipLines()[0], "not a directory") {
		t.Fatalf("%+v %v", ld, err)
	}
	// the same under the system path: no file can be there, so nothing is hidden
	systemConfigPath = filepath.Join(d, "afile", "etc", "config.json")
	ld, err = loadEffective(serveFlags{}, envFn(nil), uint32(os.Geteuid()), home(d))
	if err != nil || ld.path != "" {
		t.Fatalf("%+v %v", ld, err)
	}
	// but an explicit one stays strict
	if _, err := loadEffective(serveFlags{config: filepath.Join(d, "afile", "c.json")}, envFn(nil), uint32(os.Geteuid()), home(d)); err == nil {
		t.Fatal("an explicit path below a file was accepted")
	}
}

// Only the named errors are tolerated: anything else (a symlink loop, an I/O error) is still fatal.
func TestDiscoveryStillRefusesOtherProbeErrors(t *testing.T) {
	d := privDir(t)
	noSystemFile(t, d)
	for _, e := range []error{syscall.ELOOP, syscall.EIO, errors.New("boom")} {
		denyUnder(t, filepath.Join(d, "home"), e)
		if _, err := loadEffective(serveFlags{}, envFn(nil), uint32(os.Geteuid()), home(filepath.Join(d, "home", "svc"))); err == nil {
			t.Errorf("%v was tolerated", e)
		}
	}
}

// A missing file stays silent: no note for the ordinary case.
func TestDiscoveryMissingFileIsSilent(t *testing.T) {
	d := privDir(t)
	noSystemFile(t, d)
	ld, err := loadEffective(serveFlags{}, envFn(nil), uint32(os.Geteuid()), home(d))
	if err != nil || len(ld.skipped) != 0 || len(ld.skipLines()) != 0 {
		t.Fatalf("%+v %v", ld, err)
	}
}

// ADR-026 S4: the packaged unit runs as User=cirak with ProtectHome=true, and the package creates that user
// with --home-dir /nonexistent. Default discovery must not refuse there, and not under a /home user either.
func TestPackagedUnitWithDefaultDiscoveryDoesNotRefuse(t *testing.T) {
	unit, err := os.ReadFile(filepath.Join("..", "..", "packaging", "cirak.service"))
	if err != nil {
		t.Fatal(err)
	}
	pre, err := os.ReadFile(filepath.Join("..", "..", "packaging", "scripts", "preinstall.sh"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"User=cirak", "ProtectHome=true"} {
		if !strings.Contains(string(unit), want) {
			t.Fatalf("the packaged unit no longer has %s: the premise of this test changed", want)
		}
	}
	if !strings.Contains(string(pre), "/nonexistent") {
		t.Fatal("the package user no longer has /nonexistent as home: the premise of this test changed")
	}
	d := privDir(t)
	noSystemFile(t, d)
	// 1. the packaged user: HOME=/nonexistent, which does not exist
	if _, err := loadEffective(serveFlags{}, envFn(map[string]string{"INVOCATION_ID": "x"}), uint32(os.Geteuid()), home("/nonexistent")); err != nil {
		t.Fatalf("the packaged unit refused to start: %v", err)
	}
	// 2. ProtectHome=true with a user whose home is under /home (the H6 sitting)
	denyUnder(t, "/home", syscall.EACCES)
	ld, err := loadEffective(serveFlags{}, envFn(map[string]string{"INVOCATION_ID": "x"}), uint32(os.Geteuid()), home("/home/harness-bridge"))
	if err != nil {
		t.Fatalf("ProtectHome with a /home user refused to start: %v", err)
	}
	if len(ld.skipped) != 1 || ld.skipped[0].Path != "/home/harness-bridge/.config/cirak/config.json" {
		t.Fatalf("%+v", ld.skipped)
	}
}

// `cirak doctor` (and `config check`) report which candidates were skipped and why, without turning the benign
// case into a warning.
func TestDoctorReportsSkippedCandidates(t *testing.T) {
	d := privDir(t)
	noSystemFile(t, d)
	denyUnder(t, filepath.Join(d, "home"), syscall.EACCES)
	var out bytes.Buffer
	rep := &report{out: &out}
	// the rest of this empty environment is refused (no ACL), which is not what is under test: the config
	// discovery must be past its own step and must have said what it skipped
	checkConfigurationHome(rep, serveFlags{}, envFn(nil), nil, os.Geteuid(), false, home(filepath.Join(d, "home", "svc")), false, nil)
	got := out.String()
	want := filepath.Join(d, "home", "svc", ".config", "cirak", "config.json")
	if !strings.Contains(got, "skipped") || !strings.Contains(got, want) || !strings.Contains(got, "permission denied") {
		t.Fatalf("the skipped candidate is not reported:\n%s", got)
	}
	for _, line := range strings.Split(got, "\n") {
		if strings.HasPrefix(line, "REFUSED") && strings.Contains(line, "config file") {
			t.Fatalf("the skipped candidate refused the check: %s", line)
		}
	}
	if !strings.Contains(got, "config: no config file (environment only)") {
		t.Fatalf("discovery did not reach the end:\n%s", got)
	}
}

// The start logs what discovery skipped: main must print skipLines right after the path in use.
func TestMainLogsTheSkippedCandidates(t *testing.T) {
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	i, j := strings.Index(s, "log.Print(cfgLoaded.describePath())"), strings.Index(s, "cfgLoaded.skipLines()")
	if strings.Count(s, "skipLines()") != 1 || i < 0 || j < i || j-i > 120 {
		t.Fatal("main does not log the skipped candidates right after the config path in use")
	}
}
