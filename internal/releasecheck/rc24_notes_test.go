package releasecheck

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// NOTES-24 (task #2164): the rc.24 part of docs/RELEASE_NOTES.md comes first, names only what the code has: every closed word, every
// configuration key and every file it points at exists. A sentence about a word that is not in the code is the kind of mistake a reader of the notes cannot find by himself.

const rc24Heading = "v0.1.0-rc.24 ("

func rc24Part(t *testing.T) string {
	t.Helper()
	return notesSection(t, rc24Heading)
}

func goSource(t *testing.T) string {
	t.Helper()
	var b strings.Builder
	for _, dir := range []string{"internal", "cmd"} {
		_ = filepath.WalkDir(filepath.Join("..", "..", dir), func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return nil
			}
			if raw, e := os.ReadFile(p); e == nil {
				b.Write(raw)
			}
			return nil
		})
	}
	return b.String()
}

func TestTheRc24PartComesFirstAndHoldsNoMarkOfAnOpenPullRequest(t *testing.T) {
	src := read(t, releaseNotes)
	i := strings.Index(src, "\n## "+rc24Heading)
	j := strings.Index(src, "\n## v0.1.0-rc.23")
	if i < 0 || j < 0 || i > j {
		t.Fatalf("the rc.24 part must come before rc.23 (rc.24 at %d, rc.23 at %d)", i, j)
	}
	part := rc24Part(t)
	// #2140, #2142 and #2144 are merged: nothing of the part is "open at the cut" any more, and a pull request is not what the notes cite as their source
	for _, gone := range []string{"open at the cut", "#2140", "#2142", "#2144"} {
		if strings.Contains(part, gone) {
			t.Errorf("the part still says %q", gone)
		}
	}
	for _, h := range []string{"### Before you upgrade", "### A new worker image", "### What is off in this release", "### What is not in this release"} {
		if !strings.Contains(part, h) {
			t.Errorf("the part lacks %q", h)
		}
	}
	// both forms of the export's files (G3 of #2163) and the known limit of list_catalog (G2)
	for _, want := range []string{"<agent>.work.bundle", "`work.bundle`", "`transcripts.tar`", "Known limit", "OpenCode server cannot be reached"} {
		if !strings.Contains(part, want) {
			t.Errorf("the part lacks %q", want)
		}
	}
}

// The closed words the part names must be in the code.
func TestTheClosedWordsAndKeysOfTheRc24PartAreInTheCode(t *testing.T) {
	part := rc24Part(t)
	code := goSource(t)
	words := regexp.MustCompile("`((?:workspace|oauth|held)_[a-z_]+|daemon_stopped|idle_[a-z_]+)`").FindAllStringSubmatch(part, -1)
	if len(words) < 8 {
		t.Fatalf("only %d closed words found in the part", len(words))
	}
	for _, w := range words {
		if !strings.Contains(code, `"`+w[1]+`"`) && !strings.Contains(code, `"`+strings.TrimPrefix(w[1], "workspace_")+`"`) {
			t.Errorf("the notes name `%s`, which no code of main has", w[1])
		}
	}
	schema := read(t, "internal/config/schema.go")
	keys := regexp.MustCompile("`((?:console|workspace|auth)\\.[a-z_.]+)`").FindAllStringSubmatch(part, -1)
	if len(keys) < 4 {
		t.Fatalf("only %d configuration keys found in the part", len(keys))
	}
	for _, k := range keys {
		if !strings.Contains(schema, `"`+k[1]+`"`) {
			t.Errorf("the notes name the key %s, which the configuration schema does not have", k[1])
		}
	}
	for _, f := range regexp.MustCompile("`((?:docs|deploy)/[A-Za-z0-9_./-]+\\.md)`").FindAllStringSubmatch(part, -1) {
		if _, err := os.Stat(filepath.Join("..", "..", f[1])); err != nil {
			t.Errorf("the notes point at %s, which is not in the tree", f[1])
		}
	}
}

func TestTheRc24PartTellsTheOperatorWhatToDoAndWhatIsOff(t *testing.T) {
	part := rc24Part(t)
	for _, want := range []string{"**What to do.**", "**Going back.**", "Publishing an agent's branch", "OAuth", "OIDC", "digest", "parts folder"} {
		if !strings.Contains(part, want) {
			t.Errorf("the part lacks %q", want)
		}
	}
	if strings.Contains(part, "TODO") || strings.Contains(part, "xxx") {
		t.Error("the part holds a placeholder")
	}
}
