package releasecheck

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// rc.8 follow-up to #1102: the pinned attach extension (extension/cirak-attach, built by build.mjs to a pinned .vsix) ships with the release as an asset that
// the existing checksums.txt and its cosign bundle cover, so an operator needs no Node build chain on the host (`cirak console install-extension
// --from-release <tag>`). The pipeline change is configuration only: nothing here runs, triggers or publishes a release.

type pin struct {
	vsix, sha string
	node      string
}

func readPin(t *testing.T) pin {
	t.Helper()
	src := read(t, "extension/cirak-attach/PINNED.json")
	vsix := regexp.MustCompile(`"vsix":\s*"([^"]+)"`).FindStringSubmatch(src)
	sha := regexp.MustCompile(`"sha256":\s*"([0-9a-f]{64})"`).FindStringSubmatch(src)
	node := regexp.MustCompile(`"nodeMajor":\s*(\d+)`).FindStringSubmatch(src)
	if vsix == nil || sha == nil || node == nil {
		t.Fatalf("PINNED.json is not in the expected shape:\n%s", src)
	}
	return pin{vsix[1], sha[1], node[1]}
}

func TestGoReleaserBuildsTheAttachPackageAndCoversItWithTheChecksums(t *testing.T) {
	p := readPin(t)
	src := read(t, ".goreleaser.yaml")
	glob := "- glob: ./extension/cirak-attach/dist/" + p.vsix
	if strings.Count(src, glob) != 2 {
		t.Errorf("the package must be both a release extra file and a checksum extra file (two `%s` entries), found %d", glob, strings.Count(src, glob))
	}
	before := topLevel(src, "before:")
	for _, want := range []string{"hooks:", "node extension/cirak-attach/build.mjs", "node extension/cirak-attach/build.mjs --check"} {
		if !strings.Contains(before, want) {
			t.Errorf("the before hooks lack %q:\n%s", want, before)
		}
	}
	// the build runs before the check, so the check compares what this run built with the pinned hash
	if i, j := strings.Index(before, "build.mjs\n"), strings.Index(before, "build.mjs --check"); i < 0 || j < 0 || i > j {
		t.Errorf("the hooks must build and then check:\n%s", before)
	}
	// the checksum block carries the package next to install.sh, and the release block uploads it
	if c := topLevel(src, "checksum:"); !strings.Contains(c, glob) || !strings.Contains(c, "- glob: ./install.sh") {
		t.Errorf("checksum.extra_files must list the package and install.sh:\n%s", c)
	}
	if r := topLevel(src, "release:"); !strings.Contains(r, glob) || !strings.Contains(r, "draft: true") {
		t.Errorf("release.extra_files must upload the package and the release must stay a draft:\n%s", r)
	}
	// the notes tell the operator how to verify and install it
	for _, want := range []string{"cirak console install-extension --from-release {{ .Tag }}", p.vsix, "checksums.txt", "pinned"} {
		if !strings.Contains(topLevel(src, "release:"), want) {
			t.Errorf("the release notes lack %q", want)
		}
	}
}

// topLevel returns a top-level YAML block (from its key to the next top-level key).
func topLevel(src, key string) string {
	var out []string
	in := false
	for _, l := range strings.Split(src, "\n") {
		if l != "" && l[0] != ' ' && l[0] != '#' && l[0] != '-' {
			if in {
				break
			}
			if strings.HasPrefix(l, key) {
				in = true
			}
		}
		if in {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

func TestBothBuildingWorkflowsSetUpTheNodeOfThePinBeforeGoReleaser(t *testing.T) {
	p := readPin(t)
	for _, name := range []string{"release.yml", "snapshot.yml"} {
		src := read(t, ".github/workflows/"+name)
		node := strings.Index(src, "actions/setup-node@")
		gor := strings.Index(src, "goreleaser/goreleaser-action@")
		if node < 0 || gor < 0 || node > gor {
			t.Errorf("%s must set up Node before the first GoReleaser step (the before hooks run node)", name)
		}
		if !strings.Contains(src, "node-version: '"+p.node+"'") {
			t.Errorf("%s must use the Node major of PINNED.json (%s): the hash of the .vsix is checked against it", name, p.node)
		}
		if !strings.Contains(src, `process.versions.node.split('.')[0]`) || !strings.Contains(src, `= `+p.node) {
			t.Errorf("%s must verify the Node major after the setup", name)
		}
	}
}

func TestTheReleaseGatesTheAttachPackageOnTheBuildAndOnTheIndependentRebuild(t *testing.T) {
	src := read(t, ".github/workflows/release.yml")
	build, reproduce := jobBlock(src, "build"), jobBlock(src, "reproduce")
	if !strings.Contains(build, "scripts/release/check-vsix.sh dist extension/cirak-attach/dist") {
		t.Error("the build job must run check-vsix.sh on the package GoReleaser listed")
	}
	if !strings.Contains(build, "extension/cirak-attach/dist/cirak-attach-*.vsix") {
		t.Error("the build provenance must cover the package")
	}
	for _, want := range []string{"actions/setup-node@", "node extension/cirak-attach/build.mjs", "scripts/release/check-vsix.sh dist extension/cirak-attach/dist"} {
		if !strings.Contains(reproduce, want) {
			t.Errorf("the independent rebuild lacks %q", want)
		}
	}
	if strings.Contains(reproduce, "goreleaser") {
		t.Error("the independent rebuild must not use GoReleaser")
	}
	// the package is checked after the draft exists and before anything is published: the maintainer publishes by hand
	if i, j := strings.LastIndex(build, "goreleaser-action"), strings.Index(build, "check-vsix.sh"); i < 0 || j < i {
		t.Error("check-vsix.sh must run after the GoReleaser release step")
	}
}

// ---- scripts/release/check-vsix.sh -----------------------------------------------------------------------------------------------------------

func vsixRig(t *testing.T, content string) (dist, built, pinFile, vsixName, sum string) {
	t.Helper()
	dir := t.TempDir()
	dist = filepath.Join(dir, "dist")
	built = filepath.Join(dir, "built")
	for _, d := range []string{dist, built} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	vsixName = "cirak-attach-0.1.0.vsix"
	h := sha256.Sum256([]byte(content))
	sum = hex.EncodeToString(h[:])
	pinFile = filepath.Join(dir, "PINNED.json")
	write(t, pinFile, `{"vsix": "`+vsixName+`", "sha256": "`+sum+`", "nodeMajor": 24}`+"\n")
	write(t, filepath.Join(built, vsixName), content)
	write(t, filepath.Join(dist, "checksums.txt"), strings.Repeat("a", 64)+"  cirak_linux_amd64.tar.gz\n"+sum+"  "+vsixName+"\n"+strings.Repeat("b", 64)+"  install.sh\n")
	return
}

func write(t *testing.T, p, body string) {
	t.Helper()
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func checkVsix(t *testing.T, pinFile string, args ...string) (string, int) {
	t.Helper()
	return run(t, repoRoot(t), []string{"PATH=" + os.Getenv("PATH"), "CIRAK_VSIX_PIN=" + pinFile}, "sh", append([]string{script(t, "check-vsix.sh")}, args...)...)
}

func TestCheckVsixAcceptsTheListedPinnedPackage(t *testing.T) {
	dist, built, pinFile, name, sum := vsixRig(t, "the pinned package")
	out, code := checkVsix(t, pinFile, dist, built)
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	mustContain(t, out, name, sum)
	if out, code := checkVsix(t, pinFile, dist); code != 0 {
		t.Fatalf("without a rebuilt file: exit %d:\n%s", code, out)
	}
}

func TestCheckVsixRefusesEveryDeviation(t *testing.T) {
	other := strings.Repeat("c", 64)
	cases := []struct {
		name  string
		tweak func(dist, built, pinFile, vsix, sum string)
		args  func(dist, built string) []string
		want  string
	}{
		{"no checksums.txt", func(dist, _, _, _, _ string) { _ = os.Remove(filepath.Join(dist, "checksums.txt")) }, nil, "checksums.txt"},
		{"the package is not listed", func(dist, _, _, _, _ string) {
			write(t, filepath.Join(dist, "checksums.txt"), strings.Repeat("a", 64)+"  cirak_linux_amd64.tar.gz\n")
		}, nil, "does not list"},
		{"the listed hash is not the pinned one", func(dist, _, _, v, _ string) { write(t, filepath.Join(dist, "checksums.txt"), other+"  "+v+"\n") }, nil, "not the pinned"},
		{"the package is listed twice", func(dist, _, _, v, s string) {
			write(t, filepath.Join(dist, "checksums.txt"), s+"  "+v+"\n"+s+"  "+v+"\n")
		}, nil, "more than once"},
		{"another attach package is listed", func(dist, _, _, v, s string) {
			write(t, filepath.Join(dist, "checksums.txt"), s+"  "+v+"\n"+s+"  cirak-attach-9.9.9.vsix\n")
		}, nil, "another cirak-attach"},
		{"a malformed listed hash", func(dist, _, _, v, _ string) { write(t, filepath.Join(dist, "checksums.txt"), "abc  "+v+"\n") }, nil, "does not list"},
		{"the rebuilt package differs", func(_, built, _, v, _ string) { write(t, filepath.Join(built, v), "a different build") }, nil, "rebuilt"},
		{"the rebuilt package is missing", func(_, built, _, v, _ string) { _ = os.Remove(filepath.Join(built, v)) }, nil, "rebuilt"},
		{"the pin file is missing", func(_, _, pinFile, _, _ string) { _ = os.Remove(pinFile) }, nil, "PINNED"},
		{"the pin has no hash", func(_, _, pinFile, v, _ string) { write(t, pinFile, `{"vsix": "`+v+`"}`) }, nil, "PINNED"},
		{"the pinned name is a path", func(_, _, pinFile, _, s string) { write(t, pinFile, `{"vsix": "../x.vsix", "sha256": "`+s+`"}`) }, nil, "PINNED"},
		{"no arguments", nil, func(_, _ string) []string { return nil }, "usage"},
		{"three arguments", nil, func(d, b string) []string { return []string{d, b, "x"} }, "usage"},
	}
	for _, tc := range cases {
		dist, built, pinFile, name, sum := vsixRig(t, "the pinned package")
		if tc.tweak != nil {
			tc.tweak(dist, built, pinFile, name, sum)
		}
		args := []string{dist, built}
		if tc.args != nil {
			args = tc.args(dist, built)
		}
		out, code := checkVsix(t, pinFile, args...)
		if code == 0 || !strings.Contains(out, tc.want) {
			t.Errorf("%s: exit %d, want a refusal naming %q:\n%s", tc.name, code, tc.want, out)
		}
	}
}

func TestTheScriptReadsTheRealPinByDefault(t *testing.T) {
	p := readPin(t)
	dist := t.TempDir()
	write(t, filepath.Join(dist, "checksums.txt"), p.sha+"  "+p.vsix+"\n")
	out, code := run(t, repoRoot(t), []string{"PATH=" + os.Getenv("PATH")}, "sh", script(t, "check-vsix.sh"), dist)
	if code != 0 {
		t.Fatalf("the real pin: exit %d:\n%s", code, out)
	}
}

// A step name that is a plain YAML scalar must not contain ": " (the parser reads it as a mapping key and the whole workflow stops loading). Go tests do not
// parse YAML, so this is the textual guard for the one mistake that shipped in a first draft of these steps.
func TestNoWorkflowStepNameHasAColonInsideAPlainScalar(t *testing.T) {
	bad := regexp.MustCompile(`(?m)^\s*-\s+name:\s+[^'"\n#]*:\s`)
	for _, f := range workflowFiles(t) {
		b, _ := os.ReadFile(f)
		if m := bad.FindString(string(b)); m != "" {
			t.Errorf("%s: %q is not valid YAML as written (quote it or drop the colon)", filepath.Base(f), strings.TrimSpace(m))
		}
	}
}

func TestTheAttachReleaseIsDocumentedAndTheLiveClaimIsMarkedUnverified(t *testing.T) {
	doc := read(t, "docs/internal/CONSOLE.md")
	for _, want := range []string{"--from-release", "verifies the signature over `checksums.txt` first", "There is no flag that\nskips the signature", "(UNVERIFIED)", "cirak-attach-0.1.0.vsix"} {
		if !strings.Contains(doc, want) {
			t.Errorf("CONSOLE.md lacks %q", want)
		}
	}
	c := read(t, "docs/CONTRACTS.md")
	for _, want := range []string{"install-extension --from-release TAG", "verified over exactly those `checksums.txt` bytes", "There is no insecure mode", "scripts/release/check-vsix.sh", "The live behaviour of a real release is UNVERIFIED"} {
		if !strings.Contains(c, want) {
			t.Errorf("CONTRACTS lacks %q", want)
		}
	}
}
