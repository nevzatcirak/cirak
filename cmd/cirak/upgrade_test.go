package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/admin"
	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/release"
	"github.com/nevzatcirak/cirak/internal/release/releasetest"
)

// ADR-032 S3 RED tests: the upgrade command with a local --from-dir fixture, a fake running binary, a fake
// admin probe and a fake service runner. Nothing here touches systemd, the real home or a network.

const testIdentity = "https://github.com/nevzatcirak/cirak/.github/workflows/release.yml@refs/tags/v0.3.0"
const testIssuer = "https://token.actions.githubusercontent.com"

type upHarness struct {
	t            *testing.T
	base         string
	home         string
	exe          string
	relDir       string
	out          bytes.Buffer
	errb         bytes.Buffer
	stdin        string
	isTTY        bool
	goos         string
	goarch       string
	uid          int
	env          map[string]string
	version      string
	newVer       string
	serving      string
	inFlight     int
	inFlightRuns []execution.InFlightRun
	probeUnres   []execution.UnresolvedRun
	probeErr     error
	socket       string

	stopCalls  int
	startCalls int
	stopErr    error
	startErr   error
	sleepCalls int

	ca    *testUpCA
	roots *x509.CertPool
}

func newUpHarness(t *testing.T) *upHarness {
	t.Helper()
	base := t.TempDir()
	home := filepath.Join(base, "home")
	bin := filepath.Join(base, "bin")
	for _, d := range []string{home, bin} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// The testing temp dir is 0775 under a 002 umask: the binary directory must not be group-writable.
	if err := os.Chmod(base, 0o700); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(bin, "cirak")
	if err := os.WriteFile(exe, []byte("old-binary-v0.2.0"), 0o755); err != nil {
		t.Fatal(err)
	}
	ca := newTestUpCA(t)
	return &upHarness{
		t: t, base: base, home: home, exe: exe, relDir: filepath.Join(base, "release"),
		isTTY: true, goos: "linux", goarch: "amd64", uid: 1000,
		env:     map[string]string{"XDG_STATE_HOME": filepath.Join(base, "state")},
		version: "v0.2.0", newVer: "v0.3.0", serving: "v0.2.0",
		socket: filepath.Join(base, "admin.sock"), ca: ca, roots: rootsForUp(ca),
	}
}

func (h *upHarness) deps() upgradeDeps {
	return upgradeDeps{
		goos: h.goos, goarch: h.goarch, uid: h.uid,
		getenv:      func(k string) string { return h.env[k] },
		home:        func() (string, error) { return h.home, nil },
		executable:  func() (string, error) { return h.exe, nil },
		version:     func() string { return h.version },
		stdin:       strings.NewReader(h.stdin),
		stdout:      &h.out,
		stderr:      &h.errb,
		isTTY:       h.isTTY,
		now:         time.Now,
		adminSocket: func() string { return h.socket },
		probe: func(ctx context.Context, socket string) (admin.Report, error) {
			if h.probeErr != nil {
				return admin.Report{}, h.probeErr
			}
			return admin.Report{Protocol: 1, Version: h.serving, Status: admin.Status{InFlight: h.inFlight, InFlightRuns: h.inFlightRuns, Unresolved: h.probeUnres}}, nil
		},
		stop: func(context.Context) error {
			h.stopCalls++
			return h.stopErr
		},
		start: func(context.Context) error {
			h.startCalls++
			h.serving = h.newVer
			h.probeErr = nil // the new binary now answers
			return h.startErr
		},
		sleep: func(time.Duration) { h.sleepCalls++ },
		verify: func(bundle, checksums []byte) (*release.Verified, error) {
			return release.Verify(bundle, checksums, release.VerifyOptions{Roots: h.roots, RekorKeys: upRekorKeys()})
		},
		rand: rand.Reader,
	}
}

func (h *upHarness) all() string { return h.out.String() + h.errb.String() }

func (h *upHarness) run(args ...string) int {
	h.t.Helper()
	return runUpgrade(args, h.deps())
}

func (h *upHarness) auditPath() string {
	return filepath.Join(h.env["XDG_STATE_HOME"], "cirak", "upgrade-audit.log")
}

func (h *upHarness) auditLines() []string {
	data, err := os.ReadFile(h.auditPath())
	if err != nil {
		return nil
	}
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

// ---- the test CA and bundle builder (the same OID the verifier reads) ----

type testUpCA struct {
	key     *ecdsa.PrivateKey
	cert    *x509.Certificate
	certDER []byte
}

func newTestUpCA(t *testing.T) *testUpCA {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "up test root"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(365 * 24 * time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return &testUpCA{key: key, cert: cert, certDER: der}
}

// upLog is the test transparency log of the upgrade tests' bundles.
var upLog = func() *releasetest.Log {
	l, err := releasetest.NewLog()
	if err != nil {
		panic(err)
	}
	return l
}()

func upRekorKeys() map[string]release.RekorKey {
	return map[string]release.RekorKey{string(upLog.ID()): {Key: upLog.PublicKey(), Start: time.Unix(1, 0)}}
}

func rootsForUp(ca *testUpCA) *x509.CertPool {
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.certDER}))
	return pool
}

func signUpBundle(t *testing.T, message []byte, ca *testUpCA, identity string) ([]byte, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(identity)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber:    big.NewInt(2),
		Subject:         pkix.Name{CommonName: "cirak release"},
		NotBefore:       now.Add(-time.Hour),
		NotAfter:        now.Add(24 * time.Hour),
		URIs:            []*url.URL{u},
		KeyUsage:        x509.KeyUsageDigitalSignature,
		ExtKeyUsage:     []x509.ExtKeyUsage{x509.ExtKeyUsageCodeSigning},
		ExtraExtensions: releasetest.IssuerExtensions(testIssuer),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		t.Fatal(err)
	}
	out, err := upLog.Bundle(message, key, der, nil, releasetest.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return out, der
}

// buildRelease writes a signed (or checksum-only) release for version into dir and returns the archive bytes.
func (h *upHarness) buildRelease(version string, withBundle bool) []byte {
	h.t.Helper()
	if err := os.MkdirAll(h.relDir, 0o755); err != nil {
		h.t.Fatal(err)
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	body := "#!/bin/sh\necho cirak " + version + "\n"
	if err := tw.WriteHeader(&tar.Header{Name: "cirak", Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
		h.t.Fatal(err)
	}
	if _, err := tw.Write([]byte(body)); err != nil {
		h.t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		h.t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		h.t.Fatal(err)
	}
	archive := buf.Bytes()
	sum := sha256.Sum256(archive)
	name := fmt.Sprintf(release.ArchiveName, h.goos, h.goarch)
	checksums := []byte(fmt.Sprintf("%s  %s\n", hex.EncodeToString(sum[:]), name))
	if err := os.WriteFile(filepath.Join(h.relDir, name), archive, 0o644); err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h.relDir, release.ChecksumsName), checksums, 0o644); err != nil {
		h.t.Fatal(err)
	}
	if withBundle {
		identity := "https://github.com/nevzatcirak/cirak/.github/workflows/release.yml@refs/tags/" + version
		bundle, _ := signUpBundle(h.t, checksums, h.ca, identity)
		if err := os.WriteFile(filepath.Join(h.relDir, release.BundleName), bundle, 0o644); err != nil {
			h.t.Fatal(err)
		}
	}
	return archive
}

func (h *upHarness) installedBytes() []byte {
	h.t.Helper()
	b, err := os.ReadFile(h.exe)
	if err != nil {
		h.t.Fatal(err)
	}
	return b
}

func mustContainUp(t *testing.T, out string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(out, w) {
			t.Errorf("output lacks %q:\n%s", w, out)
		}
	}
}

// ---- the tests ----

func TestUpgradeFromDirReplacesTheBinaryAndKeepsTheOld(t *testing.T) {
	h := newUpHarness(t)
	h.buildRelease("v0.3.0", true)
	code := h.run("--from-dir", h.relDir, "--version", "v0.3.0")
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, h.all())
	}
	mustContainUp(t, h.out.String(), positiveLine(), "upgraded to v0.3.0 (replaced v0.2.0)")
	if !strings.Contains(string(h.installedBytes()), "echo cirak v0.3.0") {
		t.Errorf("the binary was not replaced: %s", h.installedBytes())
	}
	if old, err := os.ReadFile(h.exe + ".old"); err != nil || string(old) != "old-binary-v0.2.0" {
		t.Errorf(".old was not kept (err %v): %s", err, old)
	}
	if h.stopCalls != 1 || h.startCalls != 1 {
		t.Errorf("stop/start calls: %d/%d", h.stopCalls, h.startCalls)
	}
}

func TestUpgradeRefusesAnUnsignedArchiveByDefault(t *testing.T) {
	h := newUpHarness(t)
	h.buildRelease("v0.3.0", false) // no bundle
	code := h.run("--from-dir", h.relDir, "--version", "v0.3.0")
	if code == 0 || h.startCalls != 0 {
		t.Fatalf("an unsigned archive was accepted (exit %d):\n%s", code, h.all())
	}
	mustContainUp(t, h.errb.String(), "no signature bundle", "--insecure-checksum-only")
}

func TestUpgradeRefusesInsecureChecksumOnlyWithYes(t *testing.T) {
	h := newUpHarness(t)
	h.buildRelease("v0.3.0", false)
	code := h.run("--from-dir", h.relDir, "--version", "v0.3.0", "--insecure-checksum-only", "--yes")
	if code == 0 || h.startCalls != 0 {
		t.Fatalf("--insecure-checksum-only --yes was accepted (exit %d):\n%s", code, h.all())
	}
	mustContainUp(t, h.errb.String(), "refused under --yes")
}

func TestUpgradeInsecureChecksumOnlyIsTypedPrintedAndAudited(t *testing.T) {
	h := newUpHarness(t)
	h.buildRelease("v0.3.0", false)
	code := h.run("--from-dir", h.relDir, "--version", "v0.3.0", "--insecure-checksum-only")
	if code != 0 {
		t.Fatalf("the typed insecure path was refused (exit %d):\n%s", code, h.all())
	}
	mustContainUp(t, h.out.String(), "verified: sha256 ok")
	mustContainUp(t, h.errb.String(), "insecure-checksum-only")
	if lines := h.auditLines(); len(lines) == 0 || !strings.Contains(strings.Join(lines, "\n"), "insecure-checksum-only") {
		t.Errorf("the insecure decision was not audited: %v", lines)
	}
	if info, err := os.Stat(h.auditPath()); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("the audit log is not 0600: %v %v", info, err)
	}
}

func TestUpgradeRefusesAWrongIdentity(t *testing.T) {
	h := newUpHarness(t)
	h.buildRelease("v0.3.0", true)
	// overwrite the bundle with a wrong identity
	checksums, _ := os.ReadFile(filepath.Join(h.relDir, release.ChecksumsName))
	bundle, _ := signUpBundle(t, checksums, h.ca, "https://github.com/attacker/cirak/.github/workflows/release.yml@refs/tags/v0.3.0")
	os.WriteFile(filepath.Join(h.relDir, release.BundleName), bundle, 0o644)
	code := h.run("--from-dir", h.relDir, "--version", "v0.3.0")
	if code == 0 || h.startCalls != 0 {
		t.Fatalf("a wrong identity was accepted (exit %d):\n%s", code, h.all())
	}
	mustContainUp(t, h.errb.String(), "signature verification failed")
}

func TestUpgradeRefusesAChecksumMismatch(t *testing.T) {
	h := newUpHarness(t)
	// a release whose checksums.txt entry does not match the archive, but whose bundle is signed over that
	// (tampered) checksums.txt: the signature passes and the sha256 check refuses, so the archive is never
	// hashed against an unverified checksums.txt.
	archive := h.buildRelease("v0.3.0", false)
	if err := os.MkdirAll(h.relDir, 0o755); err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf(release.ArchiveName, h.goos, h.goarch)
	tampered := []byte(strings.Repeat("a", 64) + "  " + name + "\n")
	if err := os.WriteFile(filepath.Join(h.relDir, release.ChecksumsName), tampered, 0o644); err != nil {
		t.Fatal(err)
	}
	bundle, _ := signUpBundle(t, tampered, h.ca, "https://github.com/nevzatcirak/cirak/.github/workflows/release.yml@refs/tags/v0.3.0")
	if err := os.WriteFile(filepath.Join(h.relDir, release.BundleName), bundle, 0o644); err != nil {
		t.Fatal(err)
	}
	_ = archive
	code := h.run("--from-dir", h.relDir, "--version", "v0.3.0")
	if code == 0 || h.startCalls != 0 {
		t.Fatalf("a checksum mismatch was accepted (exit %d):\n%s", code, h.all())
	}
	mustContainUp(t, h.errb.String(), "checksum mismatch")
}

func TestUpgradeRefusesADowngradeWithoutTheFlag(t *testing.T) {
	h := newUpHarness(t)
	h.buildRelease("v0.1.0", true)
	code := h.run("--from-dir", h.relDir, "--version", "v0.1.0")
	if code == 0 || h.startCalls != 0 {
		t.Fatalf("a downgrade was accepted (exit %d):\n%s", code, h.all())
	}
	mustContainUp(t, h.errb.String(), "downgrade refused", "--allow-downgrade")
}

func TestUpgradeAllowsADowngradeWithTheFlag(t *testing.T) {
	h := newUpHarness(t)
	h.buildRelease("v0.1.0", true)
	h.newVer = "v0.1.0"
	code := h.run("--from-dir", h.relDir, "--version", "v0.1.0", "--allow-downgrade")
	if code != 0 {
		t.Fatalf("--allow-downgrade was refused (exit %d):\n%s", code, h.all())
	}
	mustContainUp(t, h.errb.String(), "downgrade accepted --allow-downgrade")
}

func TestUpgradeLatestUsesTheVerifiedIdentityAsTheTarget(t *testing.T) {
	h := newUpHarness(t)
	h.buildRelease("v0.3.0", true)
	code := h.run("--from-dir", h.relDir)
	if code != 0 {
		t.Fatalf("the latest path was refused (exit %d):\n%s", code, h.all())
	}
	mustContainUp(t, h.out.String(), positiveLine(), "upgraded to v0.3.0 (replaced v0.2.0)")
}

func TestUpgradeAlreadyInstalledPrintsTheVerifiedLineAndIsANoOp(t *testing.T) {
	h := newUpHarness(t)
	h.buildRelease("v0.2.0", true)
	code := h.run("--from-dir", h.relDir, "--version", "v0.2.0")
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, h.all())
	}
	mustContainUp(t, h.out.String(), positiveLine(), "v0.2.0 is already installed")
	if h.startCalls != 0 || h.stopCalls != 0 {
		t.Errorf("the already-installed path touched the service")
	}
}

func TestUpgradeRefusesAPackageManagerPath(t *testing.T) {
	h := newUpHarness(t)
	h.buildRelease("v0.3.0", true)
	homebrew := filepath.Join(h.base, "Cellar", "cirak", "1.0.0", "bin", "cirak")
	if err := os.MkdirAll(filepath.Dir(homebrew), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(homebrew, []byte("pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	h.exe = homebrew
	code := h.run("--from-dir", h.relDir, "--version", "v0.3.0")
	if code == 0 || h.startCalls != 0 {
		t.Fatalf("a package-manager path was overwritten (exit %d):\n%s", code, h.all())
	}
	mustContainUp(t, h.errb.String(), "brew upgrade cirak")
	if b, _ := os.ReadFile(homebrew); string(b) != "pkg" {
		t.Errorf("the package-manager binary was overwritten: %s", b)
	}
}

func TestUpgradeReplacesTheResolvedTargetOfASymlink(t *testing.T) {
	h := newUpHarness(t)
	h.buildRelease("v0.3.0", true)
	link := filepath.Join(h.base, "link-cirak")
	if err := os.Symlink(h.exe, link); err != nil {
		t.Fatal(err)
	}
	h.exe = link
	code := h.run("--from-dir", h.relDir, "--version", "v0.3.0")
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, h.all())
	}
	if target, err := os.Readlink(link); err != nil || target != filepath.Join(h.base, "bin", "cirak") {
		t.Errorf("the symlink was not kept: %v %v", target, err)
	}
	if !strings.Contains(string(h.installedBytes()), "echo cirak v0.3.0") {
		t.Errorf("the target was not replaced: %s", h.installedBytes())
	}
}

func TestUpgradeRefusesWhileExecutionsAreInFlight(t *testing.T) {
	h := newUpHarness(t)
	h.buildRelease("v0.3.0", true)
	h.inFlight = 2
	code := h.run("--from-dir", h.relDir, "--version", "v0.3.0")
	if code == 0 || h.startCalls != 0 {
		t.Fatalf("an in-flight upgrade was accepted (exit %d):\n%s", code, h.all())
	}
	mustContainUp(t, h.errb.String(), "in flight", "--force")
}

func TestUpgradeUnknownInflightDefaultsToNo(t *testing.T) {
	h := newUpHarness(t)
	h.buildRelease("v0.3.0", true)
	h.probeErr = errors.New("connect admin socket: no such file")
	h.stdin = "\n"
	code := h.run("--from-dir", h.relDir, "--version", "v0.3.0")
	if code == 0 || h.startCalls != 0 {
		t.Fatalf("unknown in-flight with a default No was accepted (exit %d):\n%s", code, h.all())
	}
	mustContainUp(t, h.out.String(), "continue? [y/N]")
	mustContainUp(t, h.errb.String(), "in-flight")
}

func TestUpgradeForceOverridesUnknownInflight(t *testing.T) {
	h := newUpHarness(t)
	h.buildRelease("v0.3.0", true)
	h.probeErr = errors.New("socket gone")
	code := h.run("--from-dir", h.relDir, "--version", "v0.3.0", "--force")
	if code != 0 {
		t.Fatalf("--force was refused (exit %d):\n%s", code, h.all())
	}
	if lines := h.auditLines(); len(lines) == 0 || !strings.Contains(strings.Join(lines, "\n"), "force") {
		t.Errorf("the force decision was not audited: %v", lines)
	}
}

func TestUpgradeRollsBackWhenTheNewVersionDoesNotAnswer(t *testing.T) {
	h := newUpHarness(t)
	h.buildRelease("v0.3.0", true)
	h.newVer = "v0.2.0" // the "new" binary keeps answering the old version
	h.pollTimeoutForTest()
	h.sleepCalls = 0
	// bound the poll loop: the probe keeps returning v0.2.0, so it never succeeds; the harness pollTimeout is tiny.
	d := h.deps()
	d.pollTimeout = 1 * time.Millisecond
	d.sleep = func(time.Duration) { h.sleepCalls++ }
	if code := runUpgrade([]string{"--from-dir", h.relDir, "--version", "v0.3.0"}, d); code == 0 {
		t.Fatalf("a start that never answers was accepted:\n%s", h.all())
	}
	mustContainUp(t, h.all(), "rollback", "restored")
	if b, err := os.ReadFile(h.exe); err != nil || string(b) != "old-binary-v0.2.0" {
		t.Errorf("the previous binary was not restored: %q %v", b, err)
	}
	if h.startCalls < 2 {
		t.Errorf("the old binary was not restarted after the rollback (start calls %d)", h.startCalls)
	}
}

func (h *upHarness) pollTimeoutForTest() {}

func TestUpgradeCheckPrintsCurrentAndLatestOnly(t *testing.T) {
	h := newUpHarness(t)
	h.buildRelease("v0.3.0", true)
	code := h.run("--check", "--from-dir", h.relDir)
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, h.all())
	}
	mustContainUp(t, h.out.String(), "current: v0.2.0", "latest: v0.3.0")
	if h.startCalls != 0 {
		t.Errorf("--check acted on the service")
	}
}

func TestUpgradeDryRunStopsBeforeDownload(t *testing.T) {
	h := newUpHarness(t)
	code := h.run("--dry-run", "--version", "v0.3.0")
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, h.all())
	}
	mustContainUp(t, h.out.String(), "plan:", "nothing was downloaded")
	if h.startCalls != 0 || h.stopCalls != 0 {
		t.Errorf("--dry-run acted on the service")
	}
	if _, err := os.Stat(h.auditPath()); err == nil {
		t.Errorf("--dry-run wrote the audit log")
	}
}

func TestUpgradeRefusesADirectoryThatDoesNotPassTheChain(t *testing.T) {
	h := newUpHarness(t)
	h.buildRelease("v0.3.0", true)
	// an ancestor of the binary directory becomes group-writable: the section-4 chain refuses, naming doctor --fix.
	if err := os.Chmod(h.base, 0o775); err != nil {
		t.Fatal(err)
	}
	code := h.run("--from-dir", h.relDir, "--version", "v0.3.0")
	if code == 0 || h.startCalls != 0 {
		t.Fatalf("a group-writable ancestor was accepted (exit %d):\n%s", code, h.all())
	}
	mustContainUp(t, h.errb.String(), "doctor --fix")
}

func TestUpgradeRefusesANonWritableSystemBinary(t *testing.T) {
	h := newUpHarness(t)
	h.buildRelease("v0.3.0", true)
	sys := filepath.Join(h.base, "usr", "bin", "cirak")
	if err := os.MkdirAll(filepath.Dir(sys), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sys, []byte("sys"), 0o444); err != nil {
		t.Fatal(err)
	}
	// the directory decides: rename needs it writable (#1056 P1-3).
	if err := os.Chmod(filepath.Dir(sys), 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Dir(sys), 0o755) })
	h.exe = sys
	code := h.run("--from-dir", h.relDir, "--version", "v0.3.0")
	if code == 0 {
		t.Fatalf("a non-writable system binary was replaced (exit %d):\n%s", code, h.all())
	}
	mustContainUp(t, h.errb.String(), "install.sh --system")
	if strings.Contains(h.all(), "sudo ") {
		t.Errorf("the system command named sudo")
	}
}

func TestUpgradeRunsNothingBeforeVerification(t *testing.T) {
	h := newUpHarness(t)
	// an archive whose binary would leave a marker when run, with a bad checksum: refused before anything runs
	marker := filepath.Join(h.base, "EXECUTED")
	if err := os.MkdirAll(h.relDir, 0o755); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	body := "#!/bin/sh\ntouch " + marker + "\n"
	tw.WriteHeader(&tar.Header{Name: "cirak", Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg})
	tw.Write([]byte(body))
	tw.Close()
	gz.Close()
	name := fmt.Sprintf(release.ArchiveName, h.goos, h.goarch)
	os.WriteFile(filepath.Join(h.relDir, name), buf.Bytes(), 0o644)
	os.WriteFile(filepath.Join(h.relDir, release.ChecksumsName), []byte(strings.Repeat("b", 64)+"  "+name+"\n"), 0o644)
	code := h.run("--from-dir", h.relDir, "--version", "v0.3.0")
	if code == 0 {
		t.Fatalf("a bad checksum was accepted:\n%s", h.all())
	}
	if _, err := os.Stat(marker); err == nil {
		t.Errorf("the downloaded binary was executed before verification")
	}
}

func TestUpgradeNeverRunsCosignFromThePath(t *testing.T) {
	src, err := os.ReadFile("upgrade.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"exec.Command", "exec.LookPath", "LookPath(\"cosign\")", "\"cosign\""} {
		if strings.Contains(string(src), forbidden) {
			t.Errorf("upgrade.go may not run or search a PATH cosign (%q)", forbidden)
		}
	}
}

func TestReplaceBinaryRefusesASymlinkAtTheOldPath(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "cirak")
	if err := os.WriteFile(target, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/tmp/attacker", target+".old"); err != nil {
		t.Fatal(err)
	}
	if _, err := replaceBinary(target, []byte("new"), nil); err == nil {
		t.Fatal("a symlink at the .old path was followed")
	}
	if b, _ := os.ReadFile(target); string(b) != "old" {
		t.Errorf("the target was changed although the replacement was refused: %q", b)
	}
}
