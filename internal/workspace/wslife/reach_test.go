package wslife

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The guard of review #1190 P2-2: the packages that serve the assistant and the workers must not depend, **directly or through any other package**, on the workspace stack.
// It asks the go tool for the whole import graph (`go list -deps`, for linux and darwin, with and without the `live` build tag) and looks for the four packages of the stack; a shim package that
// imports the stack and is imported from a guarded package is found. `overlay` adds virtual source files (go's -overlay), which is how the test shows the guard has teeth
// without changing the tree.

var guardedPatterns = []string{"./internal/mcp/...", "./internal/mcpclient/...", "./internal/adapters/...", "./internal/execution/...", "./internal/console/...",
	"./internal/dashboard/...", "./internal/admin/...", "./internal/permissioncore/...", "./internal/overlay/..."}

var deleteStack = []string{"internal/workspace/docker", "internal/workspace/wslife", "internal/workspace/ocroute", "internal/workspace/wsrun"}

func goTool() string {
	if p, err := exec.LookPath("go"); err == nil {
		return p
	}
	return filepath.Join(runtime.GOROOT(), "bin", "go")
}

// transitiveViolations returns, for every dependency of a guarded package that is one of the stack's packages, a line naming it. A failure of the go tool fails the test (a blind
// guard is not a pass).
func transitiveViolations(t *testing.T, overlay map[string]string) []string {
	t.Helper()
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	var overlayArgs []string
	if len(overlay) > 0 {
		dir := t.TempDir()
		replace := map[string]string{}
		i := 0
		for rel, content := range overlay {
			i++
			src := filepath.Join(dir, strings.ReplaceAll(rel, "/", "_")+".txt")
			if err := os.WriteFile(src, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			replace[filepath.Join(root, rel)] = src
		}
		b, _ := json.Marshal(map[string]map[string]string{"Replace": replace})
		f := filepath.Join(dir, "overlay.json")
		if err := os.WriteFile(f, b, 0o600); err != nil {
			t.Fatal(err)
		}
		overlayArgs = []string{"-overlay", f}
	}
	seen := map[string]bool{}
	var out []string
	// every combination of the two operating systems Cirak is built for and the `live` tag (review #1192 P3-1: the host's GOOS alone left a darwin-only file unread)
	for _, goos := range []string{"linux", "darwin"} {
		for _, tags := range []string{"", "live"} {
			args := []string{"list", "-deps", "-f", "{{.ImportPath}}"}
			label := "none"
			if tags != "" {
				args = append(args, "-tags", tags)
				label = tags
			}
			args = append(args, overlayArgs...)
			args = append(args, guardedPatterns...)
			cmd := exec.Command(goTool(), args...)
			cmd.Dir = root
			cmd.Env = append(os.Environ(), "GOOS="+goos, "CGO_ENABLED=0")
			b, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("go list failed (goos %s, tags %s): %v\n%s", goos, label, err, b)
			}
			lines := strings.Fields(string(b))
			if len(lines) < 100 {
				t.Fatalf("go list returned %d packages: the guard is blind", len(lines))
			}
			for _, l := range lines {
				for _, bad := range deleteStack {
					key := l + "|" + goos + "|" + tags
					if strings.HasSuffix(l, "/"+bad) && !seen[key] {
						seen[key] = true
						out = append(out, "a guarded package depends on "+l+" (goos "+goos+", tags "+label+")")
					}
				}
			}
		}
	}
	return out
}

func TestNoWorkerOrAssistantPackageDependsOnTheDeleteStackEvenThroughAShim(t *testing.T) {
	if v := transitiveViolations(t, nil); len(v) != 0 {
		t.Fatalf("a path from the assistant or a worker to the delete stack: %v", v)
	}
	// B's probe (review #1190 P2-2): a shim that imports each package of the stack, hosted by a guarded package; every call has ONE shim, so that one shim's violation cannot be
	// supplied by another (review #1192 P3-2: a shim through `docker` also reached `wsrun`, which hid a guarded package that was not scanned at all)
	for _, bad := range []string{"internal/workspace/docker", "internal/workspace/wslife", "internal/workspace/ocroute", "internal/workspace/wsrun"} {
		shim := map[string]string{
			"internal/zzshim/a.go":            "package zzshim\n\nimport _ \"github.com/nevzatcirak/cirak/" + bad + "\"\n",
			"internal/mcp/zz_shim_overlay.go": "package mcp\n\nimport _ \"github.com/nevzatcirak/cirak/internal/zzshim\"\n",
		}
		if v := strings.Join(transitiveViolations(t, shim), "\n"); !strings.Contains(v, bad+" (goos") {
			t.Errorf("a shim that imports %s, hosted by internal/mcp, passed the guard (violations: %q)", bad, v)
		}
	}
}

// Every guarded package that can host an import is a host on its own: a shim that imports wslife, hosted by that package alone, is a finding. A guarded package left out of the
// guard's list is found here (review #1192 P3-2: `internal/admin` could be dropped from the list and no test noticed). `adapters` and `execution` cannot host one: the stack is
// built on them (wslife depends on internal/workspace, which depends on execution and the adapters), so an import the other way is a cycle the compiler refuses; the test says so,
// and fails if that stops being true (then they are hosts too).
func TestEachGuardedPackageIsScannedOnItsOwn(t *testing.T) {
	for _, host := range []string{"mcp", "mcpclient", "console", "dashboard", "admin", "permissioncore", "overlay"} {
		shim := map[string]string{
			"internal/zzshim/a.go":                     "package zzshim\n\nimport _ \"github.com/nevzatcirak/cirak/internal/workspace/wslife\"\n",
			"internal/" + host + "/zz_shim_overlay.go": "package " + host + "\n\nimport _ \"github.com/nevzatcirak/cirak/internal/zzshim\"\n",
		}
		if v := strings.Join(transitiveViolations(t, shim), "\n"); !strings.Contains(v, "internal/workspace/wslife (goos") {
			t.Errorf("a shim hosted by internal/%s alone passed the guard (violations: %q)", host, v)
		}
	}
	cmd := exec.Command(goTool(), "list", "-deps", "-f", "{{.ImportPath}}", "./internal/workspace/wslife", "./internal/workspace/docker")
	cmd.Dir = "../../.."
	b, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go list: %v\n%s", err, b)
	}
	for _, built := range []string{"/internal/execution", "/internal/adapters/opencode", "/internal/adapters/claudecode"} {
		found := false
		for _, l := range strings.Fields(string(b)) {
			found = found || strings.HasSuffix(l, built)
		}
		if !found {
			t.Errorf("the stack no longer depends on %s: it can host a shim now, add it to the hosts above", built)
		}
	}
}

// A shim that exists only under the `live` build tag, or only for darwin, is found too, and the report says under which (review #1192 P3-1: the guard asked the host's GOOS only,
// and Cirak is built for darwin as well).
func TestAShimThatExistsOnlyUnderOneBuildIsFoundAndNamed(t *testing.T) {
	for name, c := range map[string]struct{ file, header, want, notWant string }{
		"the live tag": {"internal/mcp/zz_shim_live_overlay.go", "//go:build live\n\n", "wslife (goos linux, tags live)", "wslife (goos linux, tags none)"},
		"darwin":       {"internal/mcp/zz_shim_overlay_darwin.go", "", "wslife (goos darwin, tags none)", "wslife (goos linux"},
	} {
		shim := map[string]string{
			"internal/zzshimb/a.go": "package zzshimb\n\nimport _ \"github.com/nevzatcirak/cirak/internal/workspace/wslife\"\n",
			c.file:                  c.header + "package mcp\n\nimport _ \"github.com/nevzatcirak/cirak/internal/zzshimb\"\n",
		}
		v := strings.Join(transitiveViolations(t, shim), "\n")
		if !strings.Contains(v, c.want) {
			t.Errorf("%s: the shim was not found as %q: %q", name, c.want, v)
		}
		if strings.Contains(v, c.notWant) {
			t.Errorf("%s: the shim is reported for a build it does not exist in (%q): %q", name, c.notWant, v)
		}
	}
}
