package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/console"
	"github.com/nevzatcirak/cirak/internal/release"
)

// rc.8 follow-up to #1102: `cirak console install-extension --from-release <tag>` takes the pinned attach .vsix from the signed release instead of a local
// Node build. It uses the verified path of `cirak upgrade` (https only, the fixed release base, the Sigstore bundle of checksums.txt, the identity pinned to
// release.yml at that tag), then requires the package's sha256 to equal BOTH its checksums.txt entry AND the value compiled into this binary, and only then
// runs the existing private-copy install. Nothing is installed from bytes that failed any of those.

const relTag = "v0.2.0"

func relIdentity(tag string) string {
	return "https://github.com/nevzatcirak/cirak/.github/workflows/release.yml@refs/tags/" + tag
}

func shaOf(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

type relRig struct {
	vsix, checksums, bundle []byte
	fetched                 []string
	fetchErr                map[string]error
	verified                *release.Verified
	verifyErr               error
	verifyCalls             int
	verifyBundle, verifySum []byte
}

func newRelRig(t *testing.T, vsix string) *relRig {
	t.Helper()
	r := &relRig{vsix: []byte(vsix), bundle: []byte("sigstore-bundle"), fetchErr: map[string]error{}, verified: &release.Verified{Identity: relIdentity(relTag)}}
	r.checksums = []byte("1111111111111111111111111111111111111111111111111111111111111111  cirak_linux_amd64.tar.gz\n" + shaOf(r.vsix) + "  " + attachAssetName() + "\n")
	withPin(t, shaOf(r.vsix))
	return r
}

func (r *relRig) fetch(_ context.Context, base, tag, name string) ([]byte, error) {
	r.fetched = append(r.fetched, base+"|"+tag+"|"+name)
	if err := r.fetchErr[name]; err != nil {
		return nil, err
	}
	switch name {
	case release.ChecksumsName:
		return r.checksums, nil
	case release.BundleName:
		return r.bundle, nil
	case attachAssetName():
		return r.vsix, nil
	}
	return nil, errors.New("no such file " + name)
}

func (r *relRig) verify(bundle, sums []byte) (*release.Verified, error) {
	r.verifyCalls++
	r.verifyBundle, r.verifySum = bundle, sums
	return r.verified, r.verifyErr
}

func (r *relRig) deps(run *extRun) (consoleDeps, *bytes.Buffer, *bytes.Buffer) {
	d, out, errb := extDeps(run)
	d.fetch, d.verify = r.fetch, r.verify
	return d, out, errb
}

func listing() map[string]string {
	return map[string]string{"/usr/local/bin/code-server --list-extensions --show-versions": "cirak.cirak-attach@" + console.AttachExtensionVersion + "\n"}
}

func TestInstallFromReleaseVerifiesThenInstallsTheExactBytes(t *testing.T) {
	r := newRelRig(t, "the signed release vsix")
	var staged []byte
	run := &extRun{out: listing()}
	d, out, errb := r.deps(run)
	d.runCmd = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if len(args) == 2 && args[0] == "--install-extension" {
			b, err := os.ReadFile(args[1])
			if err != nil {
				t.Errorf("the staged file is unreadable: %v", err)
			}
			staged = b
		}
		return run.run(ctx, name, args...)
	}
	if code := runConsole([]string{"install-extension", "--from-release", relTag}, d); code != 0 {
		t.Fatalf("exit %d\n%s%s", code, out, errb)
	}
	want := []string{
		release.DefaultBase + "|" + relTag + "|" + release.ChecksumsName,
		release.DefaultBase + "|" + relTag + "|" + release.BundleName,
		release.DefaultBase + "|" + relTag + "|" + attachAssetName(),
	}
	if strings.Join(r.fetched, "\n") != strings.Join(want, "\n") {
		t.Fatalf("fetched %v, want exactly %v (the fixed release base, the tag, the three names)", r.fetched, want)
	}
	if r.verifyCalls != 1 || !bytes.Equal(r.verifyBundle, r.bundle) || !bytes.Equal(r.verifySum, r.checksums) {
		t.Fatalf("the bundle was not verified over exactly the downloaded checksums.txt: %d calls", r.verifyCalls)
	}
	if !bytes.Equal(staged, r.vsix) {
		t.Fatalf("code-server was given %q, want the verified bytes", staged)
	}
	if !strings.Contains(out.String(), "verified: the Sigstore signature of checksums.txt names release.yml at "+relTag) || !strings.Contains(out.String(), "sha256 "+shaOf(r.vsix)) ||
		!strings.Contains(out.String(), "installed cirak.cirak-attach") {
		t.Fatalf("the verification and the result are not printed:\n%s", out)
	}
	for _, c := range run.calls {
		if c[0] == "sh" || c[0] == "bash" {
			t.Fatalf("a shell was run: %v", c)
		}
	}
}

func TestInstallFromReleaseRefusesWhateverFailsAVerificationStepWithoutRunningCodeServer(t *testing.T) {
	cases := []struct {
		name  string
		tweak func(*relRig)
		want  string
	}{
		{"no signature bundle", func(r *relRig) { r.fetchErr[release.BundleName] = errors.New("unexpected status 404 Not Found") }, "signature bundle"},
		{"the signature does not verify", func(r *relRig) { r.verifyErr = errors.New("bad signature") }, "signature verification failed"},
		{"the signature names another tag", func(r *relRig) { r.verified = &release.Verified{Identity: relIdentity("v0.1.9")} }, "names v0.1.9"},
		{"the signature names no tag", func(r *relRig) { r.verified = &release.Verified{Identity: "https://example.test/x"} }, "names no release tag"},
		{"the release has no checksums.txt", func(r *relRig) { r.fetchErr[release.ChecksumsName] = errors.New("unexpected status 404") }, release.ChecksumsName},
		{"the release has no attach package", func(r *relRig) { r.fetchErr[attachAssetName()] = errors.New("unexpected status 404") }, attachAssetName()},
		{"checksums.txt does not list the package", func(r *relRig) {
			r.checksums = []byte("1111111111111111111111111111111111111111111111111111111111111111  cirak_linux_amd64.tar.gz\n")
		}, "does not list"},
		{"the package differs from its checksums entry", func(r *relRig) { r.vsix = append([]byte("tampered "), r.vsix...) }, "checksum mismatch"},
		{"a malformed checksums entry", func(r *relRig) { r.checksums = []byte("abc  " + attachAssetName() + "\n") }, "does not list"},
		{"signed and listed, but not the value pinned in this binary", func(r *relRig) {
			r.vsix = []byte("another build")
			r.checksums = []byte(shaOf(r.vsix) + "  " + attachAssetName() + "\n")
		}, "not the pinned"},
		{"an oversize package", func(r *relRig) {
			r.vsix = bytes.Repeat([]byte("x"), maxVsixBytes+1)
			r.checksums = []byte(shaOf(r.vsix) + "  " + attachAssetName() + "\n")
			console.AttachExtensionSHA256 = shaOf(r.vsix)
		}, "at most"},
		{"an empty package", func(r *relRig) {
			r.vsix = nil
			r.checksums = []byte(shaOf(r.vsix) + "  " + attachAssetName() + "\n")
			console.AttachExtensionSHA256 = shaOf(r.vsix)
		}, "empty"},
	}
	for _, tc := range cases {
		r := newRelRig(t, "the signed release vsix")
		tc.tweak(r)
		run := &extRun{out: listing()}
		d, out, errb := r.deps(run)
		code := runConsole([]string{"install-extension", "--from-release", relTag}, d)
		if code == 0 || len(run.calls) != 0 || !strings.Contains(errb.String(), tc.want) || strings.Contains(out.String(), "installed") {
			t.Errorf("%s: exit %d, %d commands run, stderr %q (want %q)", tc.name, code, len(run.calls), errb.String(), tc.want)
		}
	}
}

func TestInstallFromReleaseVerifiesTheSignatureBeforeItTrustsAnyEntry(t *testing.T) {
	// a package that matches its (unsigned, forged) checksums entry and the pin must still be refused when the signature does not verify
	r := newRelRig(t, "the signed release vsix")
	r.verifyErr = errors.New("certificate identity does not match")
	run := &extRun{out: listing()}
	d, _, errb := r.deps(run)
	if code := runConsole([]string{"install-extension", "--from-release", relTag}, d); code == 0 || len(run.calls) != 0 || !strings.Contains(errb.String(), "signature verification failed") {
		t.Fatalf("exit %d, %d commands run\n%s", code, len(run.calls), errb)
	}
}

func TestInstallFromReleaseRefusesABadTagAndConflictingFlagsBeforeAnyRequest(t *testing.T) {
	path, _ := writeVsix(t, "x")
	for name, args := range map[string][]string{
		"latest":                   {"--from-release", "latest"},
		"no v":                     {"--from-release", "0.2.0"},
		"a path":                   {"--from-release", "../v0.2.0"},
		"a slash":                  {"--from-release", "v0.2.0/x"},
		"a shell metacharacter":    {"--from-release", "v0.2.0;id"},
		"a space":                  {"--from-release", "v0.2.0 x"},
		"a url":                    {"--from-release", "https://evil.test/v1"},
		"an empty tag":             {"--from-release", ""},
		"a newline":                {"--from-release", "v0.2.0\n"},
		"with --vsix":              {"--from-release", relTag, "--vsix", path},
		"with --check":             {"--from-release", relTag, "--check"},
		"a second argument":        {"--from-release", relTag, "extra"},
		"an insecure flag":         {"--from-release", relTag, "--insecure-checksum-only"},
		"a relative --code-server": {"--from-release", relTag, "--code-server", "code-server"},
	} {
		r := newRelRig(t, "x")
		run := &extRun{out: listing()}
		d, _, _ := r.deps(run)
		if code := runConsole(append([]string{"install-extension"}, args...), d); code == 0 || len(r.fetched) != 0 || len(run.calls) != 0 || r.verifyCalls != 0 {
			t.Errorf("%s: exit %d, %d fetches, %d verifications, %d commands", name, code, len(r.fetched), r.verifyCalls, len(run.calls))
		}
	}
}

func TestInstallFromReleaseNeverSkipsTheSignatureNorTakesAFlagToDoSo(t *testing.T) {
	r := newRelRig(t, "x")
	run := &extRun{out: listing()}
	d, _, _ := r.deps(run)
	if code := runConsole([]string{"install-extension", "--from-release", relTag, "--insecure-checksum-only"}, d); code == 0 || r.verifyCalls != 0 {
		t.Fatalf("an insecure mode exists: exit %d", code)
	}
	if strings.Contains(consoleUsage, "insecure") {
		t.Error("the usage offers an insecure mode")
	}
	if !strings.Contains(consoleUsage, "--from-release") {
		t.Error("the usage does not name --from-release")
	}
}

func TestTheAttachAssetNameIsTheOneTheBuildWritesAndThePinnedFileNames(t *testing.T) {
	if got := attachAssetName(); got != fmt.Sprintf("cirak-attach-%s.vsix", console.AttachExtensionVersion) {
		t.Fatalf("asset name %q", got)
	}
	pin, err := os.ReadFile("../../extension/cirak-attach/PINNED.json")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(pin), `"vsix": "`+attachAssetName()+`"`) {
		t.Errorf("PINNED.json does not name %s: the build and the installer disagree about the asset", attachAssetName())
	}
}
