package wslife

import (
	"strings"
	"testing"
)

// transitiveViolations is the guard of review #1190 P2-2: the packages that serve the assistant and the workers must not depend, directly or through any other package, on the
// workspace stack. STUB: it finds nothing yet.
func transitiveViolations(t *testing.T, overlay map[string]string) []string { return nil }

func TestNoWorkerOrAssistantPackageDependsOnTheDeleteStackEvenThroughAShim(t *testing.T) {
	if v := transitiveViolations(t, nil); len(v) != 0 {
		t.Fatalf("a path from the assistant or a worker to the delete stack: %v", v)
	}
	// B's probe: a package that imports wslife, blank-imported from internal/mcp. The direct-import guard passes it; this one must not.
	shim := map[string]string{
		"internal/zzshim/shim.go":         "package zzshim\n\nimport _ \"github.com/nevzatcirak/cirak/internal/workspace/wslife\"\n",
		"internal/mcp/zz_shim_overlay.go": "package mcp\n\nimport _ \"github.com/nevzatcirak/cirak/internal/zzshim\"\n",
	}
	v := transitiveViolations(t, shim)
	if len(v) == 0 {
		t.Fatal("a shim package that imports wslife, imported from internal/mcp, passed the guard")
	}
	found := false
	for _, x := range v {
		found = found || strings.Contains(x, "internal/workspace/wslife")
	}
	if !found {
		t.Fatalf("the violation does not name wslife: %v", v)
	}
	// every forbidden package and every guarded one: another shim for each pair
	for _, forbidden := range []string{"internal/workspace/docker", "internal/workspace/ocroute", "internal/workspace/wsrun"} {
		for _, guarded := range []string{"internal/adapters/opencode", "internal/execution", "internal/console", "internal/overlay"} {
			o := map[string]string{
				"internal/zzshim/shim.go":       "package zzshim\n\nimport _ \"github.com/nevzatcirak/cirak/" + forbidden + "\"\n",
				guarded + "/zz_shim_overlay.go": "package " + pkgName(guarded) + "\n\nimport _ \"github.com/nevzatcirak/cirak/internal/zzshim\"\n",
			}
			if len(transitiveViolations(t, o)) == 0 {
				t.Errorf("%s through a shim from %s passed", forbidden, guarded)
			}
		}
	}
}

func pkgName(dir string) string { return dir[strings.LastIndex(dir, "/")+1:] }
