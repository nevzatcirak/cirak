package main

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
)

// #1075 N1: a replacement that fails after the stop starts the untouched old binary again, audits replace-failed and says
// whether that start worked. Here a symbolic link at <binary>.old makes replaceBinary refuse.
func TestUpgradeFailedReplaceRestartsTheOldBinary(t *testing.T) {
	h := newUpHarness(t)
	h.buildRelease("v0.3.0", true)
	if err := os.Symlink("/nonexistent-target", h.exe+".old"); err != nil {
		t.Fatal(err)
	}
	d := h.deps()
	var calls []string
	stop, start := d.stop, d.start
	d.stop = func(ctx context.Context) error { calls = append(calls, "stop"); return stop(ctx) }
	d.start = func(ctx context.Context) error { calls = append(calls, "start"); return start(ctx) }
	if code := runUpgrade([]string{"--from-dir", h.relDir, "--version", "v0.3.0"}, d); code == 0 {
		t.Fatalf("a failed replacement exited 0:\n%s", h.all())
	}
	if got := strings.Join(calls, ","); got != "stop,start" {
		t.Fatalf("service calls %q, want stop,start (the old binary is started again)", got)
	}
	if b := string(h.installedBytes()); b != "old-binary-v0.2.0" {
		t.Fatalf("the binary changed although the replacement failed: %q", b)
	}
	mustContainUp(t, h.all(), "replacement failed", "the previous version v0.2.0 was started again")
	if a := strings.Join(h.auditLines(), "\n"); !strings.Contains(a, "replace-failed") {
		t.Fatalf("the failed replacement was not audited: %s", a)
	}
}

// #1075 N1: an injected write failure (a full disk) whose restart also fails says the service is stopped, never "started".
func TestUpgradeFailedReplaceSaysWhenTheRestartFailed(t *testing.T) {
	h := newUpHarness(t)
	h.buildRelease("v0.3.0", true)
	d := h.deps()
	d.replace = func(string, []byte, io.Reader) (string, error) {
		return "", errors.New("cannot write the temporary binary: no space left on device")
	}
	d.start = func(context.Context) error { h.startCalls++; return errors.New("unit failed") }
	if code := runUpgrade([]string{"--from-dir", h.relDir, "--version", "v0.3.0"}, d); code == 0 {
		t.Fatalf("exit 0:\n%s", h.all())
	}
	if h.stopCalls != 1 || h.startCalls != 1 {
		t.Fatalf("stop/start %d/%d, want 1/1", h.stopCalls, h.startCalls)
	}
	out := h.all()
	if strings.Contains(out, "was started again") {
		t.Fatalf("a failed restart was reported as done:\n%s", out)
	}
	mustContainUp(t, out, "no space left on device", "the service is stopped", "cirak start")
	if a := strings.Join(h.auditLines(), "\n"); !strings.Contains(a, "replace-failed") || !strings.Contains(a, "restart failed") {
		t.Fatalf("audit: %s", a)
	}
}

// #1075 N2: the replay defence of the default path. A validly signed OLDER release served as latest is refused before
// anything is stopped; --allow-downgrade accepts it.
func TestUpgradeLatestRefusesAnOlderSignedRelease(t *testing.T) {
	h := newUpHarness(t)
	h.buildRelease("v0.1.0", true)
	if code := h.run("--from-dir", h.relDir); code == 0 || h.stopCalls != 0 || h.startCalls != 0 {
		t.Fatalf("an older signed latest was installed (exit %d, stop %d):\n%s", code, h.stopCalls, h.all())
	}
	mustContainUp(t, h.errb.String(), "downgrade refused: v0.1.0 is older than the running v0.2.0")
	if b := string(h.installedBytes()); b != "old-binary-v0.2.0" {
		t.Fatalf("the binary changed: %q", b)
	}

	h2 := newUpHarness(t)
	h2.buildRelease("v0.1.0", true)
	h2.newVer = "v0.1.0"
	if code := h2.run("--from-dir", h2.relDir, "--allow-downgrade"); code != 0 {
		t.Fatalf("--allow-downgrade refused (exit %d):\n%s", code, h2.all())
	}
	mustContainUp(t, h2.all(), "downgrade accepted --allow-downgrade: v0.2.0 -> v0.1.0", "upgraded to v0.1.0")
}

// #1075 N3: a verified tag that is not a vX.Y.Z[-pre] version is refused (it would compare equal to anything).
func TestUpgradeRefusesAnUnparsableVerifiedTag(t *testing.T) {
	h := newUpHarness(t)
	h.buildRelease("v1-x", true)
	if code := h.run("--from-dir", h.relDir); code == 0 || h.stopCalls != 0 {
		t.Fatalf("an unparsable signed tag was accepted (exit %d):\n%s", code, h.all())
	}
	mustContainUp(t, h.errb.String(), "v1-x is not a release version")
	if a := strings.Join(h.auditLines(), "\n"); !strings.Contains(a, "tag-mismatch") {
		t.Fatalf("audit: %s", a)
	}
}

// #1075 N5: with no admin socket the final line says the new version was not confirmed.
func TestUpgradeWithoutAnAdminSocketSaysNotConfirmed(t *testing.T) {
	h := newUpHarness(t)
	h.buildRelease("v0.3.0", true)
	h.socket = ""
	if code := h.run("--from-dir", h.relDir, "--version", "v0.3.0", "--force"); code != 0 {
		t.Fatalf("exit %d:\n%s", code, h.all())
	}
	mustContainUp(t, h.out.String(), "upgraded to v0.3.0 (replaced v0.2.0; not confirmed: no admin socket)")
}
