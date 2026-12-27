package workspace

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

// Task #1891 (ADR-038 A11): the polyglot image. It cannot be built here (no daemon), so these tests pin what can be checked without one: the manifest of pinned downloads, the
// Containerfile that uses it, and, by running it against archives made in the test, the installer script that verifies every download before it unpacks anything.

const (
	polyDir        = "../../deploy/cirak-worker/"
	polyManifest   = polyDir + "toolchains.tsv"
	polyContainer  = polyDir + "Containerfile.polyglot"
	polyInstaller  = polyDir + "install-toolchains.sh"
	polyUserLine   = "USER 10001:10001"
	polyDefaultsRe = `ARG TOOLCHAINS="([^"]+)"`
)

type polyRow struct{ name, version, arch, algo, hash, strip, dest, url string }

func polyRows(t *testing.T) []polyRow {
	t.Helper()
	b, err := os.ReadFile(polyManifest)
	if err != nil {
		t.Fatal(err)
	}
	var rows []polyRow
	for _, l := range strings.Split(string(b), "\n") {
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		c := strings.Split(l, "\t")
		if len(c) != 8 {
			t.Fatalf("a manifest row has %d columns, want 8: %.80s", len(c), l)
		}
		rows = append(rows, polyRow{c[0], c[1], c[2], c[3], c[4], c[5], c[6], c[7]})
	}
	return rows
}

func TestThePolyglotManifestPinsEveryDownloadByAVendorHash(t *testing.T) {
	rows := polyRows(t)
	hosts := map[string]bool{"go.dev": true, "github.com": true, "nodejs.org": true, "archive.apache.org": true}
	hex := map[string]*regexp.Regexp{"sha256": regexp.MustCompile(`^[0-9a-f]{64}$`), "sha512": regexp.MustCompile(`^[0-9a-f]{128}$`)}
	dest := regexp.MustCompile(`^[a-z0-9][a-z0-9._/-]*$`)
	seen := map[string]bool{}
	arches := map[string]map[string]bool{}
	for _, r := range rows {
		u := strings.TrimPrefix(r.url, "https://")
		if u == r.url || !hosts[strings.SplitN(u, "/", 2)[0]] {
			t.Errorf("%s %s: the url is not https on a vendor host of the list: %s", r.name, r.version, r.url)
		}
		if re := hex[r.algo]; re == nil || !re.MatchString(r.hash) {
			t.Errorf("%s %s: hash %q is not a lower-case %s", r.name, r.version, r.hash, r.algo)
		}
		if !dest.MatchString(r.dest) || strings.Contains(r.dest, "..") || strings.HasSuffix(r.dest, "/") || (r.strip != "0" && r.strip != "1" && r.strip != "2") {
			t.Errorf("%s %s: dest %q or strip %q", r.name, r.version, r.dest, r.strip)
		}
		if !strings.HasSuffix(r.url, ".tar.gz") && !strings.HasSuffix(r.url, ".tar.xz") {
			t.Errorf("%s %s: not an archive the installer unpacks: %s", r.name, r.version, r.url)
		}
		if k := r.dest + "/" + r.arch; seen[k] {
			t.Errorf("two rows for %s", k)
		} else {
			seen[k] = true
		}
		if arches[r.dest] == nil {
			arches[r.dest] = map[string]bool{}
		}
		arches[r.dest][r.arch] = true
		// a destination names its major: temurin/21 is a 21.x, node/24 a 24.x
		if parts := strings.Split(r.dest, "/"); len(parts) == 2 && (r.name == "temurin" || r.name == "node") && !strings.HasPrefix(r.version, parts[1]+".") {
			t.Errorf("%s: dest %s but version %s", r.name, r.dest, r.version)
		}
	}
	for d, a := range arches {
		if !(a["any"] || a["arm64"] && a["amd64"]) {
			t.Errorf("%s is not pinned for both architectures: %v", d, a)
		}
	}
	for _, d := range []string{"go", "temurin/21", "temurin/25", "node/22", "node/24", "maven/3.9.16"} {
		if arches[d] == nil {
			t.Errorf("the default toolchain %s is not in the manifest", d)
		}
	}
}

func TestThePolyglotContainerfileIsPinnedVerifiedAndNotRoot(t *testing.T) {
	b, err := os.ReadFile(polyContainer)
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	if strings.Count(s, `@sha256:[0-9a-f]{64}$`) != 2 {
		t.Error("each stage must refuse a BASE that is not pinned by digest")
	}
	i := strings.LastIndex(s, "\nFROM ")
	final := s[i:]
	for _, w := range []string{polyUserLine, "COPY --from=tools /opt/toolchains /opt/toolchains", "python3 python3-venv python3-pip", "GOTOOLCHAIN=local", "JAVA_HOME=/opt/toolchains/temurin/21"} {
		if !strings.Contains(final, w) {
			t.Errorf("the final stage lacks %q", w)
		}
	}
	// the final stage downloads nothing while it is built; curl is in it only as the usual small tool of an agent (LIVE-5: a package of the second install line, never a command of the
	// build), wget is not, and no pipe into a shell anywhere
	for _, c := range regexp.MustCompile(`(?m)^[^#\n]*(&&|RUN)\s+curl\b`).FindAllString(final, -1) {
		t.Errorf("the final stage runs curl in its build: %q", c)
	}
	for _, bad := range []string{"wget", "| sh", "| bash", "sudo", "npm install", "docker"} {
		if strings.Contains(strings.ReplaceAll(final, "# ", "#"), bad) && !strings.Contains(bad, "docker") {
			t.Errorf("the final stage mentions %q", bad)
		}
	}
	if strings.Contains(s, "| sh") || strings.Contains(s, "| bash") {
		t.Error("a download is piped into a shell")
	}
	if !strings.Contains(s, "sh /build/install-toolchains.sh /build/toolchains.tsv") {
		t.Error("the tools stage does not use the verifying installer")
	}
	// the default selection is made of dests the manifest pins, for both architectures
	m := regexp.MustCompile(polyDefaultsRe).FindStringSubmatch(s)
	if m == nil {
		t.Fatal("no default TOOLCHAINS")
	}
	have := map[string]map[string]bool{}
	for _, r := range polyRows(t) {
		if have[r.dest] == nil {
			have[r.dest] = map[string]bool{}
		}
		have[r.dest][r.arch] = true
	}
	for _, d := range strings.Fields(m[1]) {
		if a := have[d]; a == nil || !(a["any"] || a["arm64"] && a["amd64"]) {
			t.Errorf("the default toolchain %q is not pinned for both architectures", d)
		}
	}
	// D125 (on #117): the default is exactly Go, Java 21, Node 24 and Maven; the others are added by naming them
	if got := strings.Join(strings.Fields(m[1]), " "); got != "go temurin/21 node/24 maven/3.9.16" {
		t.Errorf("the default TOOLCHAINS is %q (D125)", got)
	}
	// the build stops, with a line that says what to do, when a chosen set lacks what PATH names (stage 1), and checks the programs too
	for _, w := range []string{"which PATH and JAVA_HOME name", "bin/java", "bin/node", "bin/corepack", "bin/mvn", "bin/go"} {
		if !strings.Contains(s[:i], w) {
			t.Errorf("the tools stage does not check %q", w)
		}
	}
	// PATH and JAVA_HOME point at dests that are in the default selection
	for _, d := range []string{"temurin/21", "node/24", "maven/3.9.16", "go"} {
		if !strings.Contains(m[1], d) || !strings.Contains(final, "/opt/toolchains/"+d) {
			t.Errorf("%s is on the PATH but not installed by default", d)
		}
	}
}

// installerRun runs the installer script against a manifest and archives made here; the FETCH shim serves a local file for each https URL.
func installerRun(t *testing.T, manifest string, files map[string]string, args ...string) (string, string, error) {
	t.Helper()
	for _, tool := range []string{"sh", "tar", "sha256sum", "sha512sum", "mktemp"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("the installer's tools are not on this machine: " + tool)
		}
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "out")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	mf := filepath.Join(dir, "m.tsv")
	if err := os.WriteFile(mf, []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	var lines []string
	for url, path := range files {
		lines = append(lines, url+" "+path)
	}
	mapf := filepath.Join(dir, "map")
	if err := os.WriteFile(mapf, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	shim := filepath.Join(dir, "fetch.sh")
	if err := os.WriteFile(shim, []byte("#!/bin/sh\nwhile read -r u p; do [ \"$u\" = \"$1\" ] && exec cp \"$p\" \"$2\"; done < "+mapf+"\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", append([]string{polyInstaller, mf, "arm64", target}, args...)...)
	cmd.Env = append(os.Environ(), "FETCH="+shim)
	out, err := cmd.CombinedOutput()
	return string(out), target, err
}

func fakeArchive(t *testing.T, name string) (path, sha256, sha512 string) {
	t.Helper()
	return fakeArchiveMode(t, name, 0o755)
}

func fakeArchiveMode(t *testing.T, name string, mode os.FileMode) (path, sha256, sha512 string) {
	t.Helper()
	if _, err := exec.LookPath("tar"); err != nil {
		t.Skip("no tar")
	}
	dir := t.TempDir()
	top := filepath.Join(dir, "src", "top-1.0", "bin")
	if err := os.MkdirAll(top, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Dir(top), 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(top, name), []byte("#!/bin/sh\necho "+name+"\n"), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(top, name), mode); err != nil {
		t.Fatal(err)
	}
	path = filepath.Join(dir, name+".tar.gz")
	if out, err := exec.Command("tar", "-czf", path, "-C", filepath.Join(dir, "src"), "top-1.0").CombinedOutput(); err != nil {
		t.Fatalf("tar: %v %s", err, out)
	}
	h := func(bin string) string {
		out, err := exec.Command(bin, path).Output()
		if err != nil {
			t.Skip(bin + " is not on this machine")
		}
		return strings.Fields(string(out))[0]
	}
	return path, h("sha256sum"), h("sha512sum")
}

// R1896-D P3-1 and P3-2: what the build unpacks as root is never writable by the workspace user whatever the vendor's archive says, and a redirect may not leave https either.
func TestTheInstallerLeavesNothingWritableByGroupOrOthersAndFollowsRedirectsOnlyOverHTTPS(t *testing.T) {
	b, err := os.ReadFile(polyInstaller)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{"--proto-redir '=https'", "--no-same-owner", "chmod -R go-w"} {
		if !strings.Contains(string(b), w) {
			t.Errorf("install-toolchains.sh lacks %q", w)
		}
	}
	if n := strings.Count(string(b), "--no-same-owner"); n != 2 {
		t.Errorf("--no-same-owner is on %d of the two tar commands", n)
	}
	arc, s256, _ := fakeArchiveMode(t, "tool", 0o777)
	man := strings.Join([]string{"tool", "1.0", "arm64", "sha256", s256, "1", "tool/1", "https://vendor.example/tool.tar.gz"}, "\t") + "\n"
	out, target, err := installerRun(t, man, map[string]string{"https://vendor.example/tool.tar.gz": arc}, "tool/1")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	bad := false
	_ = filepath.Walk(filepath.Join(target, "tool/1"), func(p string, info os.FileInfo, err error) error {
		if err == nil && info.Mode().Perm()&0o022 != 0 && info.Mode()&os.ModeSymlink == 0 {
			t.Errorf("%s is writable by group or others: %v", p, info.Mode())
			bad = true
		}
		return nil
	})
	if bad {
		return
	}
	if fi, err := os.Stat(filepath.Join(target, "tool/1/bin/tool")); err != nil || fi.Mode().Perm()&0o111 == 0 {
		t.Errorf("the program lost its execute bit: %v %v", fi, err)
	}
}

func TestTheInstallerVerifiesEveryDownloadBeforeItUnpacksAndRefusesWhatIsNotPinned(t *testing.T) {
	arc, s256, s512 := fakeArchive(t, "tool")
	zero := strings.Repeat("0", 64)
	row := func(name, arch, algo, hash, strip, dest, url string) string {
		return strings.Join([]string{name, "1.0", arch, algo, hash, strip, dest, url}, "\t") + "\n"
	}
	ok := "# a comment\n" + row("tool", "arm64", "sha256", s256, "1", "tool/1", "https://vendor.example/tool.tar.gz") + row("tool", "amd64", "sha256", zero, "1", "tool/1", "https://vendor.example/other.tar.gz") +
		row("big", "any", "sha512", s512, "1", "big/1", "https://vendor.example/big.tar.gz")
	files := map[string]string{"https://vendor.example/tool.tar.gz": arc, "https://vendor.example/big.tar.gz": arc, "http://vendor.example/tool.tar.gz": arc}

	// the right hash: both algorithms, the strip, the row of the other architecture ignored
	out, target, err := installerRun(t, ok, files, "tool/1", "big/1")
	if err != nil {
		t.Fatalf("a pinned download was refused: %v\n%s", err, out)
	}
	for _, p := range []string{"tool/1/bin/tool", "big/1/bin/tool"} {
		if _, err := os.Stat(filepath.Join(target, p)); err != nil {
			t.Errorf("%s was not unpacked: %v", p, err)
		}
	}
	refuse := func(what, manifest string, args ...string) {
		t.Helper()
		out, target, err := installerRun(t, manifest, files, args...)
		if err == nil {
			t.Errorf("%s: accepted\n%s", what, out)
		}
		if ents, _ := os.ReadDir(target); len(ents) != 0 {
			t.Errorf("%s: something was unpacked: %v", what, ents)
		}
	}
	refuse("a hash that does not match", row("tool", "arm64", "sha256", zero, "1", "tool/1", "https://vendor.example/tool.tar.gz"), "tool/1")
	refuse("a sha512 that does not match", row("tool", "arm64", "sha512", strings.Repeat("0", 128), "1", "tool/1", "https://vendor.example/tool.tar.gz"), "tool/1")
	refuse("a url that is not https", row("tool", "arm64", "sha256", s256, "1", "tool/1", "http://vendor.example/tool.tar.gz"), "tool/1")
	refuse("a destination that leaves the target", row("tool", "arm64", "sha256", s256, "1", "tool/../evil", "https://vendor.example/tool.tar.gz"), "tool/../evil")
	refuse("an upper-case hash", row("tool", "arm64", "sha256", strings.ToUpper(s256), "1", "tool/1", "https://vendor.example/tool.tar.gz"), "tool/1")
	refuse("an unknown algorithm", row("tool", "arm64", "md5", s256, "1", "tool/1", "https://vendor.example/tool.tar.gz"), "tool/1")
	// R1896-D P3-3: an empty hash cell (tab-separated fields must not shift into each other), a row with a missing column, an architecture that is not arm64 or amd64
	refuse("an empty hash cell", row("tool", "arm64", "sha256", "", "1", "tool/1", "https://vendor.example/tool.tar.gz"), "tool/1")
	refuse("a row with a missing column", "tool\t1.0\tarm64\tsha256\t"+s256+"\t1\ttool/1\n", "tool/1")
	refuse("a row with an extra column", row("tool", "arm64", "sha256", s256, "1", "tool/1", "https://vendor.example/tool.tar.gz")[:len(row("tool", "arm64", "sha256", s256, "1", "tool/1", "https://vendor.example/tool.tar.gz"))-1]+"\textra\n", "tool/1")
	refuse("a selection that is in no row", ok, "nothing/9")
	refuse("an archive that is not a tar", row("tool", "arm64", "sha256", s256, "1", "tool/1", "https://vendor.example/tool.zip"), "tool/1")
	refuse("two rows for one destination", row("tool", "arm64", "sha256", s256, "1", "tool/1", "https://vendor.example/tool.tar.gz")+row("tool", "any", "sha256", s256, "1", "tool/1", "https://vendor.example/tool.tar.gz"), "tool/1")
	refuse("an unreachable url", row("tool", "arm64", "sha256", s256, "1", "tool/1", "https://vendor.example/missing.tar.gz"), "tool/1")
}

// D125 and R1896-D P3-6: the record is ADR-038 A11 (A10 is HOME-CACHE), its questions are marked answered, and it no longer promises what A9 has not built.
func TestTheToolchainRecordIsA11WithTheD125AnswersAndNoPromiseOfA9(t *testing.T) {
	if _, err := os.Stat("../../docs/adr/ADR-038-A10-toolchains-in-a-workspace.md"); err == nil {
		t.Error("the record is still numbered A10 (A10 is HOME-CACHE)")
	}
	b, err := os.ReadFile("../../docs/adr/ADR-038-A11-toolchains-in-a-workspace.md")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, w := range []string{"# ADR-038 Amendment A11:", "D125", "answered by D125", "`cirak-ws-run prepare-tools <absolute repo dir>`", "links are made last and then every one is checked as a whole", "only to the hosts of that tool's own list", "`host_not_allowed`", "the update number is not honoured", "what a crash left in `.dl` and `.tmp` is removed", "A start that finds everything present makes no request", "**Built by task #2050 (TOOLCHAIN-3, slice 2 (a) to (c)):**", "10 GiB free", "go temurin/21 node/24 maven/3.9.16", "ADR-038 A10"} {
		if !strings.Contains(s, w) {
			t.Errorf("the record lacks %q", w)
		}
	}
	for _, bad := range []string{"A9 keeps the harness secrets out of reach of the tool process", "Amendment A10"} {
		if strings.Contains(s, bad) {
			t.Errorf("the record still says %q", bad)
		}
	}
	for q := 1; q <= 7; q++ {
		if !strings.Contains(s, fmt.Sprintf("**DQ-T%d (answered", q)) {
			t.Errorf("DQ-T%d is not marked answered", q)
		}
	}
	r, err := os.ReadFile(polyDir + "README.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{"workspaces stop at 10 GiB free", "go temurin/21 node/24 maven/3.9.16", "TOOLCHAINS", "773"} {
		if !strings.Contains(string(r), w) {
			t.Errorf("the image README lacks %q", w)
		}
	}
}

// R1896-D2 P3-B: the tools stage's check loop is RUN, not only read. It is cut out of the Containerfile and executed with sh against a fake tree: the default set passes, and each missing
// program stops it with a line that names the program and says what to do. The directories of ENV PATH are exactly the ones the loop checks.
func TestTheToolsStageCheckLoopRunsAndStopsOnEachMissingProgram(t *testing.T) {
	b, err := os.ReadFile(polyContainer)
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	i := strings.Index(s, "for t in ")
	j := strings.Index(s[i:], "done")
	if i < 0 || j < 0 || i > strings.LastIndex(s, "\nFROM ") {
		t.Fatal("no check loop in the tools stage")
	}
	loop := strings.ReplaceAll(strings.ReplaceAll(s[i:i+j+4], "\\\n", " "), "/opt/toolchains/", "$ROOT/")
	items := regexp.MustCompile(`([a-z0-9./-]+):(bin/[a-z]+)`).FindAllStringSubmatch(loop[:strings.Index(loop, ";")], -1)
	if len(items) != 6 {
		t.Fatalf("the loop names %d programs: %v", len(items), items)
	}
	dests := map[string]bool{}
	for _, it := range items {
		dests[it[1]] = true
	}
	// ENV PATH holds exactly these directories (before the system ones), and JAVA_HOME is one of them
	pm := regexp.MustCompile(`PATH=([^\n]*)`).FindStringSubmatch(s[strings.LastIndex(s, "\nFROM "):])
	if pm == nil {
		t.Fatal("no ENV PATH")
	}
	onPath := map[string]bool{}
	for _, p := range strings.Split(strings.TrimSpace(strings.TrimSuffix(pm[1], "\\")), ":") {
		if d, ok := strings.CutPrefix(p, "/opt/toolchains/"); ok {
			onPath[strings.TrimSuffix(d, "/bin")] = true
		}
	}
	if !reflect.DeepEqual(onPath, dests) {
		t.Errorf("PATH names %v, the loop checks %v", onPath, dests)
	}
	if !strings.Contains(s, "JAVA_HOME=/opt/toolchains/temurin/21 ") || !dests["temurin/21"] {
		t.Error("JAVA_HOME is not a directory the loop checks")
	}
	run := func(root string) (int, string) {
		cmd := exec.Command("sh", "-c", `TOOLCHAINS="go temurin/21 node/24 maven/3.9.16"; `+loop)
		cmd.Env = append(os.Environ(), "ROOT="+root)
		out, err := cmd.CombinedOutput()
		code := 0
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		return code, string(out)
	}
	tree := func(skip string) string {
		root := t.TempDir()
		for _, it := range items {
			if it[1]+"/"+it[2] == skip {
				continue
			}
			p := filepath.Join(root, it[1], it[2])
			_ = os.MkdirAll(filepath.Dir(p), 0o755)
			_ = os.WriteFile(p, []byte("x"), 0o755)
		}
		return root
	}
	if code, out := run(tree("")); code != 0 {
		t.Fatalf("the full tree was refused: %d %s", code, out)
	}
	for _, it := range items {
		code, out := run(tree(it[1] + "/" + it[2]))
		if code == 0 || !strings.Contains(out, it[1]+"/"+it[2]) || !strings.Contains(out, "which PATH and JAVA_HOME name") || !strings.Contains(out, "add "+it[1]+" to TOOLCHAINS") {
			t.Errorf("without %s/%s: %d %q", it[1], it[2], code, out)
		}
	}
	// a file that is there but not executable is not a program
	root := tree("")
	_ = os.Chmod(filepath.Join(root, "go/bin/go"), 0o644)
	if code, _ := run(root); code == 0 {
		t.Error("a program without the execute bit passed")
	}
}

// R1896-D2 P3-A: tar run as root keeps the setuid and setgid bits of an archive and chmod go-w does not clear them. The test puts a `tar` on the PATH that behaves like root's (it
// sets the bits after the real one), and the installer must leave none.
func TestTheInstallerClearsSetuidAndSetgidWhateverTarKept(t *testing.T) {
	real, err := exec.LookPath("tar")
	if err != nil {
		t.Skip("no tar")
	}
	shimDir := t.TempDir()
	shim := "#!/bin/sh\n" + real + ` "$@" || exit 1
out=""; prev=""
for a in "$@"; do [ "$prev" = "-C" ] && out="$a"; prev="$a"; done
chmod u+s,g+s "$out/bin/tool"
`
	if err := os.WriteFile(filepath.Join(shimDir, "tar"), []byte(shim), 0o755); err != nil {
		t.Fatal(err)
	}
	arc, s256, _ := fakeArchive(t, "tool")
	man := strings.Join([]string{"tool", "1.0", "arm64", "sha256", s256, "1", "tool/1", "https://vendor.example/tool.tar.gz"}, "\t") + "\n"
	t.Setenv("PATH", shimDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	out, target, err := installerRun(t, man, map[string]string{"https://vendor.example/tool.tar.gz": arc}, "tool/1")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	fi, err := os.Stat(filepath.Join(target, "tool/1/bin/tool"))
	if err != nil || fi.Mode()&(os.ModeSetuid|os.ModeSetgid) != 0 || fi.Mode().Perm()&0o111 == 0 {
		t.Errorf("bin/tool: %v %v", fi, err)
	}
}
