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
// It asks the go tool for the whole import graph (`go list -deps`, with and without the `live` build tag) and looks for the four packages of the stack; a shim package that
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
	for _, tags := range []string{"", "live"} {
		args := []string{"list", "-deps", "-f", "{{.ImportPath}}"}
		if tags != "" {
			args = append(args, "-tags", tags)
		}
		args = append(args, overlayArgs...)
		args = append(args, guardedPatterns...)
		cmd := exec.Command(goTool(), args...)
		cmd.Dir = root
		b, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("go list failed (tags %q): %v\n%s", tags, err, b)
		}
		lines := strings.Fields(string(b))
		if len(lines) < 100 {
			t.Fatalf("go list returned %d packages: the guard is blind", len(lines))
		}
		for _, l := range lines {
			for _, bad := range deleteStack {
				if strings.HasSuffix(l, "/"+bad) && !seen[l+"|"+tags] {
					seen[l+"|"+tags] = true
					out = append(out, "a guarded package depends on "+l+" (tags "+tags+")")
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
	// B's probe and one shim for each package of the stack, each imported from a different guarded package; the shims are virtual (go's -overlay)
	shim := map[string]string{
		"internal/zzshim/a.go":                  "package zzshim\n\nimport _ \"github.com/nevzatcirak/cirak/internal/workspace/wslife\"\n",
		"internal/zzshim2/a.go":                 "package zzshim2\n\nimport _ \"github.com/nevzatcirak/cirak/internal/workspace/docker\"\n",
		"internal/zzshim3/a.go":                 "package zzshim3\n\nimport _ \"github.com/nevzatcirak/cirak/internal/workspace/ocroute\"\n",
		"internal/zzshim4/a.go":                 "package zzshim4\n\nimport _ \"github.com/nevzatcirak/cirak/internal/workspace/wsrun\"\n",
		"internal/mcp/zz_shim_overlay.go":       "package mcp\n\nimport _ \"github.com/nevzatcirak/cirak/internal/zzshim\"\n",
		"internal/console/zz_shim_overlay.go":   "package console\n\nimport _ \"github.com/nevzatcirak/cirak/internal/zzshim2\"\n",
		"internal/dashboard/zz_shim_overlay.go": "package dashboard\n\nimport _ \"github.com/nevzatcirak/cirak/internal/zzshim3\"\n",
		"internal/admin/zz_shim_overlay.go":     "package admin\n\nimport _ \"github.com/nevzatcirak/cirak/internal/zzshim4\"\n",
	}
	v := strings.Join(transitiveViolations(t, shim), "\n")
	for _, bad := range []string{"internal/workspace/docker", "internal/workspace/wslife", "internal/workspace/ocroute", "internal/workspace/wsrun"} { // written out: the guard's own list may not decide what the test expects
		if !strings.Contains(v, bad) {
			t.Errorf("a shim that imports %s passed the guard (violations: %q)", bad, v)
		}
	}
}

// A shim that exists only under the `live` build tag is found too (the guard asks both ways).
func TestAShimThatExistsOnlyUnderTheLiveTagIsFound(t *testing.T) {
	shim := map[string]string{
		"internal/zzshimlive/a.go":             "package zzshimlive\n\nimport _ \"github.com/nevzatcirak/cirak/internal/workspace/wslife\"\n",
		"internal/mcp/zz_shim_live_overlay.go": "//go:build live\n\npackage mcp\n\nimport _ \"github.com/nevzatcirak/cirak/internal/zzshimlive\"\n",
	}
	v := strings.Join(transitiveViolations(t, shim), "\n")
	if !strings.Contains(v, "wslife (tags live)") {
		t.Fatalf("the live-only shim was not found: %q", v)
	}
	if strings.Contains(v, "wslife (tags )") {
		t.Fatalf("the shim is live-only and was reported without the tag: %q", v)
	}
}
