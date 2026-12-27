package toolinstall

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// TOOLCHAIN-3 (task #2050, ADR-038 A11 slice 2 (c)): what the wrapper's `run` does with the kept installs. A run's PATH gets the bin directory of every toolchain the repository asks for that
// the image lacks and an earlier start installed (and JAVA_HOME the Java one); nothing else changes, and nothing is fetched, run or read except the version files Detect already reads.

func keep(t *testing.T, tools, tool, dir string, withBin bool) string {
	t.Helper()
	d := filepath.Join(tools, tool, dir)
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	if withBin {
		if err := os.MkdirAll(filepath.Join(d, "bin"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(d, markerName), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestToolEnvPutsTheKeptToolchainsFirstAndSetsJavaHome(t *testing.T) {
	tools := t.TempDir()
	node := keep(t, tools, "node", "22.11.0", true)
	jdk := keep(t, tools, "java", "21.0.5_11", true)
	repo := repoWith(t, map[string]string{".nvmrc": "22\n", ".java-version": "21\n"})
	env := []string{"HOME=/home/x", "PATH=/usr/bin:/bin", "JAVA_HOME=/old"}
	got := ToolEnv(repo, Options{ToolsDir: tools}, env)
	want := []string{"HOME=/home/x", "PATH=" + filepath.Join(jdk, "bin") + ":" + filepath.Join(node, "bin") + ":/usr/bin:/bin", "JAVA_HOME=" + jdk}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
	if env[1] != "PATH=/usr/bin:/bin" || env[2] != "JAVA_HOME=/old" {
		t.Error("the caller's slice was changed")
	}
}

func TestToolEnvChangesNothingWhenNothingIsKept(t *testing.T) {
	tools := t.TempDir()
	env := []string{"PATH=/usr/bin"}
	for name, c := range map[string]struct {
		files map[string]string
		tools string
	}{
		"no version file":          {nil, tools},
		"asked, not installed":     {map[string]string{".nvmrc": "22"}, tools},
		"no tools directory":       {map[string]string{".nvmrc": "22"}, ""},
		"a tools dir that is gone": {map[string]string{".nvmrc": "22"}, filepath.Join(tools, "nope")},
	} {
		got := ToolEnv(repoWith(t, c.files), Options{ToolsDir: c.tools}, env)
		if !reflect.DeepEqual(got, env) {
			t.Errorf("%s: %q", name, got)
		}
	}
}

func TestToolEnvOnlyUsesWhatTheRepositoryAsksForAndWhatIsMarked(t *testing.T) {
	tools := t.TempDir()
	keep(t, tools, "node", "20.1.0", true) // another line than the one asked
	nomark := filepath.Join(tools, "node", "22.0.0")
	_ = os.MkdirAll(filepath.Join(nomark, "bin"), 0o755) // a crash leftover: no marker
	keep(t, tools, "go", "1.22.0", true)                 // not asked for
	env := []string{"PATH=/usr/bin"}
	if got := ToolEnv(repoWith(t, map[string]string{".nvmrc": "22"}), Options{ToolsDir: tools}, env); !reflect.DeepEqual(got, env) {
		t.Errorf("%q", got)
	}
}

func TestToolEnvSkipsAToolTheImageHasAndALinkedBin(t *testing.T) {
	tools := t.TempDir()
	keep(t, tools, "node", "22.11.0", true)
	img := t.TempDir()
	_ = os.MkdirAll(filepath.Join(img, "node", "22", "bin"), 0o755)
	_ = os.WriteFile(filepath.Join(img, "node", "22", "bin", "node"), []byte("x"), 0o755)
	env := []string{"PATH=/usr/bin"}
	if got := ToolEnv(repoWith(t, map[string]string{".nvmrc": "22"}), Options{ToolsDir: tools, ImageDirs: []string{img}}, env); !reflect.DeepEqual(got, env) {
		t.Errorf("the image has Node 22 and the kept one was put first: %q", got)
	}
	// a bin that is a link (to anywhere) is not put on PATH
	tools2 := t.TempDir()
	d := keep(t, tools2, "node", "22.11.0", false)
	_ = os.Symlink("/usr/bin", filepath.Join(d, "bin"))
	if got := ToolEnv(repoWith(t, map[string]string{".nvmrc": "22"}), Options{ToolsDir: tools2}, env); !reflect.DeepEqual(got, env) {
		t.Errorf("a linked bin: %q", got)
	}
}

func TestToolEnvWithNoPathMakesOneAndNeverRepeatsJavaHome(t *testing.T) {
	tools := t.TempDir()
	jdk := keep(t, tools, "java", "21.0.5_11", true)
	got := ToolEnv(repoWith(t, map[string]string{".java-version": "21"}), Options{ToolsDir: tools}, []string{"JAVA_HOME=/a", "JAVA_HOME=/b", "X=1"})
	n := 0
	var path string
	for _, kv := range got {
		if strings.HasPrefix(kv, "JAVA_HOME=") {
			n++
		}
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			path = v
		}
	}
	if n != 1 || !strings.HasPrefix(path, filepath.Join(jdk, "bin")+":") || !strings.Contains(path, "/usr/bin") {
		t.Errorf("%q", got)
	}
}
