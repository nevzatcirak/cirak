package dashboard

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// ONE-LIST (task #2902): the table of the scripts (assets/scripts.tsv) is the one place their names, caps and flags are written. These tests read it; none of them keeps a list of names.

// scriptMayWrite says the table lets the script POST (the flag w).
func scriptMayWrite(name string) bool { s, ok := scriptSpecOf(name); return ok && s.Writes }

// scriptCap is the cap of its own the table gives a script (0: none, it is under the 16 KiB of one script and counted in the sum). The pinned numbers of the old tests (D107's 4 KiB, theme.js's
// 1 KiB) are asserted against it where they are said.
func scriptCap(name string) int { s, _ := scriptSpecOf(name); return s.Cap }

func TestTheScriptsTableNamesEveryScriptFileAndNothingElseAndIsSortedOnePerLine(t *testing.T) {
	files, err := filepath.Glob("assets/*.js")
	if err != nil || len(files) < 10 {
		t.Fatalf("the scripts were not found: %v %v", files, err)
	}
	have := map[string]bool{}
	for _, f := range files {
		have[filepath.Base(f)] = true
	}
	for _, s := range scriptTable {
		if !have[s.File] {
			t.Errorf("the table names %s, which is not in assets/", s.File)
		}
		delete(have, s.File)
	}
	for f := range have {
		t.Errorf("assets/%s is a script the table does not name (add its line to assets/scripts.tsv)", f)
	}
	names := scriptNames(scriptTable)
	if !sort.StringsAreSorted(names) {
		t.Errorf("the table is not sorted: %v", names)
	}
	if got := ScriptNames(); strings.Join(got, ",") != strings.Join(names, ",") {
		t.Errorf("ScriptNames %v is not the table's %v", got, names)
	}
	raw, _ := os.ReadFile("assets/scripts.tsv")
	n := 0
	for _, l := range strings.Split(string(raw), "\n") {
		if l != "" && !strings.HasPrefix(l, "#") {
			n++
		}
	}
	if n != len(scriptTable) {
		t.Errorf("%d lines, %d scripts: one script on each line", n, len(scriptTable))
	}
	for _, c := range scriptFiles { // the four core scripts every page loads
		if s, ok := scriptSpecOf(c); !ok || !s.InSum {
			t.Errorf("%s is a core script: it must be in the table and in the sum", c)
		}
	}
}

func TestTheTableRefusesWhatItCannotTrust(t *testing.T) {
	good := "a.js\t0\ts\nb.js\t100\tw\n"
	if _, err := ParseScripts(good); err != nil {
		t.Fatalf("a good table: %v", err)
	}
	for name, in := range map[string]string{
		"not sorted":              "b.js\t0\ts\na.js\t0\ts\n",
		"a file twice":            "a.js\t0\ts\na.js\t0\ts\n",
		"two columns":             "a.js\t0\n",
		"four columns":            "a.js\t0\ts\tx\n",
		"a cap that is no number": "a.js\tbig\ts\n",
		"a negative cap":          "a.js\t-1\ts\n",
		"a cap over 64 KiB":       "a.js\t65537\ts\n",
		"an unknown flag":         "a.js\t0\tx\n",
		"a flag twice":            "a.js\t0\tss\n",
		"a script in the sum with a cap of its own": "a.js\t100\ts\n",
		"a name that is a path":                     "../a.js\t0\ts\n",
		"a name with a slash":                       "x/a.js\t0\ts\n",
		"a name that is no script":                  "a.css\t0\ts\n",
		"nothing":                                   "# only a comment\n",
		"empty flags":                               "a.js\t0\t\n",
		"a dash with a letter":                      "a.js\t0\t-w\n",
	} {
		if _, err := ParseScripts(in); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestAScriptThatIsNotInTheTableFailsTheCapsAndACapPassedFails(t *testing.T) {
	if got := scriptCapFailures(map[string]int{"dashboard-new.js": 10}); len(got) != 1 || !strings.Contains(got[0], "not in the scripts table") {
		t.Errorf("a script without a line: %v", got)
	}
	for _, s := range scriptTable {
		if s.Cap > 0 {
			if got := scriptCapFailures(map[string]int{s.File: s.Cap}); len(got) != 0 {
				t.Errorf("%s at its cap %d: %v", s.File, s.Cap, got)
			}
			if got := scriptCapFailures(map[string]int{s.File: s.Cap + 1}); len(got) != 1 {
				t.Errorf("%s one byte over its cap %d: %v", s.File, s.Cap, got)
			}
		}
	}
	over := map[string]int{}
	for _, s := range scriptTable {
		if s.InSum {
			over[s.File] = maxScriptsTotalBytes/6 + 1 // under the 16 KiB of one script, over the sum together
		}
	}
	if got := scriptCapFailures(over); len(got) == 0 {
		t.Error("the scripts of the sum over 40 KiB together did not fail")
	}
}

var postWord = regexp.MustCompile(`POST`)

func TestOnlyTheScriptsTheTableLetsWriteMentionPostAndNoneUsesAnotherMethod(t *testing.T) {
	for _, s := range scriptTable {
		raw, err := os.ReadFile("assets/" + s.File)
		if err != nil {
			t.Fatal(err)
		}
		code := string(raw)
		if !s.Writes && postWord.MatchString(code) {
			t.Errorf("%s may not write (no w in the table) and mentions POST", s.File)
		}
		if m := regexp.MustCompile(`method:\s*'(PUT|PATCH|DELETE)'`).FindString(code); m != "" {
			t.Errorf("%s uses %s: a script POSTs only", s.File, m)
		}
	}
	if !scriptMayWrite(scriptProfiles) || scriptMayWrite(scriptTheme) || scriptMayWrite("nothing.js") {
		t.Error("scriptMayWrite does not read the table")
	}
}

func TestEveryScriptOfTheTableIsServedAndNoOtherScriptIs(t *testing.T) {
	served := map[string]bool{}
	for _, r := range Routes(NullSource{}) {
		if strings.HasSuffix(r.Path, ".js") {
			served[strings.TrimPrefix(r.Path, "/")] = true
		}
	}
	for _, s := range scriptTable {
		if !served[s.File] {
			t.Errorf("%s is in the table and not served", s.File)
		}
		delete(served, s.File)
	}
	for f := range served {
		t.Errorf("%s is served and not in the table", f)
	}
}

func TestTheCapsOfTheOldTestsAreTheTablesNumbers(t *testing.T) {
	for name, want := range map[string]int{scriptTheme: 1024, scriptConnections: 4096, scriptWorkspaces: 4096, scriptWsActions: 6144, scriptTime: 1536, scriptSignin: 8192, scriptPublish: 8192, scriptAgents: 4096, scriptProjects: 4096, scriptMerge: 4096, scriptRemove: 4096, scriptArchived: 4096, scriptPublishKey: 4096} {
		if got := scriptCap(name); got != want {
			t.Errorf("the cap of %s is %d, the numbers the earlier tests pinned say %d", name, got, want)
		}
	}
}
