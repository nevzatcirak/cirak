package wsrun

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace/toolinstall"
)

// Task #1920: `cirak-ws-run prepare-tools <repo>` is the first-open installer's command line. It prints one JSON line and exits 0 whatever it found (a workspace opens anyway),
// and 125 for a command line it refuses.

func runTools(t *testing.T, argv []string, o Options) (int, string) {
	t.Helper()
	var out, errb bytes.Buffer
	o.Stdout, o.Stderr = &out, &errb
	return Run(argv, o), out.String()
}

func TestPrepareToolsPrintsOneJSONLineAndExitsZero(t *testing.T) {
	image := t.TempDir()
	_ = os.MkdirAll(filepath.Join(image, "node/24/bin"), 0o755)
	_ = os.WriteFile(filepath.Join(image, "node/24/bin/node"), []byte("n"), 0o755)
	repo := t.TempDir()
	_ = os.WriteFile(filepath.Join(repo, ".nvmrc"), []byte("24\n"), 0o644)
	o := Options{Tools: &toolinstall.Options{ToolsDir: t.TempDir(), ImageDirs: []string{image}, Arch: "arm64", Timeout: 5 * time.Second}}
	code, out := runTools(t, []string{"prepare-tools", repo}, o)
	if code != 0 || strings.Count(out, "\n") != 1 {
		t.Fatalf("%d %q", code, out)
	}
	var r struct {
		Present, Installed []struct{ Tool, Want string }
		Problems           []struct{ Tool, Reason, Say string }
		Notes              []struct{ Source, Why string }
	}
	if err := json.Unmarshal([]byte(out), &r); err != nil || len(r.Present) != 1 || r.Present[0].Tool != "node" || r.Installed == nil || r.Problems == nil || r.Notes == nil {
		t.Errorf("%v %+v (an empty list is [], not null): %s", err, r, out)
	}

	// a version nobody has, and a vendor that cannot be reached: the answer says so in a sentence, and the exit code is still 0
	_ = os.WriteFile(filepath.Join(repo, ".nvmrc"), []byte("99\n"), 0o644)
	o.Tools.AllowHTTP = true
	o.Tools.Hosts = map[string][]string{"node": {"127.0.0.1"}, "go": {"127.0.0.1"}, "java": {"127.0.0.1"}, "python": {"127.0.0.1"}} // the test's own address, in place of the vendors'
	o.Tools.Bases = toolinstall.Bases{Node: "http://127.0.0.1:1", Go: "http://127.0.0.1:1", Adoptium: "http://127.0.0.1:1", GitHub: "http://127.0.0.1:1"}
	code, out = runTools(t, []string{"prepare-tools", repo}, o)
	if code != 0 || !strings.Contains(out, `"reason":"no_network"`) || !strings.Contains(out, "node-versions") {
		t.Errorf("%d %s", code, out)
	}
}

func TestPrepareToolsRefusesABadCommandLine(t *testing.T) {
	for _, argv := range [][]string{{"prepare-tools"}, {"prepare-tools", "relative/dir"}, {"prepare-tools", "/a", "/b"}, {"prepare-tools", ""}} {
		if code, out := runTools(t, argv, Options{}); code != 125 || out != "" {
			t.Errorf("%v: %d %q", argv, code, out)
		}
	}
}
