package main

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// The fixes of #1067 for the reviews #1056 (B) and #1057 (A) of PR #1052.

// #1056 P1-3: the running binary is replaceable when its directory is writable. Linux refuses to open an executing file for
// writing (ETXTBSY), so the old O_WRONLY probe called every running cirak "not writable".
func TestUpgradeBinaryWritableWhileItRuns(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("ETXTBSY is the Linux behaviour")
	}
	src, err := exec.LookPath("sleep")
	if err != nil {
		t.Skip("no sleep binary")
	}
	data, err := os.ReadFile(src)
	if err != nil {
		t.Skip(err)
	}
	dir := t.TempDir()
	exe := filepath.Join(dir, "cirak")
	if err := os.WriteFile(exe, data, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "30")
	if err := cmd.Start(); err != nil {
		t.Skip(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	time.Sleep(50 * time.Millisecond)
	if !binaryWritable(exe) {
		t.Fatal("a running binary in a writable directory was reported not writable")
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0o755)
	if binaryWritable(exe) {
		t.Fatal("a binary in a read-only directory was reported writable")
	}
}

// #1056 P2-4, #1057 P2: an explicit --version must be the tag the verified certificate names, refused before any stop.
func TestUpgradeRefusesAVerifiedTagOtherThanTheRequestedVersion(t *testing.T) {
	h := newUpHarness(t)
	h.buildRelease("v0.1.0", true) // a valid, older signed release served under download/v0.9.0/
	code := h.run("--from-dir", h.relDir, "--version", "v0.9.0")
	if code == 0 || h.stopCalls != 0 || h.startCalls != 0 {
		t.Fatalf("an older signed release served for v0.9.0 was installed (exit %d, stop %d, start %d):\n%s", code, h.stopCalls, h.startCalls, h.all())
	}
	mustContainUp(t, h.errb.String(), "v0.1.0", "v0.9.0")
	if string(h.installedBytes()) != "old-binary-v0.2.0" {
		t.Fatal("the binary was replaced")
	}
	if a := strings.Join(h.auditLines(), "\n"); !strings.Contains(a, "tag-mismatch") {
		t.Fatalf("the refusal was not audited: %s", a)
	}
}

// #1056 P2-5: prerelease precedence follows semver (numeric identifiers compare numerically).
func TestCompareVersionsUsesSemverPrereleasePrecedence(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{
		{"v0.1.0-rc.10", "v0.1.0-rc.9", 1},
		{"v0.1.0-rc.9", "v0.1.0-rc.10", -1},
		{"v0.1.0-rc.2", "v0.1.0-rc.2", 0},
		{"v1.0.0-alpha", "v1.0.0-alpha.1", -1},
		{"v1.0.0-alpha.1", "v1.0.0-alpha.beta", -1},
		{"v1.0.0-beta.11", "v1.0.0-rc.1", -1},
		{"v1.0.0-rc.1", "v1.0.0", -1},
		{"v1.0.0", "v0.9.9", 1},
	} {
		if got := compareVersions(c.a, c.b); got != c.want {
			t.Errorf("compare(%s, %s) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}

// #1056 P2-6: /usr/local/bin is install.sh --system's target, not a package manager's (nfpm installs /usr/bin).
func TestPackageManagerIsOnlyThePackagedPath(t *testing.T) {
	if pm := packageManager("/usr/local/bin/cirak", "linux"); pm != "" {
		t.Errorf("/usr/local/bin/cirak named %q", pm)
	}
	if pm := packageManager("/usr/bin/cirak", "linux"); pm == "" {
		t.Error("/usr/bin/cirak is the package path")
	}
}

// #1056 P2-7: a rollback stops the new process before it restores and starts the old binary, and reports what happened.
func TestUpgradeRollbackStopsTheNewProcessFirstAndReportsTheOutcome(t *testing.T) {
	h := newUpHarness(t)
	h.buildRelease("v0.3.0", true)
	h.newVer = "v0.2.0" // the new binary never answers its version
	d := h.deps()
	d.pollTimeout = time.Millisecond
	var calls []string
	stop, start := d.stop, d.start
	d.stop = func(ctx context.Context) error { calls = append(calls, "stop"); return stop(ctx) }
	d.start = func(ctx context.Context) error { calls = append(calls, "start"); return start(ctx) }
	if code := runUpgrade([]string{"--from-dir", h.relDir, "--version", "v0.3.0"}, d); code == 0 {
		t.Fatalf("accepted:\n%s", h.all())
	}
	if got := strings.Join(calls, ","); got != "stop,start,stop,start" {
		t.Fatalf("calls %s, want stop,start,stop,start (the new process stopped before the old one starts)", got)
	}
	mustContainUp(t, h.all(), "rollback: restored", "and restarted the previous version")

	// the old binary cannot be started again: the rollback says so and never claims success.
	h2 := newUpHarness(t)
	h2.buildRelease("v0.3.0", true)
	h2.newVer = "v0.2.0"
	d2 := h2.deps()
	d2.pollTimeout = time.Millisecond
	n := 0
	d2.start = func(context.Context) error {
		n++
		if n > 1 {
			return errors.New("unit failed")
		}
		h2.serving = h2.newVer
		return nil
	}
	if code := runUpgrade([]string{"--from-dir", h2.relDir, "--version", "v0.3.0"}, d2); code == 0 {
		t.Fatal("accepted")
	}
	if strings.Contains(h2.all(), "and restarted the previous version") || !strings.Contains(h2.all(), "rollback incomplete") {
		t.Fatalf("a failed rollback start was reported as done:\n%s", h2.all())
	}
	if a := strings.Join(h2.auditLines(), "\n"); !strings.Contains(a, "rollback incomplete") {
		t.Fatalf("the incomplete rollback was not audited: %s", a)
	}
}

// #1056 P2-8, #1057 P2-3a: the temporary binary is created O_EXCL: a file or a symlink already at its name is never written.
func TestReplaceBinaryRefusesAPreexistingTempName(t *testing.T) {
	for _, kind := range []string{"file", "symlink"} {
		dir := t.TempDir()
		target := filepath.Join(dir, "cirak")
		if err := os.WriteFile(target, []byte("old"), 0o755); err != nil {
			t.Fatal(err)
		}
		nonce := bytes.Repeat([]byte{0xab}, 8)
		tmp := filepath.Join(dir, ".cirak.new-abababababababab")
		victim := filepath.Join(dir, "victim")
		if err := os.WriteFile(victim, []byte("keep"), 0o644); err != nil {
			t.Fatal(err)
		}
		if kind == "file" {
			if err := os.WriteFile(tmp, []byte("planted"), 0o644); err != nil {
				t.Fatal(err)
			}
		} else if err := os.Symlink(victim, tmp); err != nil {
			t.Fatal(err)
		}
		if _, err := replaceBinary(target, []byte("new"), bytes.NewReader(nonce)); err == nil {
			t.Errorf("%s at the temp name: replaced", kind)
		}
		if b, _ := os.ReadFile(target); string(b) != "old" {
			t.Errorf("%s: the target changed: %q", kind, b)
		}
		if b, _ := os.ReadFile(victim); string(b) != "keep" {
			t.Errorf("%s: the symlink target was written: %q", kind, b)
		}
		if kind == "file" {
			if b, _ := os.ReadFile(tmp); string(b) != "planted" {
				t.Errorf("the planted temp file was written: %q", b)
			}
		}
	}
}

// #1057 P2-3b: with no admin socket the in-flight state is unknown (never zero): refused without a TTY and --force.
func TestUpgradeWithoutAnAdminSocketTreatsInflightAsUnknown(t *testing.T) {
	h := newUpHarness(t)
	h.buildRelease("v0.3.0", true)
	h.socket = ""
	h.isTTY = false
	if code := h.run("--from-dir", h.relDir, "--version", "v0.3.0"); code == 0 || h.stopCalls != 0 {
		t.Fatalf("no admin socket was taken as zero in flight (exit %d, stop %d):\n%s", code, h.stopCalls, h.all())
	}
	mustContainUp(t, h.all(), "in flight")
}

// #1056 P3-12: an audit write that fails after the open refuses before anything is stopped.
func TestUpgradeAuditWriteFailureRefusesBeforeTheStop(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "audit")
	if err != nil {
		t.Fatal(err)
	}
	f.Close() // every later write fails
	var out bytes.Buffer
	u := &upgrader{d: upgradeDeps{stderr: &out}, audit: &auditLog{path: f.Name(), f: f}}
	u.decide("force", "force: continuing")
	if err := u.auditHealthy(); err == nil {
		t.Fatal("a failed audit write was not reported")
	}
}

// #1056 P3-13: --insecure-checksum-only needs an explicit --version (the tag is otherwise unknown, so neither the downgrade
// rule nor the post-start check could apply).
func TestUpgradeInsecureChecksumOnlyNeedsAnExplicitVersion(t *testing.T) {
	h := newUpHarness(t)
	h.buildRelease("v0.3.0", false)
	if code := h.run("--from-dir", h.relDir, "--insecure-checksum-only"); code == 0 || h.stopCalls != 0 {
		t.Fatalf("insecure latest was installed (exit %d):\n%s", code, h.all())
	}
	mustContainUp(t, h.all(), "--version")
}

// #1056 P3-10: --check reads the latest release's verified tag (and writes nothing).
func TestUpgradeCheckPrintsTheVerifiedLatest(t *testing.T) {
	h := newUpHarness(t)
	h.buildRelease("v0.3.0", true)
	if code := h.run("--check", "--from-dir", h.relDir); code != 0 {
		t.Fatalf("exit %d:\n%s", code, h.all())
	}
	mustContainUp(t, h.out.String(), "current: v0.2.0", "latest: v0.3.0")
	if h.stopCalls+h.startCalls != 0 {
		t.Fatal("--check acted on the service")
	}
	if _, err := os.Stat(h.auditPath()); err == nil {
		t.Fatal("--check wrote the audit log")
	}
	// a bundle that does not verify (signed by a CA the verifier does not trust) prints no latest.
	h.ca = newTestUpCA(t)
	h.buildRelease("v0.3.0", true)
	h.out.Reset()
	if code := h.run("--check", "--from-dir", h.relDir); code == 0 || strings.Contains(h.out.String(), "latest: v") {
		t.Fatalf("an unverified latest was printed:\n%s", h.all())
	}
	if err := os.Remove(filepath.Join(h.relDir, "checksums.txt.sigstore.json")); err != nil {
		t.Fatal(err)
	}
	h.out.Reset()
	if code := h.run("--check", "--from-dir", h.relDir); code == 0 || strings.Contains(h.out.String(), "latest: v") {
		t.Fatalf("an unsigned latest was printed:\n%s", h.all())
	}
}

// #1057 P3-6: a version string that does not parse is not "the target answered".
func TestUpgradeAwaitVersionNeedsTheTargetItself(t *testing.T) {
	h := newUpHarness(t)
	h.buildRelease("v0.3.0", true)
	h.newVer = "devel"
	d := h.deps()
	d.pollTimeout = time.Millisecond
	if code := runUpgrade([]string{"--from-dir", h.relDir, "--version", "v0.3.0"}, d); code == 0 {
		t.Fatalf("a service answering %q was taken for v0.3.0:\n%s", "devel", h.all())
	}
	mustContainUp(t, h.all(), "rollback")
}

// #1057 P3-4: the release client refuses a redirect to a non-https URL.
func TestUpgradeClientRefusesANonHTTPSRedirect(t *testing.T) {
	c := upgradeClient()
	if c.CheckRedirect == nil {
		t.Fatal("no redirect policy")
	}
	req, _ := http.NewRequest(http.MethodGet, "http://example.invalid/x", nil)
	if err := c.CheckRedirect(req, []*http.Request{{}}); err == nil {
		t.Fatal("an http redirect was followed")
	}
	req2, _ := http.NewRequest(http.MethodGet, "https://objects.githubusercontent.com/x", nil)
	if err := c.CheckRedirect(req2, []*http.Request{{}}); err != nil {
		t.Fatalf("an https redirect was refused: %v", err)
	}
}

// #1057 P3-8: --from-dir is documented as the test and offline path; verification still applies.
func TestUpgradeFromDirHelpSaysVerificationStillApplies(t *testing.T) {
	var out bytes.Buffer
	_, _ = parseUpgradeFlags([]string{"-h"}, &out)
	if !strings.Contains(out.String(), "the signature is still verified") {
		t.Fatalf("usage: %s", out.String())
	}
}
