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

// FIX-2057 (task #2060): in a layout 2 workspace the version files are the agent's own (/work/<agent>), found from the run's directory; in layout 1 they are /work's.
func TestTheRepositoryOfARunIsTheNearestOneAboveItsDirectoryAndNeverAboveWork(t *testing.T) {
	base := t.TempDir()
	work := filepath.Join(base, "work")
	if err := os.MkdirAll(filepath.Join(base, ".git"), 0o755); err != nil { // a repository ABOVE /work is never the run's
		t.Fatal(err)
	}
	mk := func(p string, git bool) string {
		d := filepath.Join(work, p)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if git {
			if err := os.Mkdir(filepath.Join(d, ".git"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		return d
	}
	main := mk("main", true)
	a2 := mk("a2", true)
	deep := mk("main/pkg/x", false)
	plain := mk("notes", false)
	outside := t.TempDir()
	for name, c := range map[string]struct{ dir, want string }{
		"the agent's own directory":   {main, main},
		"a directory deep in it":      {deep, main},
		"another agent":               {a2, a2},
		"no repository above":         {plain, work},
		"/work itself":                {work, work},
		"a directory outside /work":   {outside, work},
		"no directory":                {"", work},
		"a sibling that starts alike": {work + "x", work},
	} {
		if got := toolRepoOf(Options{Dir: c.dir, ToolWork: work}); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
	// layout 1: /work is the repository
	mk(".", true)
	if got := toolRepoOf(Options{Dir: filepath.Join(work, "src"), ToolWork: work}); got != work {
		t.Errorf("layout 1: %q", got)
	}
	// the override wins
	if got := toolRepoOf(Options{Dir: main, ToolWork: work, ToolRepo: "/x"}); got != "/x" {
		t.Errorf("override: %q", got)
	}
}

func TestARunInAnAgentsDirectorySeesThatAgentsToolchainsOnly(t *testing.T) {
	work, tools := t.TempDir(), t.TempDir()
	for ag, v := range map[string]string{"main": "21", "a2": "17"} {
		if err := os.MkdirAll(filepath.Join(work, ag, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(work, ag, ".java-version"), []byte(v+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		d := filepath.Join(tools, "java", v+".0.1_1")
		if err := os.MkdirAll(filepath.Join(d, "bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, ".cirak-ok"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for ag, v := range map[string]string{"main": "21", "a2": "17"} {
		got := runToolEnv(t, Options{Dir: filepath.Join(work, ag), ToolWork: work, Tools: &toolinstall.Options{ToolsDir: tools}, Env: []string{"PATH=/usr/bin"}})
		jdk := filepath.Join(tools, "java", v+".0.1_1")
		if want := "PATH=" + jdk + "/bin:/usr/bin\nJAVA_HOME=" + jdk + "\n"; got != want {
			t.Errorf("%s: got %q want %q", ag, got, want)
		}
	}
}
