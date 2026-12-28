package releasecheck

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// The tests of the channels (ADR-026 sections 4.2, 4.3 and 8, slice S3): the Homebrew formula rendering, the npm
// packages and their launcher, and the rules of the channels workflow. Everything runs on a fixture release in a
// temporary directory: nothing is downloaded, published or pushed, and no token is needed.

// fakeBinary stands for the Go binary: it prints its arguments and, for a few first arguments, exits, waits or
// kills itself so that the launcher's pass-through can be asserted.
const fakeBinary = `#!/bin/sh
printf 'ARGS:%s\n' "$*"
case "$1" in
  exit7) exit 7 ;;
  marker) : > "$MARKER_FILE" ;;
  term) trap 'echo got-term; exit 3' TERM; echo ready; while :; do sleep 0.1; done ;;
  kill9) kill -KILL $$ ;;
esac
`

var channelPlatforms = []struct{ key, archive, os, cpu string }{
	{"linux-x64", "cirak_linux_amd64.tar.gz", "linux", "x64"},
	{"linux-arm64", "cirak_linux_arm64.tar.gz", "linux", "arm64"},
	{"darwin-x64", "cirak_darwin_amd64.tar.gz", "darwin", "x64"},
	{"darwin-arm64", "cirak_darwin_arm64.tar.gz", "darwin", "arm64"},
}

type member struct {
	name     string
	mode     int64
	data     string
	typeflag byte
	link     string
}

func tarGz(t *testing.T, members []member) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, m := range members {
		tf := m.typeflag
		if tf == 0 {
			tf = tar.TypeReg
		}
		h := &tar.Header{Name: m.name, Mode: m.mode, Typeflag: tf, Linkname: m.link}
		if tf == tar.TypeReg {
			h.Size = int64(len(m.data))
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if tf == tar.TypeReg {
			if _, err := tw.Write([]byte(m.data)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func digest(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

// fixtureRelease writes the four archives and checksums.txt of a fixture release and returns the directory.
// mutate may replace the members of one archive (by platform key) before it is packed and checksummed.
func fixtureRelease(t *testing.T, mutate func(key string, members []member) []member) string {
	t.Helper()
	dir := t.TempDir()
	var sums strings.Builder
	for _, p := range channelPlatforms {
		members := []member{{name: "cirak", mode: 0o755, data: fakeBinary + "# " + p.key + "\n"}, {name: "LICENSE", mode: 0o644, data: "license\n"}}
		if mutate != nil {
			members = mutate(p.key, members)
		}
		b := tarGz(t, members)
		if err := os.WriteFile(filepath.Join(dir, p.archive), b, 0o644); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&sums, "%s  %s\n", digest(b), p.archive)
	}
	fmt.Fprintf(&sums, "%s  install.sh\n", strings.Repeat("0", 64))
	if err := os.WriteFile(filepath.Join(dir, "checksums.txt"), []byte(sums.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func run(t *testing.T, dir string, env []string, name string, args ...string) (string, int) {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = env
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	if ee, ok := err.(*exec.ExitError); ok {
		return out.String(), ee.ExitCode()
	}
	if err != nil {
		t.Fatalf("%s %v: %v", name, args, err)
	}
	return out.String(), 0
}

func needTools(t *testing.T, names ...string) {
	t.Helper()
	for _, n := range names {
		if _, err := exec.LookPath(n); err != nil {
			t.Skipf("%s is not installed: this test did not run (UNVERIFIED)", n)
		}
	}
}

// npmEnv is a clean environment for node and npm: a temporary HOME, cache and TMPDIR, so nothing of the host is read
// or written.
func npmEnv(t *testing.T) ([]string, string) {
	t.Helper()
	tmp := t.TempDir()
	return []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + tmp, "TMPDIR=" + tmp, "LANG=C",
		"npm_config_cache=" + filepath.Join(tmp, "cache"), "npm_config_update_notifier=false",
		"npm_config_audit=false", "npm_config_fund=false",
	}, tmp
}

// currentKey is the platform key of the machine running the test, or "" when it is not one of the four.
func currentKey() string {
	arch := map[string]string{"amd64": "x64", "arm64": "arm64"}[runtime.GOARCH]
	if (runtime.GOOS != "linux" && runtime.GOOS != "darwin") || arch == "" {
		return ""
	}
	return runtime.GOOS + "-" + arch
}

// ---- Homebrew formula ---------------------------------------------------------------------------------------------

func renderFormula(t *testing.T, tag string, checksums string, extra ...string) (string, string, int) {
	t.Helper()
	needTools(t, "sh", "awk", "sed")
	dir := t.TempDir()
	file := filepath.Join(dir, "checksums.txt")
	if err := os.WriteFile(file, []byte(checksums), 0o644); err != nil {
		t.Fatal(err)
	}
	args := append([]string{filepath.Join(repoRoot(t), "scripts", "render-formula.sh"), tag, file}, extra...)
	cmd := exec.Command("sh", args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return stdout.String(), stderr.String(), code
}

func goodChecksums() (string, map[string]string) {
	digests := map[string]string{}
	var b strings.Builder
	for i, p := range channelPlatforms {
		d := strings.Repeat(fmt.Sprintf("%x", i+1), 64)
		digests[p.archive] = d
		fmt.Fprintf(&b, "%s  %s\n", d, p.archive)
	}
	fmt.Fprintf(&b, "%s  install.sh\n%s  cirak_linux_amd64.tar.gz.spdx.json\n", strings.Repeat("a", 64), strings.Repeat("b", 64))
	return b.String(), digests
}

func TestFormulaRendersFromTheChecksumsAndPinsEveryArchive(t *testing.T) {
	sums, digests := goodChecksums()
	out, errOut, code := renderFormula(t, "v0.1.0", sums)
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, errOut)
	}
	// no explicit version line: brew audit --strict calls it redundant with the version scanned from the URL
	if regexp.MustCompile(`(?m)^\s*version\s`).MatchString(out) {
		t.Errorf("the formula carries an explicit version line, which brew audit --strict rejects as redundant:\n%s", out)
	}
	if n := strings.Count(out, `url "https://github.com/nevzatcirak/cirak/releases/download/v0.1.0/cirak_`); n != 4 {
		t.Errorf("the version must be carried by the four release URLs, found %d:\n%s", n, out)
	}
	for _, p := range channelPlatforms {
		want := fmt.Sprintf("url \"https://github.com/nevzatcirak/cirak/releases/download/v0.1.0/%s\"\n      sha256 \"%s\"", p.archive, digests[p.archive])
		if !strings.Contains(out, want) {
			t.Errorf("the url of %s is not followed by its own sha256:\n%s", p.archive, out)
		}
	}
	if regexp.MustCompile(`@[A-Z0-9_]+@`).MatchString(out) {
		t.Errorf("a placeholder is left:\n%s", out)
	}
	// the bare version is accepted as well
	if out2, _, code2 := renderFormula(t, "0.1.0", sums); code2 != 0 || out2 != out {
		t.Errorf("a tag and the bare version must render the same formula (exit %d)", code2)
	}
}

func TestFormulaRenderRefusesAnythingBroken(t *testing.T) {
	good, _ := goodChecksums()
	drop := func(name string) string {
		var keep []string
		for _, l := range strings.Split(good, "\n") {
			if !strings.HasSuffix(l, "  "+name) {
				keep = append(keep, l)
			}
		}
		return strings.Join(keep, "\n")
	}
	cases := []struct{ name, tag, sums string }{
		{"a missing archive", "v0.1.0", drop("cirak_darwin_arm64.tar.gz")},
		{"a duplicated archive", "v0.1.0", good + strings.Repeat("c", 64) + "  cirak_linux_arm64.tar.gz\n"},
		{"a short digest", "v0.1.0", strings.Replace(good, strings.Repeat("1", 64), strings.Repeat("1", 63), 1)},
		{"an uppercase digest", "v0.1.0", strings.Replace(good, strings.Repeat("1", 64), strings.Repeat("A", 64), 1)},
		{"a digest that is not hex", "v0.1.0", strings.Replace(good, strings.Repeat("1", 64), strings.Repeat("g", 64), 1)},
		{"a pre-release tag", "v0.1.0-rc1", good},
		{"a two-part version", "v0.1", good},
		{"a four-part version", "v0.1.0.1", good},
		{"an empty tag", "", good},
		{"a tag with a slash", "v0.1.0/x", good},
		{"an empty checksums file", "v0.1.0", ""},
	}
	for _, c := range cases {
		out, _, code := renderFormula(t, c.tag, c.sums)
		if code == 0 || out != "" {
			t.Errorf("%s was accepted (exit %d), stdout %q", c.name, code, out)
		}
	}
	// a template that still holds a placeholder after the five known ones is refused, and nothing is printed
	tmpl := filepath.Join(t.TempDir(), "t.rb.tmpl")
	if err := os.WriteFile(tmpl, []byte("version \"@VERSION@\"\nextra \"@UNKNOWN_THING@\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, _, code := renderFormula(t, "v0.1.0", good, tmpl); code == 0 || out != "" {
		t.Errorf("a template with an unknown placeholder was accepted (exit %d), stdout %q", code, out)
	}
}

func TestFormulaTemplateIsAPlainFormulaThatOnlyInstallsAndRunsVersion(t *testing.T) {
	src := read(t, "packaging/homebrew/cirak.rb.tmpl")
	for _, want := range []string{"class Cirak < Formula", `license "Apache-2.0"`, `bin.install "cirak"`, `assert_match version.to_s, shell_output("#{bin}/cirak version")`} {
		if !strings.Contains(src, want) {
			t.Errorf("the formula lacks %q", want)
		}
	}
	if n := strings.Count(src, "\n      url "); n != 4 {
		t.Errorf("the formula has %d url lines, want 4 (one per archive)", n)
	}
	if n := strings.Count(src, "\n      sha256 "); n != 4 {
		t.Errorf("the formula has %d sha256 lines, want 4", n)
	}
	for _, line := range strings.Split(src, "\n") {
		if strings.Contains(line, "      url ") && !strings.Contains(line, `"https://github.com/nevzatcirak/cirak/releases/download/v@VERSION@/cirak_`) {
			t.Errorf("a url outside the release layout of this repository: %s", line)
		}
	}
	// the macOS caveat (tap contract item 3, D37): experimental, core features only, shown on macOS only
	for _, want := range []string{"  def caveats\n    return unless OS.mac?\n", "experimental", "core features only", "<<~EOS"} {
		if !strings.Contains(src, want) {
			t.Errorf("the formula template lacks the macOS caveat piece %q", want)
		}
	}
	for _, forbidden := range []string{"system ", "curl", "wget", "ENV", "post_install", "depends_on", "File.", "Dir.", "`", "open(", "eval", "require "} {
		if strings.Contains(src, forbidden) {
			t.Errorf("the formula contains %q: it must only install the verified binary and run `cirak version`", forbidden)
		}
	}
}

func TestFormulaIsValidRubyWhenRubyIsPresent(t *testing.T) {
	needTools(t, "ruby")
	sums, _ := goodChecksums()
	out, _, code := renderFormula(t, "v0.1.0", sums)
	if code != 0 {
		t.Fatal("render failed")
	}
	f := filepath.Join(t.TempDir(), "cirak.rb")
	if err := os.WriteFile(f, []byte(out), 0o644); err != nil {
		t.Fatal(err)
	}
	if o, c := run(t, "", os.Environ(), "ruby", "-c", f); c != 0 {
		t.Errorf("ruby -c: %s", o)
	}
}

func TestRenderScriptIsPlainShell(t *testing.T) {
	needTools(t, "sh")
	p := filepath.Join(repoRoot(t), "scripts", "render-formula.sh")
	if o, c := run(t, "", os.Environ(), "sh", "-n", p); c != 0 {
		t.Fatalf("sh -n: %s", o)
	}
	src := read(t, "scripts/render-formula.sh")
	for _, forbidden := range []string{"eval ", "curl", "wget", "$(curl", "nc ", "git "} {
		if strings.Contains(src, forbidden) {
			t.Errorf("render-formula.sh contains %q", forbidden)
		}
	}
}

// ---- npm packages -------------------------------------------------------------------------------------------------

func buildNPM(t *testing.T, assets string) (outDir, output string, code int, tmp string) {
	t.Helper()
	needTools(t, "node", "tar")
	env, tmp := npmEnv(t)
	outDir = filepath.Join(t.TempDir(), "out")
	output, code = run(t, repoRoot(t), env, "node", "scripts/build-npm.js", "v0.1.0", assets, outDir)
	return outDir, output, code, tmp
}

func readJSON(t *testing.T, path string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return m
}

func TestNpmBuildMakesTheLauncherAndFourPlatformPackagesWithoutInstallScripts(t *testing.T) {
	assets := fixtureRelease(t, nil)
	out, o, code, _ := buildNPM(t, assets)
	if code != 0 {
		t.Fatalf("build failed: %s", o)
	}
	main := readJSON(t, filepath.Join(out, "cirak", "package.json"))
	if main["name"] != "@nevzatcirak/cirak" || main["version"] != "0.1.0" {
		t.Errorf("launcher identity: %v %v", main["name"], main["version"])
	}
	if bin, _ := main["bin"].(map[string]any); bin["cirak"] != "bin/cirak.js" {
		t.Errorf("launcher bin: %v", main["bin"])
	}
	opt, _ := main["optionalDependencies"].(map[string]any)
	if len(opt) != 4 {
		t.Errorf("optionalDependencies: %v", opt)
	}
	pins := readJSON(t, filepath.Join(out, "cirak", "binaries.json"))
	for _, p := range channelPlatforms {
		name := "@nevzatcirak/cirak-" + p.key
		if opt[name] != "0.1.0" {
			t.Errorf("the launcher does not depend on %s at 0.1.0: %v", name, opt[name])
		}
		dir := filepath.Join(out, "cirak-"+p.key)
		pkg := readJSON(t, filepath.Join(dir, "package.json"))
		if pkg["name"] != name || pkg["version"] != "0.1.0" {
			t.Errorf("%s identity: %v %v", p.key, pkg["name"], pkg["version"])
		}
		if osv, _ := pkg["os"].([]any); len(osv) != 1 || osv[0] != p.os {
			t.Errorf("%s os: %v", p.key, pkg["os"])
		}
		if cpu, _ := pkg["cpu"].([]any); len(cpu) != 1 || cpu[0] != p.cpu {
			t.Errorf("%s cpu: %v", p.key, pkg["cpu"])
		}
		if _, has := pkg["bin"]; has {
			t.Errorf("%s declares a bin entry: only the launcher may", p.key)
		}
		b, err := os.ReadFile(filepath.Join(dir, "bin", "cirak"))
		if err != nil {
			t.Fatal(err)
		}
		if got := digest(b); pins[p.key] != got {
			t.Errorf("binaries.json pins %v for %s, the packaged binary is %s", pins[p.key], p.key, got)
		}
		if !strings.Contains(string(b), "# "+p.key) {
			t.Errorf("the binary of %s is not the one of its own archive", p.key)
		}
		if st, _ := os.Stat(filepath.Join(dir, "bin", "cirak")); st.Mode().Perm() != 0o755 {
			t.Errorf("%s binary mode %v", p.key, st.Mode().Perm())
		}
	}
	// no package of the set has an install script or a runtime dependency
	for _, d := range []string{"cirak", "cirak-linux-x64", "cirak-linux-arm64", "cirak-darwin-x64", "cirak-darwin-arm64"} {
		pkg := readJSON(t, filepath.Join(out, d, "package.json"))
		for _, k := range []string{"scripts", "dependencies", "devDependencies", "bundledDependencies", "gypfile"} {
			if _, has := pkg[k]; has {
				t.Errorf("%s has %q: layout A means no install script and nothing to resolve at install time", d, k)
			}
		}
		if r, _ := pkg["repository"].(map[string]any); r["url"] != "git+https://github.com/nevzatcirak/cirak.git" {
			t.Errorf("%s repository: %v (npm provenance needs it to match the repository)", d, pkg["repository"])
		}
	}
}

func TestNpmBuildRefusesAnythingThatIsNotTheSignedRelease(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(key string, m []member) []member
		after  func(t *testing.T, dir string)
	}{
		// a VALID archive with other contents than the one checksums.txt covers: only the sha256 check can refuse it
		{"a valid archive that differs from checksums.txt", nil, func(t *testing.T, dir string) {
			other := tarGz(t, []member{{name: "cirak", mode: 0o755, data: fakeBinary + "# swapped\n"}, {name: "LICENSE", mode: 0o644, data: "license\n"}})
			if err := os.WriteFile(filepath.Join(dir, "cirak_linux_arm64.tar.gz"), other, 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		{"a corrupted archive", nil, func(t *testing.T, dir string) {
			p := filepath.Join(dir, "cirak_linux_arm64.tar.gz")
			b, _ := os.ReadFile(p)
			b[len(b)/2] ^= 0xff
			_ = os.WriteFile(p, b, 0o644)
		}},
		{"a missing archive", nil, func(t *testing.T, dir string) {
			_ = os.Remove(filepath.Join(dir, "cirak_darwin_x64.tar.gz"))
			_ = os.Remove(filepath.Join(dir, "cirak_darwin_amd64.tar.gz"))
		}},
		{"an archive without the binary", func(key string, m []member) []member {
			if key == "linux-x64" {
				return []member{{name: "LICENSE", mode: 0o644, data: "x\n"}}
			}
			return m
		}, nil},
		{"a binary that is a symlink", func(key string, m []member) []member {
			if key == "darwin-arm64" {
				return []member{{name: "cirak", typeflag: tar.TypeSymlink, link: "/etc/passwd"}}
			}
			return m
		}, nil},
		{"a member outside the archive root", func(key string, m []member) []member {
			if key == "linux-arm64" {
				return append(m, member{name: "../escape", mode: 0o644, data: "x"})
			}
			return m
		}, nil},
		{"an absolute member", func(key string, m []member) []member {
			if key == "linux-arm64" {
				return append(m, member{name: "/tmp/escape", mode: 0o644, data: "x"})
			}
			return m
		}, nil},
		{"a link member beside the binary", func(key string, m []member) []member {
			if key == "linux-x64" {
				return append(m, member{name: "other", typeflag: tar.TypeSymlink, link: "cirak"})
			}
			return m
		}, nil},
		// a hardlink member (tar type 'h'): C's mutation C6 allows it, so only this case turns the refusal RED
		{"a hardlink member beside the binary", func(key string, m []member) []member {
			if key == "linux-x64" {
				return append(m, member{name: "other", typeflag: tar.TypeLink, link: "cirak"})
			}
			return m
		}, nil},
		{"a binary that is a hardlink", func(key string, m []member) []member {
			if key == "linux-arm64" {
				return []member{{name: "real", mode: 0o755, data: fakeBinary}, {name: "cirak", typeflag: tar.TypeLink, link: "real"}}
			}
			return m
		}, nil},
		{"two binaries", func(key string, m []member) []member {
			if key == "linux-x64" {
				return append(m, member{name: "cirak", mode: 0o755, data: "second"})
			}
			return m
		}, nil},
		{"a binary below a directory", func(key string, m []member) []member {
			if key == "linux-x64" {
				return []member{{name: "bin/cirak", mode: 0o755, data: fakeBinary}}
			}
			return m
		}, nil},
	}
	for _, c := range cases {
		assets := fixtureRelease(t, c.mutate)
		if c.after != nil {
			c.after(t, assets)
		}
		out, o, code, tmp := buildNPM(t, assets)
		if code == 0 {
			t.Errorf("%s was accepted:\n%s", c.name, o)
		}
		if _, err := os.Stat(out); err == nil {
			t.Errorf("%s: the out directory was left behind", c.name)
		}
		if left, _ := filepath.Glob(filepath.Join(tmp, "cirak-npm-*")); len(left) != 0 {
			t.Errorf("%s: a temporary directory was left behind: %v", c.name, left)
		}
	}
	// a duplicated checksum line, a version that is not a release, and an out directory that exists
	assets := fixtureRelease(t, nil)
	sums, _ := os.ReadFile(filepath.Join(assets, "checksums.txt"))
	first := strings.Split(string(sums), "\n")[0]
	if err := os.WriteFile(filepath.Join(assets, "checksums.txt"), append(sums, []byte(strings.Repeat("d", 64)+"  "+strings.Fields(first)[1]+"\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, o, code, _ := buildNPM(t, assets); code == 0 {
		t.Errorf("a duplicated checksum line was accepted:\n%s", o)
	}
	env, _ := npmEnv(t)
	good := fixtureRelease(t, nil)
	for _, v := range []string{"v0.1", "v0.1.0-rc1", "latest", ""} {
		if o, code := run(t, repoRoot(t), env, "node", "scripts/build-npm.js", v, good, filepath.Join(t.TempDir(), "o")); code == 0 {
			t.Errorf("version %q was accepted:\n%s", v, o)
		}
	}
	existing := t.TempDir()
	if o, code := run(t, repoRoot(t), env, "node", "scripts/build-npm.js", "v0.1.0", good, existing); code == 0 {
		t.Errorf("an existing out directory was accepted:\n%s", o)
	}
}

// installed packs the launcher and (when with is true) the package of this machine's platform, installs the tarballs
// into a temporary prefix offline and without scripts, and returns the prefix, the launcher and the binary paths.
func installed(t *testing.T, env []string, out string, with bool, extra ...string) (prefix, launcher, binary string) {
	t.Helper()
	key := currentKey()
	if key == "" {
		t.Skipf("%s/%s is not one of the four platforms: this test did not run (UNVERIFIED)", runtime.GOOS, runtime.GOARCH)
	}
	packs := t.TempDir()
	pack := func(dir string) string {
		o, code := run(t, filepath.Join(out, dir), env, "npm", "pack", "--pack-destination", packs, "--ignore-scripts", "--json")
		if code != 0 {
			t.Fatalf("npm pack %s: %s", dir, o)
		}
		var res []struct {
			Filename string `json:"filename"`
		}
		if err := json.Unmarshal([]byte(o[strings.Index(o, "["):]), &res); err != nil || len(res) != 1 {
			t.Fatalf("npm pack %s: %v\n%s", dir, err, o)
		}
		return filepath.Join(packs, res[0].Filename)
	}
	// ABSOLUTE paths: a relative `dir/file.tgz` would be read by npm as a GitHub shorthand and fetched over the network
	args := []string{"install", "--prefix", "", "--offline", "--ignore-scripts", "--no-audit", "--no-fund", "--no-package-lock"}
	args = append(args, extra...)
	prefix = t.TempDir()
	args[2] = prefix
	if with {
		args = append(args, pack("cirak-"+key))
	}
	args = append(args, pack("cirak"))
	if o, code := run(t, prefix, env, "npm", args...); code != 0 {
		t.Fatalf("npm install: %s", o)
	}
	base := filepath.Join(prefix, "node_modules", "@nevzatcirak")
	return prefix, filepath.Join(base, "cirak", "bin", "cirak.js"), filepath.Join(base, "cirak-"+key, "bin", "cirak")
}

func TestNpmPackedPackagesPackAndInstallWithTheExpectedFiles(t *testing.T) {
	needTools(t, "node", "npm", "tar")
	env, _ := npmEnv(t)
	out, o, code, _ := buildNPM(t, fixtureRelease(t, nil))
	if code != 0 {
		t.Fatal(o)
	}
	want := map[string][]string{
		"cirak":              {"bin/cirak.js", "binaries.json", "LICENSE", "README.md", "package.json"},
		"cirak-linux-x64":    {"bin/cirak", "LICENSE", "README.md", "package.json"},
		"cirak-linux-arm64":  {"bin/cirak", "LICENSE", "README.md", "package.json"},
		"cirak-darwin-x64":   {"bin/cirak", "LICENSE", "README.md", "package.json"},
		"cirak-darwin-arm64": {"bin/cirak", "LICENSE", "README.md", "package.json"},
	}
	for dir, files := range want {
		o, code := run(t, filepath.Join(out, dir), env, "npm", "pack", "--dry-run", "--json", "--ignore-scripts")
		if code != 0 {
			t.Fatalf("npm pack --dry-run %s: %s", dir, o)
		}
		var res []struct {
			Files []struct {
				Path string `json:"path"`
			} `json:"files"`
		}
		if err := json.Unmarshal([]byte(o[strings.Index(o, "["):]), &res); err != nil || len(res) != 1 {
			t.Fatalf("%s: %v\n%s", dir, err, o)
		}
		got := map[string]bool{}
		for _, f := range res[0].Files {
			got[f.Path] = true
		}
		if len(got) != len(files) {
			t.Errorf("%s packs %v, want exactly %v", dir, got, files)
		}
		for _, f := range files {
			if !got[f] {
				t.Errorf("%s does not pack %s", dir, f)
			}
		}
	}
	// the tarballs install into a temporary prefix, with the launcher on the PATH of that prefix
	prefix, _, binary := installed(t, env, out, true)
	if _, err := os.Stat(binary); err != nil {
		t.Errorf("the platform binary was not installed: %v", err)
	}
	if link, err := os.Readlink(filepath.Join(prefix, "node_modules", ".bin", "cirak")); err != nil || !strings.HasSuffix(link, "@nevzatcirak/cirak/bin/cirak.js") {
		t.Errorf("the cirak command does not point at the launcher: %q %v", link, err)
	}
}

// lockedBuffer is an io.Writer that a test can read while the process still writes to it.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func launch(t *testing.T, env []string, launcher string, args ...string) (string, int) {
	t.Helper()
	return run(t, filepath.Dir(launcher), env, "node", append([]string{launcher}, args...)...)
}

func TestLauncherForwardsArgumentsExitCodeAndSignals(t *testing.T) {
	needTools(t, "node", "npm", "tar", "sh")
	env, _ := npmEnv(t)
	out, o, code, _ := buildNPM(t, fixtureRelease(t, nil))
	if code != 0 {
		t.Fatal(o)
	}
	_, launcher, _ := installed(t, env, out, true)

	if o, code := launch(t, env, launcher, "a", "b c", "--d"); code != 0 || !strings.Contains(o, "ARGS:a b c --d") {
		t.Errorf("the arguments were not passed through unchanged (exit %d):\n%s", code, o)
	}
	if o, code := launch(t, env, launcher, "exit7"); code != 7 {
		t.Errorf("the exit code 7 was not passed through (exit %d):\n%s", code, o)
	}

	// SIGTERM to the launcher reaches the binary, and the binary's own exit code (3) is the launcher's
	cmd := exec.Command("node", launcher, "term")
	cmd.Env = env
	buf := &lockedBuffer{}
	cmd.Stdout, cmd.Stderr = buf, buf
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); !strings.Contains(buf.String(), "ready\n"); {
		if time.Now().After(deadline) {
			_ = cmd.Process.Kill()
			t.Fatalf("the binary was never ready:\n%s", buf.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if ee, isExit := err.(*exec.ExitError); !isExit || ee.ExitCode() != 3 {
			t.Errorf("the binary's exit code 3 was not the launcher's: %v\n%s", err, buf.String())
		}
	case <-time.After(10 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("the launcher did not end after SIGTERM")
	}
	if !strings.Contains(buf.String(), "got-term") {
		t.Errorf("SIGTERM was not forwarded to the binary:\n%s", buf.String())
	}

	// a binary killed by a signal ends the launcher with the same signal
	kill := exec.Command("node", launcher, "kill9")
	kill.Env = env
	err := kill.Run()
	if ee, ok := err.(*exec.ExitError); !ok || ee.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
		t.Errorf("a binary killed by SIGKILL must end the launcher by SIGKILL, got %v", err)
	}
}

func TestLauncherRefusesATamperedOrReplacedBinaryAndRunsNothing(t *testing.T) {
	needTools(t, "node", "npm", "tar", "sh")
	env, _ := npmEnv(t)
	out, o, code, _ := buildNPM(t, fixtureRelease(t, nil))
	if code != 0 {
		t.Fatal(o)
	}
	_, launcher, binary := installed(t, env, out, true)
	marker := filepath.Join(t.TempDir(), "ran")
	envM := append(append([]string{}, env...), "MARKER_FILE="+marker)

	if o, code := launch(t, envM, launcher, "marker"); code != 0 {
		t.Fatalf("the untouched binary did not run (exit %d):\n%s", code, o)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatal("the control run left no marker: the assertions below would prove nothing")
	}
	_ = os.Remove(marker)

	// the same script plus one byte: it would write the marker if it ran
	if err := os.Chmod(binary, 0o755); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(binary)
	if err := os.WriteFile(binary, append(b, '\n'), 0o755); err != nil {
		t.Fatal(err)
	}
	o, code = launch(t, envM, launcher, "marker")
	if code == 0 || !strings.Contains(o, "does not match the digest this package pins") {
		t.Errorf("a tampered binary was not refused (exit %d):\n%s", code, o)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("the tampered binary ran")
	}

	// a symlink in place of the binary is refused even when it points at identical bytes
	if err := os.WriteFile(binary+".real", b, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(binary)
	if err := os.Symlink(binary+".real", binary); err != nil {
		t.Fatal(err)
	}
	o, code = launch(t, envM, launcher, "marker")
	if code == 0 || !strings.Contains(o, "not a regular file") {
		t.Errorf("a symlinked binary was not refused (exit %d):\n%s", code, o)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("the symlinked binary ran")
	}
}

func TestLauncherWithoutThePlatformPackagePrintsTheInstallCommandAndDownloadsNothing(t *testing.T) {
	needTools(t, "node", "npm", "tar", "sh")
	env, _ := npmEnv(t)
	out, o, code, _ := buildNPM(t, fixtureRelease(t, nil))
	if code != 0 {
		t.Fatal(o)
	}
	_, launcher, _ := installed(t, env, out, false, "--omit=optional")
	o, code = launch(t, env, launcher, "version")
	want := "curl -fsSL https://github.com/nevzatcirak/cirak/releases/download/v0.1.0/install.sh | sh"
	if code == 0 || !strings.Contains(o, want) {
		t.Errorf("a missing platform package must print the install.sh command of this version and fail (exit %d):\n%s", code, o)
	}
	if strings.Contains(o, "ARGS:") {
		t.Error("something ran")
	}
}

func TestLauncherRefusesAnUnsupportedPlatform(t *testing.T) {
	needTools(t, "node", "npm", "tar")
	env, tmp := npmEnv(t)
	out, o, code, _ := buildNPM(t, fixtureRelease(t, nil))
	if code != 0 {
		t.Fatal(o)
	}
	_, launcher, _ := installed(t, env, out, true)
	pre := filepath.Join(tmp, "win32.js")
	if err := os.WriteFile(pre, []byte("Object.defineProperty(process, 'platform', { value: 'win32' });\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	o, code = run(t, filepath.Dir(launcher), env, "node", "-r", pre, launcher, "version")
	if code == 0 || !strings.Contains(o, "win32-") || !strings.Contains(o, "supported: linux-x64, linux-arm64, darwin-x64, darwin-arm64") {
		t.Errorf("an unsupported platform was not refused with the list of supported ones (exit %d):\n%s", code, o)
	}
}

func TestLauncherSourceMakesNoRequestAndRunsNoShell(t *testing.T) {
	src := read(t, "packaging/npm/main/bin/cirak.js")
	for _, forbidden := range []string{"node:http", "node:https", "node:net", "node:dns", "node:tls", "fetch(", "XMLHttpRequest", "eval(", "new Function", "exec(", "execSync", "execFile", "shell: true", "child_process').exec", "require('http", "require('https", "require('net"} {
		if strings.Contains(src, forbidden) {
			t.Errorf("the launcher contains %q: it only locates, verifies and spawns the binary", forbidden)
		}
	}
	for _, want := range []string{"stdio: 'inherit'", "process.kill(process.pid, signal)", "process.exit(code"} {
		if !strings.Contains(src, want) {
			t.Errorf("the launcher lacks %q", want)
		}
	}
}

// ---- the channels workflow ----------------------------------------------------------------------------------------

func runBlocks(src string) []string {
	lines := strings.Split(src, "\n")
	var out []string
	for i := 0; i < len(lines); i++ {
		t := strings.TrimSpace(lines[i])
		if !strings.HasPrefix(t, "run:") {
			continue
		}
		if t != "run: |" {
			out = append(out, strings.TrimPrefix(t, "run:"))
			continue
		}
		indent := len(lines[i]) - len(strings.TrimLeft(lines[i], " "))
		var b strings.Builder
		for i+1 < len(lines) {
			l := lines[i+1]
			if strings.TrimSpace(l) != "" && len(l)-len(strings.TrimLeft(l, " ")) <= indent {
				break
			}
			b.WriteString(l + "\n")
			i++
		}
		out = append(out, b.String())
	}
	return out
}

func channelsSrc(t *testing.T) string { return read(t, ".github/workflows/channels.yml") }

func TestChannelsWorkflowStartsOnlyWhenAReleaseIsPublished(t *testing.T) {
	src := channelsSrc(t)
	on := compact(topBlock(src, "on:"))
	if on != "release:\ntypes: [published]\n" {
		t.Errorf("channels.yml must be exactly `on: release: types: [published]`, got:\n%s", on)
	}
	for _, forbidden := range []string{"workflow_dispatch", "pull_request", "push:", "schedule", "workflow_run", "repository_dispatch", "workflow_call"} {
		if strings.Contains(on, forbidden) {
			t.Errorf("channels.yml triggers on %q", forbidden)
		}
	}
	if top := compact(topBlock(src, "permissions:")); top != "contents: read\n" {
		t.Errorf("the top-level permissions must be exactly `contents: read`, got %q", top)
	}
	gate := "if: ${{ !github.event.release.draft && !github.event.release.prerelease }}"
	for _, job := range []string{"tap", "npm"} {
		b := jobBlock(src, job)
		if !strings.Contains(b, gate) {
			t.Errorf("job %s lacks the gate %q (a draft or a pre-release publishes nothing)", job, gate)
		}
		if !regexp.MustCompile(`\^v\[0-9\]\+\\\.\[0-9\]\+\\\.\[0-9\]\+\$`).MatchString(b) {
			t.Errorf("job %s does not check that the tag is vMAJOR.MINOR.PATCH", job)
		}
	}
	if !strings.Contains(src, "concurrency:") {
		t.Error("channels.yml has no concurrency group: two publications of one tag could race")
	}
}

func TestChannelsWorkflowRunsTheSecretJobsOnlyInTheReleaseEnvironment(t *testing.T) {
	src := channelsSrc(t)
	tap, npm, smoke := jobBlock(src, "tap"), jobBlock(src, "npm"), jobBlock(src, "smoke")
	if tap == "" || npm == "" || smoke == "" {
		t.Fatal("channels.yml needs the jobs tap, smoke and npm")
	}
	envRe := regexp.MustCompile(`(?m)^\s+environment:\s*(.*)$`)
	if got := envRe.FindAllStringSubmatch(src, -1); len(got) != 2 || got[0][1] != "release" || got[1][1] != "release" {
		t.Errorf("exactly the tap and npm jobs run in `environment: release`, found %v", got)
	}
	for name, b := range map[string]string{"tap": tap, "npm": npm} {
		if !strings.Contains(b, "environment: release") {
			t.Errorf("job %s is not in the release environment", name)
		}
	}
	if strings.Contains(smoke, "environment:") || strings.Contains(smoke, "secrets.") || !strings.Contains(smoke, "needs: tap") {
		t.Errorf("the smoke job must have no environment, no secret, and run after the tap:\n%s", smoke)
	}
	// each channel secret appears once, in the one step that needs it (D37: the tap token only in the tap update step)
	secretRe := regexp.MustCompile(`secrets\.([A-Za-z0-9_]+)`)
	count := map[string]int{}
	for _, m := range secretRe.FindAllStringSubmatch(src, -1) {
		count[m[1]]++
	}
	if len(count) != 2 || count["HOMEBREW_TAP_TOKEN"] != 1 || count["NPM_TOKEN"] != 1 {
		t.Errorf("channels.yml must reference exactly HOMEBREW_TAP_TOKEN once (the tap update step) and NPM_TOKEN once, got %v", count)
	}
	if strings.Count(tap, "secrets.HOMEBREW_TAP_TOKEN") != 1 || strings.Contains(npm, "HOMEBREW_TAP_TOKEN") {
		t.Error("HOMEBREW_TAP_TOKEN belongs to the update step of the tap job, and nowhere else")
	}
	if !strings.Contains(npm, "NODE_AUTH_TOKEN: ${{ secrets.NPM_TOKEN }}") || strings.Contains(tap, "NPM_TOKEN") {
		t.Error("NPM_TOKEN belongs to the publish step of the npm job, as NODE_AUTH_TOKEN, and nowhere else")
	}
	// the publish step is the only step of its job that holds the token: no other `env:` line carries it
	if strings.Count(src, "NODE_AUTH_TOKEN") != 1 {
		t.Error("NODE_AUTH_TOKEN must be set in exactly one place")
	}
	if strings.Count(src, "id-token: write") != 1 || !strings.Contains(npm, "id-token: write") {
		t.Error("id-token: write (npm provenance) belongs to the npm job alone")
	}
	for _, m := range regexp.MustCompile(`(?m)^\s+([a-z-]+): write`).FindAllStringSubmatch(src, -1) {
		if m[1] != "id-token" {
			t.Errorf("channels.yml requests the write permission %s", m[1])
		}
	}
	for _, m := range regexp.MustCompile(`github\.token`).FindAllStringIndex(src, -1) {
		start := strings.LastIndex(src[:m[0]], "\n") + 1
		end := m[1] + strings.Index(src[m[1]:]+"\n", "\n")
		line := src[start:end]
		if !strings.Contains(line, "GH_TOKEN: ${{ github.token }}") {
			t.Errorf("the built-in token is used outside the GH_TOKEN of a download: %s", strings.TrimSpace(line))
		}
	}
}

func TestChannelsWorkflowVerifiesTheSignatureBeforeItRendersBuildsOrPublishes(t *testing.T) {
	src := channelsSrc(t)
	steps := map[string][]string{"tap": {"render-formula.sh", "tap-update.sh"}, "npm": {"build-npm.js", "npm publish"}}
	for job, later := range steps {
		b := jobBlock(src, job)
		verify := strings.Index(b, "cosign verify-blob")
		if verify < 0 {
			t.Fatalf("job %s never verifies the signature of checksums.txt", job)
		}
		for _, l := range later {
			if i := strings.Index(b, l); i < 0 || i < verify {
				t.Errorf("job %s: %q must come after cosign verify-blob", job, l)
			}
		}
		for _, want := range []string{"--certificate-identity \"https://github.com/${GITHUB_REPOSITORY}/.github/workflows/release.yml@refs/tags/${TAG}\"", "--certificate-oidc-issuer https://token.actions.githubusercontent.com", "--bundle assets/checksums.txt.sigstore.json"} {
			if !strings.Contains(b, want) {
				t.Errorf("job %s: the verification lacks %q", job, want)
			}
		}
	}
	// the npm job packs every package before it publishes any
	npm := jobBlock(src, "npm")
	if a, b := strings.Index(npm, "npm pack --dry-run"), strings.Index(npm, "npm publish"); a < 0 || b < a {
		t.Error("npm: every package must pass `npm pack --dry-run` before the first publish")
	}
}

// stepBlock returns the text of the step of a job block that starts with `- name: <name>` (up to the next step).
func stepBlock(job, name string) string {
	start := strings.Index(job, "- name: "+name)
	if start < 0 {
		return ""
	}
	rest := job[start+1:]
	if end := strings.Index(rest, "\n      - name: "); end >= 0 {
		return job[start : start+1+end]
	}
	return job[start:]
}

// The irreversible channel (npm) must not run unless the reversible one (the tap) succeeded and installs: a release
// whose tap prerequisites are missing must never be half-published (#627 P2-2).
func TestChannelsNpmPublishesOnlyAfterTheTapAndTheSmokeSucceeded(t *testing.T) {
	src := channelsSrc(t)
	npm := jobBlock(src, "npm")
	needs := regexp.MustCompile(`(?m)^    needs:\s*(.*)$`).FindStringSubmatch(npm)
	if needs == nil || needs[1] != "[tap, smoke]" {
		t.Errorf("the npm job must have exactly `needs: [tap, smoke]` (npm is irreversible), got %v", needs)
	}
	// the dependency must not be neutralised: no status function in an `if` that would let npm run after a failure
	for _, job := range []string{"npm", "smoke"} {
		for _, m := range regexp.MustCompile(`(?m)^    if:.*$`).FindAllString(jobBlock(src, job), -1) {
			for _, fn := range []string{"always()", "failure()", "cancelled()"} {
				if strings.Contains(m, fn) {
					t.Errorf("job %s: %q would run it after a failed dependency", job, strings.TrimSpace(m))
				}
			}
		}
	}
	if strings.Contains(jobBlock(src, "smoke"), "continue-on-error") || strings.Contains(jobBlock(src, "tap"), "continue-on-error") {
		t.Error("tap and smoke must not continue on error: a failure there has to stop npm")
	}
}

// D37, tap contract: the tap is public, so nothing is checked out from it; the token is held by exactly one step,
// the update, which runs the API script; there is no git push, no git config and no clone URL with a credential.
func TestChannelsTapTokenIsHeldByTheUpdateStepOnly(t *testing.T) {
	tap := jobBlock(channelsSrc(t), "tap")
	update := stepBlock(tap, "Update Formula/cirak.rb in the tap")
	if update == "" {
		t.Fatal("the tap job has no step `Update Formula/cirak.rb in the tap`")
	}
	if !strings.Contains(update, "GH_TOKEN: ${{ secrets.HOMEBREW_TAP_TOKEN }}") || !strings.Contains(update, "sh scripts/tap-update.sh cirak.rb") {
		t.Errorf("the update step must run scripts/tap-update.sh with GH_TOKEN from the secret:\n%s", update)
	}
	if i, j := strings.Index(update, "env:"), strings.Index(update, "run:"); i < 0 || j < i {
		t.Error("the token env must belong to the update step, before its run block")
	}
	if n := strings.Count(tap, "secrets."); n != 1 {
		t.Errorf("the tap job references a secret %d times, want exactly once (the update step)", n)
	}
	if strings.Contains(tap, "repository: nevzatcirak/homebrew-tap") || strings.Contains(tap, "path: tap") || strings.Contains(tap, "Check out the tap") {
		t.Error("the tap job must not check out the tap (it is public; the update goes through the Contents API)")
	}
	for _, forbidden := range []string{"git push", "git config", "git commit", "extraheader", "x-access-token", "persist-credentials: true"} {
		if strings.Contains(tap, forbidden) {
			t.Errorf("the tap job contains %q: the token must only be the GH_TOKEN of the API script", forbidden)
		}
	}
	for i, b := range runBlocks(update) {
		if strings.Contains(b, "${{") {
			t.Errorf("update run block %d interpolates an expression: %s", i, b)
		}
		for _, line := range strings.Split(b, "\n") {
			if strings.Contains(line, "echo") && strings.Contains(line, "GH_TOKEN") {
				t.Errorf("the update step echoes the token: %s", line)
			}
		}
	}
	// the update is the last step: the gate, the signature check and the render come first
	steps := regexp.MustCompile(`(?m)^      - name: (.*)$`).FindAllStringSubmatch(tap, -1)
	if len(steps) == 0 || steps[len(steps)-1][1] != "Update Formula/cirak.rb in the tap" {
		t.Errorf("the update must be the last step of the tap job, steps: %v", steps)
	}
}

// D37: one project-wide serialization group for the tap job (not per tag), never cancelling a queued update.
func TestChannelsTapJobSerializesGloballyAcrossTags(t *testing.T) {
	tap := jobBlock(channelsSrc(t), "tap")
	m := regexp.MustCompile(`(?m)^    concurrency:\n      group: (.*)\n      cancel-in-progress: (.*)$`).FindStringSubmatch(tap)
	if m == nil {
		t.Fatalf("the tap job needs a job-level concurrency block:\n%s", tap)
	}
	if m[1] != "channels-tap" || strings.Contains(m[1], "${{") {
		t.Errorf("the tap concurrency group must be the constant `channels-tap`, got %q", m[1])
	}
	if m[2] != "false" {
		t.Errorf("a queued tap update must not be cancelled, cancel-in-progress is %q", m[2])
	}
	if strings.Contains(jobBlock(channelsSrc(t), "npm"), "channels-tap") {
		t.Error("the npm job must not share the tap group")
	}
}

// D37: the rebuild gate of this exact tag and commit is verified before the tap is touched, with a read-only token.
func TestChannelsTapVerifiesTheRebuildGateBeforeItTouchesTheTap(t *testing.T) {
	tap := jobBlock(channelsSrc(t), "tap")
	gate := stepBlock(tap, "Verify the rebuild gate of this tag and commit")
	if gate == "" || !strings.Contains(gate, `sh scripts/release-gate.sh "$TAG" "$(git rev-parse HEAD)"`) {
		t.Fatalf("the tap job lacks the rebuild gate step:\n%s", gate)
	}
	if strings.Contains(gate, "secrets.") || strings.Contains(gate, "||") {
		t.Errorf("the gate step must not use a secret nor tolerate a failure:\n%s", gate)
	}
	i, j := strings.Index(tap, "release-gate.sh"), strings.Index(tap, "tap-update.sh")
	if i < 0 || j < 0 || i > j {
		t.Error("the rebuild gate must come before the tap update")
	}
	perms := regexp.MustCompile(`(?m)^    permissions:\n((?:      .*\n)+)`).FindStringSubmatch(tap)
	if perms == nil {
		t.Fatal("the tap job has no permissions block")
	}
	lines := strings.Split(strings.TrimSpace(perms[1]), "\n")
	got := map[string]bool{}
	for _, l := range lines {
		got[strings.TrimSpace(l)] = true
	}
	if len(lines) != 2 || !got["contents: read"] || !got["actions: read"] {
		t.Errorf("the tap job needs exactly `contents: read` and `actions: read`, got %q", lines)
	}
	// the gate script names the two jobs of release.yml: a rename of either must break this test
	rel := read(t, ".github/workflows/release.yml")
	script := read(t, "scripts/release-gate.sh")
	for _, job := range []string{"build", "reproduce"} {
		name := regexp.MustCompile(`(?m)^    name: (.*)$`).FindStringSubmatch(jobBlock(rel, job))
		if name == nil || !strings.Contains(script, `"`+name[1]+`"`) {
			t.Errorf("release-gate.sh does not name the %s job of release.yml (%v)", job, name)
		}
	}
}

func TestChannelsWorkflowPublishesWithProvenanceAndTheLauncherLast(t *testing.T) {
	src := channelsSrc(t)
	if n := strings.Count(src, "npm publish"); n != 1 {
		t.Fatalf("`npm publish` appears %d times, want exactly once (in the loop)", n)
	}
	if !strings.Contains(src, "npm publish --provenance --access public --ignore-scripts") {
		t.Error("npm publish must carry --provenance --access public --ignore-scripts (no lifecycle script runs in the publishing job)")
	}
	loop := regexp.MustCompile(`(?m)^\s+for pkg in (.*); do$`).FindAllStringSubmatch(jobBlock(src, "npm"), -1)
	last := loop[len(loop)-1][1]
	if last != "cirak-linux-x64 cirak-linux-arm64 cirak-darwin-x64 cirak-darwin-arm64 cirak" {
		t.Errorf("the publish order must be the four platform packages and then the launcher last, got %q", last)
	}
	if strings.Contains(src, "--tag ") || strings.Contains(src, "--force") || strings.Contains(src, "--no-provenance") {
		t.Error("npm publish must not use --tag, --force or --no-provenance")
	}
}

func TestChannelsWorkflowHasNoInjectionNoUnpinnedWorkAndNoOtherPublication(t *testing.T) {
	src := channelsSrc(t)
	for i, b := range runBlocks(src) {
		if strings.Contains(b, "${{") {
			t.Errorf("run block %d interpolates an expression into the shell (use env): %s", i, strings.TrimSpace(b))
		}
	}
	for _, m := range regexp.MustCompile(`gh release (\w+)`).FindAllStringSubmatch(src, -1) {
		if m[1] != "download" {
			t.Errorf("channels.yml runs `gh release %s`: it may only download", m[1])
		}
	}
	if n := strings.Count(src, "git push"); n != 0 {
		t.Errorf("channels.yml must not run git push (the tap is updated through scripts/tap-update.sh), found %d", n)
	}
	for _, forbidden := range []string{"git tag", "push --force", "push -f", "--force-with-lease", "npm login", "npm token", "npm install", "npm ci", "actions/cache", "curl ", "wget ", "pull_request_target", "gh api", "gh pr", "npm dist-tag", "npm unpublish", "npm deprecate"} {
		if strings.Contains(src, forbidden) {
			t.Errorf("channels.yml contains %q", forbidden)
		}
	}
}

func TestChannelsRunbookAndReadmeNameTheChannelsAndTheNewRepository(t *testing.T) {
	readme := read(t, "README.md")
	// README-USER (task #2354): the README is for the people who use Cirak; it keeps what protects them (the repository's name, the channels) and no longer has to name
	// the inner runbook of the channels.
	for _, want := range []string{"brew install nevzatcirak/tap/cirak", "@nevzatcirak/cirak", "https://github.com/nevzatcirak/cirak.git"} {
		if !strings.Contains(readme, want) {
			t.Errorf("README.md lacks %q", want)
		}
	}
	for _, f := range []string{"README.md", "docs/QUICKSTART.md", "docs/REPOSITORY_RULES.md", "docs/deploy/H5_RUNBOOK.md", "docs/deploy/CHANNELS_RUNBOOK.md"} {
		if strings.Contains(read(t, f), "nevzatcirak/"+"harness-bridge") {
			t.Errorf("%s still names the old repository", f)
		}
	}
	rb := read(t, "docs/deploy/CHANNELS_RUNBOOK.md")
	for _, want := range []string{"UNVERIFIED", "no manual trigger", "npm pack --dry-run", "scope"} {
		if !strings.Contains(rb, want) {
			t.Errorf("the runbook lacks %q", want)
		}
	}
}

// The first-release checklist names every prerequisite the workflow needs and keeps the required reviewer as the human
// gate (#624 P3-1/P3-4, #627 P2-1/P2-2). The maintainer configures them; the runbook must say they are verified first.
func TestChannelsRunbookHasTheFirstReleaseChecklistAndKeepsTheHumanGate(t *testing.T) {
	rb := read(t, "docs/deploy/CHANNELS_RUNBOOK.md")
	i := strings.Index(rb, "## First-release checklist")
	if i < 0 {
		t.Fatal("the runbook has no `## First-release checklist` section")
	}
	end := strings.Index(rb[i+3:], "\n## ")
	section := rb[i:]
	if end >= 0 {
		section = rb[i : i+3+end]
	}
	for _, want := range []string{
		"nevzatcirak/homebrew-tap",
		"public",
		"environment `release`",
		"required reviewer",
		"`v*`",
		"deployment",
		"`HOMEBREW_TAP_TOKEN`",
		"`NPM_TOKEN`",
		"ruleset",
		"before the first release",
		"maintainer",
	} {
		if !strings.Contains(section, want) {
			t.Errorf("the first-release checklist lacks %q", want)
		}
	}
	// the human gate is not weakened anywhere in the runbook or the ADR
	for _, f := range []string{"docs/deploy/CHANNELS_RUNBOOK.md", "docs/adr/ADR-026-cirak-name-and-distribution.md"} {
		if !strings.Contains(read(t, f), "required reviewer") {
			t.Errorf("%s no longer states the required reviewer", f)
		}
	}
	// the runbook states the order, that the tap is public before smoke, and what smoke covers
	for _, want := range []string{"`needs: [tap, smoke]`", "ubuntu-24.04", "macos-14", "public before"} {
		if !strings.Contains(rb, want) {
			t.Errorf("the runbook lacks %q", want)
		}
	}
	// the launcher claim is stated as it is: a symlinked leaf is refused, a hardlink is not
	for _, want := range []string{"hardlink", "symlink"} {
		if !strings.Contains(rb, want) {
			t.Errorf("the runbook lacks the launcher's %s statement", want)
		}
	}
}

func TestLauncherSourceStatesWhatItRefusesAndWhatItDoesNot(t *testing.T) {
	src := read(t, "packaging/npm/main/bin/cirak.js")
	for _, want := range []string{"hardlink", "symlink", "same-user"} {
		if !strings.Contains(src, want) {
			t.Errorf("the launcher source lacks the statement about %q", want)
		}
	}
}
