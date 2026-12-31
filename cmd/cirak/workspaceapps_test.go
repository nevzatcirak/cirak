package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"debug/elf"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/release"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
)

// W7 (task #1693): `cirak workspace apps build|pin`. Fake ELF programs and a fake release client; nothing is downloaded and no file outside a temporary tree is read.

func appsELF(m elf.Machine, dynamic bool, pad int) []byte {
	var b bytes.Buffer
	phnum := uint16(1)
	if dynamic {
		phnum = 2
	}
	b.Write([]byte{0x7f, 'E', 'L', 'F', 2, 1, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0})
	for _, v := range []any{uint16(elf.ET_EXEC), uint16(m), uint32(1), uint64(0x400000), uint64(64), uint64(0), uint32(0), uint16(64), uint16(56), phnum, uint16(64), uint16(0), uint16(0)} {
		_ = binary.Write(&b, binary.LittleEndian, v)
	}
	ph := func(t elf.ProgType) {
		for _, v := range []any{uint32(t), uint32(5), uint64(0), uint64(0), uint64(0), uint64(0), uint64(0), uint64(8)} {
			_ = binary.Write(&b, binary.LittleEndian, v)
		}
	}
	ph(elf.PT_LOAD)
	if dynamic {
		ph(elf.PT_INTERP)
	}
	b.Write(bytes.Repeat([]byte{0}, pad))
	return b.Bytes()
}

func appsArchive(t *testing.T, m elf.Machine) []byte {
	t.Helper()
	var raw bytes.Buffer
	zw := gzip.NewWriter(&raw)
	tw := tar.NewWriter(zw)
	for i, n := range []string{"cirak-ws-run", "cirak-ws-agent"} {
		d := appsELF(m, false, 8+i)
		if err := tw.WriteHeader(&tar.Header{Name: n, Typeflag: tar.TypeReg, Mode: 0o755, Size: int64(len(d))}); err != nil {
			t.Fatal(err)
		}
		_, _ = tw.Write(d)
	}
	tw.Close()
	zw.Close()
	return raw.Bytes()
}

type appsRig struct {
	t           *testing.T
	dir         string
	archive     []byte
	checksums   []byte
	claudePath  string
	claude      []byte
	out         string
	stdout      bytes.Buffer
	stderr      bytes.Buffer
	fetched     []string
	fetchErr    map[string]error
	verified    *release.Verified
	verifyErr   error
	verifyCalls int
}

func newAppsRig(t *testing.T) *appsRig {
	t.Helper()
	r := &appsRig{t: t, dir: t.TempDir(), fetchErr: map[string]error{}, verified: &release.Verified{Identity: relIdentity("v0.9.0")}}
	r.archive = appsArchive(t, elf.EM_X86_64)
	r.checksums = []byte(strings.Repeat("1", 64) + "  cirak_linux_amd64.tar.gz\n" + shaOf(r.archive) + "  " + docker.WsPartsAssetName("amd64") + "\n")
	r.claude = appsELF(elf.EM_X86_64, true, 3)
	r.claudePath = filepath.Join(r.dir, "claude-bin")
	if err := os.WriteFile(r.claudePath, r.claude, 0o700); err != nil {
		t.Fatal(err)
	}
	r.out = filepath.Join(r.dir, "apps")
	return r
}

func (r *appsRig) deps() appsDeps {
	return appsDeps{ctx: context.Background(), goarch: "amd64", stdout: &r.stdout, stderr: &r.stderr,
		fetch: func(_ context.Context, base, tag, name string) ([]byte, error) {
			r.fetched = append(r.fetched, tag+"|"+name)
			if err := r.fetchErr[name]; err != nil {
				return nil, err
			}
			switch name {
			case release.ChecksumsName:
				return r.checksums, nil
			case release.BundleName:
				return []byte("bundle"), nil
			case docker.WsPartsAssetName("amd64"):
				return r.archive, nil
			}
			return nil, errors.New("no such file " + name)
		},
		verify: func(b, c []byte) (*release.Verified, error) {
			r.verifyCalls++
			return r.verified, r.verifyErr
		}}
}

func (r *appsRig) run(args ...string) int {
	r.stdout.Reset()
	r.stderr.Reset()
	return runWorkspace(append([]string{"apps"}, args...), r.deps())
}

func (r *appsRig) pinOf(t *testing.T) string {
	t.Helper()
	got, err := docker.VolumeDigest(os.DirFS(r.out))
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestAppsBuildFromAReleaseVerifiesTheSignatureThenTheChecksumAndPrintsThePin(t *testing.T) {
	r := newAppsRig(t)
	if code := r.run("build", "--out", r.out, "--claude", r.claudePath, "--claude-sha256", shaOf(r.claude), "--from-release", "v0.9.0"); code != 0 {
		t.Fatalf("exit %d: %s", code, r.stderr.String())
	}
	pin := r.pinOf(t)
	if !strings.Contains(r.stdout.String(), "apps.volume pin:\n"+pin+"\n") || !strings.Contains(r.stdout.String(), "Sigstore signature") || !strings.Contains(r.stdout.String(), "Cirak does not publish Claude Code") {
		t.Errorf("stdout: %s", r.stdout.String())
	}
	if r.verifyCalls != 1 || len(r.fetched) != 3 || r.fetched[2] != "v0.9.0|"+docker.WsPartsAssetName("amd64") {
		t.Errorf("the order: %v, verify calls %d (the archive is fetched last, after the signature)", r.fetched, r.verifyCalls)
	}
	// `pin` prints the same digest for the directory that exists
	if code := r.run("pin", r.out); code != 0 || strings.TrimSpace(r.stdout.String()) != pin {
		t.Errorf("pin: %d %q", code, r.stdout.String())
	}
}

func TestAppsBuildRefusesAReleaseThatIsNotSignedChecksummedOrTheTagAsked(t *testing.T) {
	cases := map[string]struct {
		mod  func(r *appsRig)
		want string
	}{
		"the bundle is missing":         {func(r *appsRig) { r.fetchErr[release.BundleName] = errors.New("404") }, "no signature bundle"},
		"the signature fails":           {func(r *appsRig) { r.verifyErr = errors.New("bad bundle") }, "signature verification failed"},
		"the signature names another":   {func(r *appsRig) { r.verified = &release.Verified{Identity: relIdentity("v0.1.0")} }, "names v0.1.0"},
		"the signature names no tag":    {func(r *appsRig) { r.verified = &release.Verified{Identity: "https://example.test/x"} }, "names no release tag"},
		"the release has no such asset": {func(r *appsRig) { r.checksums = []byte(strings.Repeat("1", 64) + "  cirak_linux_amd64.tar.gz\n") }, "does not list"},
		"the archive is not its entry":  {func(r *appsRig) { r.archive = append([]byte(nil), r.archive...); r.archive[len(r.archive)-1] ^= 1 }, "checksum mismatch"},
		"the archive cannot be fetched": {func(r *appsRig) { r.fetchErr[docker.WsPartsAssetName("amd64")] = errors.New("404") }, "cannot get"},
	}
	for name, c := range cases {
		r := newAppsRig(t)
		c.mod(r)
		if code := r.run("build", "--out", r.out, "--claude", r.claudePath, "--from-release", "v0.9.0"); code == 0 || !strings.Contains(r.stderr.String(), c.want) {
			t.Errorf("%s: exit %d, stderr %q (want %q)", name, code, r.stderr.String(), c.want)
		}
		if _, err := os.Lstat(r.out); err == nil {
			t.Errorf("%s: a directory was made", name)
		}
	}
	r := newAppsRig(t)
	for _, tag := range []string{"latest", "", "v1;rm", "main"} {
		if code := r.run("build", "--out", r.out, "--claude", r.claudePath, "--from-release", tag); code == 0 || len(r.fetched) != 0 {
			t.Errorf("tag %q: exit %d, fetched %v", tag, code, r.fetched)
		}
	}
}

func TestAppsBuildOfflineChecksTheArchiveAgainstTheChecksumsFileAndSaysTheSignatureIsNotChecked(t *testing.T) {
	r := newAppsRig(t)
	arch := filepath.Join(r.dir, docker.WsPartsAssetName("amd64"))
	sums := filepath.Join(r.dir, "checksums.txt")
	if err := os.WriteFile(arch, r.archive, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sums, r.checksums, 0o600); err != nil {
		t.Fatal(err)
	}
	if code := r.run("build", "--out", r.out, "--claude", r.claudePath, "--archive", arch, "--checksums", sums); code != 0 {
		t.Fatalf("exit %d: %s", code, r.stderr.String())
	}
	if out := r.stdout.String(); !strings.HasPrefix(out, "checksum matched: ") || strings.Contains(out, "verified") {
		t.Errorf("an unsigned check must not read as verified: %q", out) // D P3-6 of #1706
	}
	if !strings.Contains(r.stdout.String(), "was NOT checked") || r.verifyCalls != 0 || len(r.fetched) != 0 {
		t.Errorf("stdout %q, verify %d, fetched %v", r.stdout.String(), r.verifyCalls, r.fetched)
	}
	// another archive under the same name is refused by its checksum, and the output is not made
	r2 := newAppsRig(t)
	bad := filepath.Join(r2.dir, docker.WsPartsAssetName("amd64"))
	_ = os.WriteFile(bad, appsArchive(t, elf.EM_AARCH64), 0o600)
	_ = os.WriteFile(sums, r2.checksums, 0o600)
	if code := r2.run("build", "--out", r2.out, "--claude", r2.claudePath, "--archive", bad, "--checksums", sums); code == 0 || !strings.Contains(r2.stderr.String(), "checksum mismatch") {
		t.Errorf("a different archive: exit %d %q", code, r2.stderr.String())
	}
	// the archive's name is the asset's, so a renamed file is refused before its sum is trusted
	renamed := filepath.Join(r.dir, "parts.tar.gz")
	_ = os.WriteFile(renamed, r.archive, 0o600)
	r3 := newAppsRig(t)
	if code := r3.run("build", "--out", r3.out, "--claude", r3.claudePath, "--archive", renamed, "--checksums", sums); code == 0 || !strings.Contains(r3.stderr.String(), "this volume needs") {
		t.Errorf("a renamed archive: exit %d %q", code, r3.stderr.String())
	}
}

func TestAppsBuildRefusesWhatItWasNotAskedClearly(t *testing.T) {
	r := newAppsRig(t)
	link := filepath.Join(r.dir, "claude-link")
	if err := os.Symlink(r.claudePath, link); err != nil {
		t.Fatal(err)
	}
	ok := []string{"build", "--out", r.out, "--claude", r.claudePath, "--from-release", "v0.9.0"}
	cases := map[string][]string{
		"no --out":                   {"build", "--claude", r.claudePath, "--from-release", "v0.9.0"},
		"no --claude":                {"build", "--out", r.out, "--from-release", "v0.9.0"},
		"neither source":             {"build", "--out", r.out, "--claude", r.claudePath},
		"both sources":               {"build", "--out", r.out, "--claude", r.claudePath, "--from-release", "v0.9.0", "--archive", "/x", "--checksums", "/y"},
		"--archive without sums":     {"build", "--out", r.out, "--claude", r.claudePath, "--archive", "/x"},
		"a relative --out":           {"build", "--out", "apps", "--claude", r.claudePath, "--from-release", "v0.9.0"},
		"an arch that has no asset":  append(append([]string(nil), ok...), "--arch", "386"),
		"claude is a link":           {"build", "--out", r.out, "--claude", link, "--from-release", "v0.9.0"},
		"claude is a directory":      {"build", "--out", r.out, "--claude", r.dir, "--from-release", "v0.9.0"},
		"claude does not exist":      {"build", "--out", r.out, "--claude", r.dir + "/none", "--from-release", "v0.9.0"},
		"claude has another sum":     append(append([]string(nil), ok...), "--claude-sha256", strings.Repeat("0", 64)),
		"claude-sha256 is not a sum": append(append([]string(nil), ok...), "--claude-sha256", "ABC"),
		"an unknown flag":            append(append([]string(nil), ok...), "--force"),
		"a stray argument":           append(append([]string(nil), ok...), "extra"),
	}
	for name, args := range cases {
		if code := r.run(args...); code == 0 {
			t.Errorf("%s: accepted", name)
		}
		if len(r.fetched) != 0 {
			t.Errorf("%s: something was fetched", name)
		}
		if _, err := os.Lstat(r.out); err == nil {
			t.Errorf("%s: a directory was made", name)
		}
	}
	if code := runWorkspace([]string{"apps"}, r.deps()); code != 2 {
		t.Errorf("no subcommand: %d", code)
	}
	if code := runWorkspace([]string{"list"}, r.deps()); code != 2 {
		t.Errorf("another command: %d", code)
	}
	// an existing --out is never overwritten, and pin refuses a tree that is not clean
	_ = os.Mkdir(r.out, 0o755)
	if code := r.run(ok...); code == 0 || len(r.fetched) != 0 {
		t.Errorf("an existing directory was used or something was downloaded for it (%d, %v)", code, r.fetched)
	}
	_ = os.Symlink("/etc", filepath.Join(r.out, "l"))
	if code := r.run("pin", r.out); code == 0 || !strings.Contains(r.stderr.String(), "refused") {
		t.Errorf("pin of a tree with a link: %d %q", code, r.stderr.String())
	}
	if code := r.run("pin", "relative"); code != 2 {
		t.Errorf("pin of a relative path: %d", code)
	}
}

// A P3-2 of #1705: the asset name comes from --arch, so the programs must be for that machine, not only for each other.
func TestAppsBuildRefusesProgramsOfAnotherMachineThanTheArchAsked(t *testing.T) {
	r := newAppsRig(t)
	r.archive = appsArchive(t, elf.EM_AARCH64)
	r.claude = appsELF(elf.EM_AARCH64, true, 3)
	_ = os.WriteFile(r.claudePath, r.claude, 0o700)
	r.checksums = []byte(shaOf(r.archive) + "  " + docker.WsPartsAssetName("amd64") + "\n") // a release that named arm64 programs amd64
	if code := r.run("build", "--out", r.out, "--claude", r.claudePath, "--from-release", "v0.9.0"); code == 0 || !strings.Contains(r.stderr.String(), "arm64") || !strings.Contains(r.stderr.String(), "amd64") {
		t.Errorf("exit %d: %s", code, r.stderr.String())
	}
	if _, err := os.Lstat(r.out); err == nil {
		t.Error("a directory was made")
	}
}

// DOCKER-8-2 (D240): `apps build --without-claude` makes the parts a first install can bring: the wrapper and the agent, never Claude Code.
func TestAppsBuildWithoutClaudeMakesThePartsAndSaysClaudeIsNotInThem(t *testing.T) {
	r := newAppsRig(t)
	if code := r.run("build", "--out", r.out, "--without-claude", "--from-release", "v0.9.0"); code != 0 {
		t.Fatalf("exit %d: %s", code, r.stderr.String())
	}
	pin := r.pinOf(t)
	out := r.stdout.String()
	if !strings.Contains(out, "apps.volume pin:\n"+pin+"\n") || !strings.Contains(out, "without Claude Code") || !strings.Contains(out, "claude_cli") || strings.Contains(out, "bin/claude (sha256") {
		t.Errorf("stdout: %s", out)
	}
	if _, err := os.Lstat(filepath.Join(r.out, "bin", "claude")); err == nil {
		t.Error("a Claude binary is in the volume")
	}
	if r.verifyCalls != 1 || len(r.fetched) != 3 || r.fetched[2] != "v0.9.0|"+docker.WsPartsAssetName("amd64") {
		t.Errorf("the signature is checked first even without Claude: %v, verify calls %d", r.fetched, r.verifyCalls)
	}
	// the offline way keeps its words about the signature
	r2 := newAppsRig(t)
	sums := filepath.Join(r2.dir, "checksums.txt")
	arch := filepath.Join(r2.dir, docker.WsPartsAssetName("amd64"))
	if err := os.WriteFile(sums, r2.checksums, 0o600); err != nil || os.WriteFile(arch, r2.archive, 0o600) != nil {
		t.Fatal("setup")
	}
	if code := r2.run("build", "--out", r2.out, "--without-claude", "--archive", arch, "--checksums", sums); code != 0 || !strings.Contains(r2.stdout.String(), "NOT a verification") {
		t.Errorf("offline: %d %s %s", code, r2.stdout.String(), r2.stderr.String())
	}
}

func TestAppsBuildWithoutClaudeRefusesToBeAskedBothWaysOrNeither(t *testing.T) {
	r := newAppsRig(t)
	for name, args := range map[string][]string{
		"without and a binary":         {"build", "--out", r.out, "--without-claude", "--claude", r.claudePath, "--from-release", "v0.9.0"},
		"without and a sum":            {"build", "--out", r.out, "--without-claude", "--claude-sha256", strings.Repeat("a", 64), "--from-release", "v0.9.0"},
		"neither":                      {"build", "--out", r.out, "--from-release", "v0.9.0"},
		"without=false is no answer":   {"build", "--out", r.out, "--without-claude=false", "--from-release", "v0.9.0"},
		"without and no source":        {"build", "--out", r.out, "--without-claude"},
		"without and a relative out":   {"build", "--out", "apps", "--without-claude", "--from-release", "v0.9.0"},
		"without and an arch no asset": {"build", "--out", r.out, "--without-claude", "--arch", "386", "--from-release", "v0.9.0"},
	} {
		if code := r.run(args...); code == 0 {
			t.Errorf("%s: accepted", name)
		}
		if len(r.fetched) != 0 {
			t.Errorf("%s: something was fetched", name)
		}
		if _, err := os.Lstat(r.out); err == nil {
			t.Errorf("%s: a directory was made", name)
		}
	}
	// neither way named is a usage error (2) before anything is read, not a failure of reading "" as a file
	if code := r.run("build", "--out", r.out, "--from-release", "v0.9.0"); code != 2 || !strings.Contains(r.stderr.String(), "usage:") {
		t.Errorf("neither --claude nor --without-claude: %d %q", code, r.stderr.String())
	}
	if !strings.Contains(appsUsage, "--without-claude") {
		t.Error("the usage does not say --without-claude")
	}
}
