package toolinstall

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Task #1920 (ADR-038 A11 section 3): what the seeded repository names, read as untrusted data. A closed grammar per file; a line it does not understand is a note, never an error, never executed.

func repoWith(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func wantsOf(ws []Want) string {
	var s []string
	for _, w := range ws {
		s = append(s, w.Tool+"="+w.Version+"@"+w.Source)
	}
	return strings.Join(s, " ")
}

func TestDetectReadsTheVersionFilesOfARepository(t *testing.T) {
	for _, c := range []struct {
		name  string
		files map[string]string
		want  string
	}{
		{"go.mod toolchain line first", map[string]string{"go.mod": "module x\n\ngo 1.25.0\ntoolchain go1.25.3\n"}, "go=1.25.3@go.mod"},
		{"go.mod go line", map[string]string{"go.mod": "module x\n\ngo 1.21\n"}, "go=1.21@go.mod"},
		{"nvmrc with a v", map[string]string{".nvmrc": "v22.11.0\n"}, "node=22.11.0@.nvmrc"},
		{"node-version major", map[string]string{".node-version": "22\n"}, "node=22@.node-version"},
		{"engines caret", map[string]string{"package.json": `{"name":"x","engines":{"node":"^22.1.0"}}`}, "node=22.1.0@package.json"},
		{"engines range floor", map[string]string{"package.json": `{"engines":{"node":">=20"}}`}, "node=20@package.json"},
		{"devEngines runtime", map[string]string{"package.json": `{"devEngines":{"runtime":{"name":"node","version":"22"}}}`}, "node=22@package.json"},
		{"tool-versions", map[string]string{".tool-versions": "# c\nnodejs 20.10.0\njava temurin-21.0.2\npython 3.12.1\ngolang 1.22.3\nrust 1.80\n"},
			"go=1.22.3@.tool-versions java=21.0.2@.tool-versions node=20.10.0@.tool-versions python=3.12.1@.tool-versions"},
		{"java-version", map[string]string{".java-version": "17\n"}, "java=17@.java-version"},
		{"sdkmanrc", map[string]string{".sdkmanrc": "# x\njava=21.0.2-tem\n"}, "java=21.0.2@.sdkmanrc"},
		{"pom release", map[string]string{"pom.xml": "<project><properties><maven.compiler.release>21</maven.compiler.release></properties></project>"}, "java=21@pom.xml"},
		{"pom java.version old style", map[string]string{"pom.xml": "<project><properties><java.version>1.8</java.version></properties></project>"}, "java=8@pom.xml"},
		{"gradle toolchain", map[string]string{"build.gradle.kts": "java { toolchain { languageVersion.set(JavaLanguageVersion.of(21)) } }"}, "java=21@build.gradle.kts"},
		{"gradle groovy", map[string]string{"build.gradle": "java { toolchain { languageVersion = JavaLanguageVersion.of(17) } }"}, "java=17@build.gradle"},
		{"python-version", map[string]string{".python-version": "3.12.1\n"}, "python=3.12.1@.python-version"},
	} {
		got, _ := Detect(repoWith(t, c.files))
		if g := wantsOf(got); g != c.want {
			t.Errorf("%s: got %q, want %q", c.name, g, c.want)
		}
	}
}

func TestDetectNotesWhatItDoesNotUnderstandAndNeverExecutesOrFollowsAnything(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"nvm alias":       {".nvmrc": "lts/*\n"},
		"engines or":      {"package.json": `{"engines":{"node":"20 || 22"}}`},
		"shell in a file": {".nvmrc": "$(touch /tmp/x)\n"},
		"semver junk":     {".node-version": "22.1.0; rm -rf /\n"},
		"bad json":        {"package.json": `{"engines":`},
		"python system":   {".python-version": "system\n"},
		"go rc":           {"go.mod": "go 1.21rc1\n"},
		"huge version":    {".java-version": "123456789012345678901234567890\n"},
		"too big a file":  {".nvmrc": strings.Repeat("2", 70000)},
	} {
		ws, notes := Detect(repoWith(t, files))
		if len(ws) != 0 || len(notes) == 0 {
			t.Errorf("%s: wants %v notes %v", name, ws, notes)
		}
	}
	// a link is not followed, and a directory in the place of a file is not read
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "secret")
	_ = os.WriteFile(outside, []byte("22\n"), 0o644)
	_ = os.Symlink(outside, filepath.Join(dir, ".nvmrc"))
	_ = os.Mkdir(filepath.Join(dir, ".java-version"), 0o755)
	if ws, notes := Detect(dir); len(ws) != 0 || len(notes) == 0 {
		t.Errorf("a link or a directory was read: %v %v", ws, notes)
	}
	// an unreadable or absent repository gives nothing and no panic
	if ws, _ := Detect(filepath.Join(dir, "nope")); len(ws) != 0 {
		t.Errorf("absent: %v", ws)
	}
}

func TestDetectKeepsTheFirstFileAndNotesADisagreement(t *testing.T) {
	ws, notes := Detect(repoWith(t, map[string]string{".nvmrc": "20\n", "package.json": `{"engines":{"node":"22"}}`, ".node-version": "20\n"}))
	if wantsOf(ws) != "node=20@.nvmrc" {
		t.Errorf("wants: %v", ws)
	}
	if len(notes) != 1 || !strings.Contains(notes[0].Why, "package.json") || !strings.Contains(notes[0].Why, "22") {
		t.Errorf("notes: %v", notes)
	}
}
