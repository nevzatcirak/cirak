package console

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// ADR-037 S0/S1: the first-party "Cirak attach" extension lives in extension/cirak-attach, outside the default Go build. These tests pin what can be
// pinned without Node (the sources against PINNED.json, the forbidden constructs in the attach path) and, when a Node that can build it is present, run
// the extension's own tests and rebuild the .vsix against its pinned hash.

const extDir = "../../extension/cirak-attach"

type pinned struct {
	Vsix     string            `json:"vsix"`
	SHA256   string            `json:"sha256"`
	NodeMain int               `json:"nodeMajor"`
	Sources  map[string]string `json:"sources"`
}

func readPin(t *testing.T) pinned {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(extDir, "PINNED.json"))
	if err != nil {
		t.Fatal(err)
	}
	var p pinned
	if err := json.Unmarshal(b, &p); err != nil {
		t.Fatal(err)
	}
	return p
}

// The pin lists every source, the manifest and the build script by content hash: an edit that is not re-pinned (node build.mjs --pin, reviewed) fails here
// even where Node is not installed.
func TestExtensionSourcesMatchThePinnedHashes(t *testing.T) {
	p := readPin(t)
	if len(p.SHA256) != 64 || p.Vsix == "" || len(p.Sources) < 4 {
		t.Fatalf("PINNED.json is incomplete: %+v", p)
	}
	srcs, _ := filepath.Glob(filepath.Join(extDir, "src", "*.ts"))
	if len(srcs) != len(p.Sources)-2 {
		t.Fatalf("the pin lists %d files, the tree has %d sources plus package.json and build.mjs", len(p.Sources), len(srcs))
	}
	for rel, want := range p.Sources {
		b, err := os.ReadFile(filepath.Join(extDir, rel))
		if err != nil {
			t.Errorf("%s: %v", rel, err)
			continue
		}
		sum := sha256.Sum256(b)
		if hex.EncodeToString(sum[:]) != want {
			t.Errorf("%s changed since it was pinned: run `node build.mjs --pin` and review the new hash", rel)
		}
	}
}

var forbidden = []*regexp.Regexp{
	regexp.MustCompile(`sendText`),
	regexp.MustCompile(`child_process`),
	regexp.MustCompile(`\bspawn\b`),
	regexp.MustCompile(`\bexecSync\b`),
	regexp.MustCompile(`\.exec\(`),
	regexp.MustCompile(`\beval\(`),
	regexp.MustCompile(`new Function`),
	regexp.MustCompile(`(?i)method:\s*'(POST|PUT|PATCH|DELETE)'`),
	regexp.MustCompile(`https?://(127\.0\.0\.1|localhost|\[::1\])`), // no literal server or console URL
	regexp.MustCompile(`--password`),
	regexp.MustCompile(`\bshell:\s*true`),
}

// ADR-037 section 5: the attach path has no shell, no sendText and no way to write to the console or the harness. Comment lines are not code.
func TestExtensionAttachPathHasNoShellNoSendTextNoWrite(t *testing.T) {
	srcs, err := filepath.Glob(filepath.Join(extDir, "src", "*.ts"))
	if err != nil || len(srcs) == 0 {
		t.Fatalf("no extension sources: %v", err)
	}
	for _, f := range srcs {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "//") {
				continue
			}
			for _, re := range forbidden {
				if re.MatchString(line) {
					t.Errorf("%s:%d matches %s: %s", filepath.Base(f), i+1, re, strings.TrimSpace(line))
				}
			}
		}
	}
}

// The extension is out of the default build: nothing in the Go module imports or embeds it, and its directory holds no Go file.
func TestExtensionIsOutsideTheDefaultGoBuild(t *testing.T) {
	err := filepath.Walk(extDir, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() && strings.HasSuffix(p, ".go") {
			t.Errorf("%s: a Go file inside the extension tree", p)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// nodeCanBuild reports a Node that has node:module stripTypeScriptTypes (22.13 or later); the tests that need it skip otherwise.
func nodeCanBuild(t *testing.T) (major int) {
	t.Helper()
	out, err := exec.Command("node", "-p", "process.versions.node").Output()
	if err != nil {
		t.Skip("node is not installed: the extension's own tests and the .vsix rebuild are skipped")
	}
	parts := strings.Split(strings.TrimSpace(string(out)), ".")
	maj, _ := strconv.Atoi(parts[0])
	min := 0
	if len(parts) > 1 {
		min, _ = strconv.Atoi(parts[1])
	}
	if maj < 22 || (maj == 22 && min < 13) {
		t.Skipf("node %s cannot strip types (needs 22.13): the extension's own tests and the .vsix rebuild are skipped", strings.TrimSpace(string(out)))
	}
	return maj
}

func runNode(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command("node", args...)
	cmd.Dir = extDir
	cmd.Env = append(os.Environ(), "NODE_OPTIONS=", "NODE_NO_WARNINGS=1")
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	return out.String(), err
}

func TestExtensionOwnTestsPass(t *testing.T) {
	nodeCanBuild(t)
	// every test file of the extension (task #1201 adds the folder picker and the socket transport tests); node 24 takes files, not a directory
	tests, err := filepath.Glob(filepath.Join(extDir, "test", "*.test.ts"))
	if err != nil || len(tests) < 7 {
		t.Fatalf("the extension's test files: %v %v", tests, err)
	}
	args := []string{"--test"}
	for _, f := range tests {
		args = append(args, filepath.Join("test", filepath.Base(f)))
	}
	out, err := runNode(t, args...)
	if err != nil {
		t.Fatalf("the extension's tests failed: %v\n%s", err, out)
	}
	if !strings.Contains(out, "# fail 0") && !strings.Contains(out, "ℹ fail 0") {
		t.Fatalf("the extension's tests did not report zero failures:\n%s", out)
	}
}

// RED test of S0: the built .vsix is the exact artifact of the pinned sources. The build is deterministic for a given Node major; the pin records which.
func TestExtensionVsixIsTheExactPinnedArtifact(t *testing.T) {
	major := nodeCanBuild(t)
	p := readPin(t)
	if major != p.NodeMain {
		t.Skipf("the pin was made with node %d, this is node %d: rebuild and compare there", p.NodeMain, major)
	}
	out, err := runNode(t, "build.mjs", "--check")
	if err != nil {
		t.Fatalf("the rebuilt .vsix differs from the pin: %v\n%s", err, out)
	}
}
