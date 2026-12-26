//go:build linux

package wsrun

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace/toolinstall"
)

// TOOLCHAIN-3 (task #2050, ADR-038 A11 slice 2 (c)): a `run` puts the kept toolchains the repository asks for first on the child's PATH (and JAVA_HOME), and changes nothing else.

func toolWorld(t *testing.T) (repo, tools string) {
	t.Helper()
	repo, tools = t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, ".java-version"), []byte("21\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	d := filepath.Join(tools, "java", "21.0.5_11")
	if err := os.MkdirAll(filepath.Join(d, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d, ".cirak-ok"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	return repo, tools
}

func runToolEnv(t *testing.T, o Options) string {
	t.Helper()
	r := startArgv(t, "toolenv", []string{"run", "--deadline-seconds", "60", "--", os.Args[0]}, o)
	r.send(t, FrameEOF, nil)
	code, res := r.wait(t, 10*time.Second)
	if code != 0 || res.Code != 0 {
		t.Fatalf("code %d %+v", code, res)
	}
	return r.stdout.String()
}

func TestARunPutsTheKeptToolchainFirstOnPathAndSetsJavaHome(t *testing.T) {
	repo, tools := toolWorld(t)
	got := runToolEnv(t, Options{ToolRepo: repo, Tools: &toolinstall.Options{ToolsDir: tools}, Env: []string{"PATH=/usr/bin:/bin", "JAVA_HOME=/old"}})
	jdk := filepath.Join(tools, "java", "21.0.5_11")
	if want := "PATH=" + jdk + "/bin:/usr/bin:/bin\nJAVA_HOME=" + jdk + "\n"; got != want {
		t.Errorf("got %q want %q", got, want)
	}
}

func TestARunWithNothingKeptSeesTheEnvironmentAsItWas(t *testing.T) {
	repo, _ := toolWorld(t)
	got := runToolEnv(t, Options{ToolRepo: repo, Tools: &toolinstall.Options{ToolsDir: t.TempDir()}, Env: []string{"PATH=/usr/bin:/bin"}})
	if got != "PATH=/usr/bin:/bin\nJAVA_HOME=\n" {
		t.Errorf("got %q", got)
	}
}

// The environment of the run is the Bridge's closed one plus these two names at most: the token's rule is untouched (a value sent for it is still refused, see token_linux_test.go).
func TestAToolEnvRunStillRefusesATokenValueInTheEnvironment(t *testing.T) {
	repo, tools := toolWorld(t)
	p := tokenFile(t, tokCanary, 0o600)
	r := startArgv(t, "toolenv", tokArgv(p), Options{TokenFile: p, ToolRepo: repo, Tools: &toolinstall.Options{ToolsDir: tools}, Env: []string{"CLAUDE_CODE_OAUTH_TOKEN=x"}})
	select {
	case code := <-r.code:
		if code != 125 || strings.Contains(r.stdout.String(), "PATH=") {
			t.Errorf("code %d out %q", code, r.stdout.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the wrapper did not exit")
	}
}
