package releasecheck

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/release"
)

// ADR-032 S3 parity (item 2 step 2, D54 Q1): the identity pin, the issuer and the positive verification line
// of `cirak upgrade` and install.sh stay aligned. The rules cannot drift between the two rule sets.

func readRepoFile(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(repoRoot(t), rel))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// shellLiteral extracts the single-quoted value assigned to name in a POSIX sh file.
func shellLiteral(src, name string) string {
	for _, line := range strings.Split(src, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, name+"=") {
			continue
		}
		val := strings.TrimPrefix(trimmed, name+"=")
		return strings.Trim(val, "'")
	}
	return ""
}

func TestUpgradeIdentityPinParityWithInstallSh(t *testing.T) {
	install := readRepoFile(t, "install.sh")
	wantRe := shellLiteral(install, "identity_re")
	wantIssuer := shellLiteral(install, "oidc_issuer")
	if wantRe == "" || wantIssuer == "" {
		t.Fatal("install.sh does not define identity_re/oidc_issuer")
	}
	if release.IdentityPattern != wantRe {
		t.Errorf("identity pin drift: Go %q vs install.sh %q", release.IdentityPattern, wantRe)
	}
	if release.Issuer != wantIssuer {
		t.Errorf("issuer drift: Go %q vs install.sh %q", release.Issuer, wantIssuer)
	}
	// both rule sets must pin the workflow path and the refs/tags/v* ref, not the repository alone
	re, err := regexp.Compile(wantRe)
	if err != nil {
		t.Fatalf("identity_re does not compile: %v", err)
	}
	if !re.MatchString("https://github.com/nevzatcirak/cirak/.github/workflows/release.yml@refs/tags/v0.4.0") {
		t.Errorf("%q does not match a release identity", wantRe)
	}
	for _, bad := range []string{
		"https://github.com/nevzatcirak/cirak/.github/workflows/release.yml@refs/heads/main",
		"https://github.com/attacker/cirak/.github/workflows/release.yml@refs/tags/v0.4.0",
		"https://github.com/nevzatcirak/cirak/.github/workflows/other.yml@refs/tags/v0.4.0",
	} {
		if re.MatchString(bad) {
			t.Errorf("%q wrongly matches %q", wantRe, bad)
		}
	}
}

func TestInstallPrintsThePositiveVerificationLine(t *testing.T) {
	e := newInstallEnv(t)
	e.release("v0.1.0", "linux", "amd64", true)
	e.fake("cosign", `printf '%s\n' "$*" >> "$COSIGN_LOG"; exit 0`)
	e.extra = []string{"COSIGN_LOG=" + filepath.Join(e.root, "cosign.log")}
	out, code := e.run("--from-dir", e.fixture)
	if code != 0 {
		t.Fatalf("cosign ok: exit %d:\n%s", code, out)
	}
	line := "verified: sha256 ok; cosign bundle ok (identity " + shellLiteral(readRepoFile(t, "install.sh"), "identity_re") + ", issuer " + shellLiteral(readRepoFile(t, "install.sh"), "oidc_issuer") + ")"
	if !strings.Contains(out, line) {
		t.Errorf("the positive verification line is missing:\n%s", out)
	}
}

func TestInstallPrintsThePositiveLineOnTheAlreadyInstalledPath(t *testing.T) {
	e := newInstallEnv(t)
	e.release("v0.1.0", "linux", "amd64", true)
	e.fake("cosign", `exit 0`)
	if out, code := e.run("--from-dir", e.fixture); code != 0 {
		t.Fatalf("first run: exit %d:\n%s", code, out)
	}
	out, code := e.run("--from-dir", e.fixture)
	if code != 0 {
		t.Fatalf("second run: exit %d:\n%s", code, out)
	}
	if !strings.Contains(out, "verified: sha256 ok; cosign bundle ok") {
		t.Errorf("the already-installed path lacks the positive line:\n%s", out)
	}
	if !strings.Contains(out, "is already installed") {
		t.Errorf("the already-installed message is missing:\n%s", out)
	}
}

func TestInstallPrintsASha256OnlyLineWithoutCosign(t *testing.T) {
	e := newInstallEnv(t)
	e.release("v0.1.0", "linux", "amd64", true)
	out, code := e.run("--from-dir", e.fixture)
	if code != 0 {
		t.Fatalf("without cosign: exit %d:\n%s", code, out)
	}
	if !strings.Contains(out, "verified: sha256 ok") || !strings.Contains(out, "verified by sha256 only") {
		t.Errorf("the sha256-only positive line is missing:\n%s", out)
	}
	if strings.Contains(out, "cosign bundle ok") {
		t.Errorf("a sha256-only install claimed a cosign verification:\n%s", out)
	}
}
