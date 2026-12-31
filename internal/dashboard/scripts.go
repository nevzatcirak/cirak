package dashboard

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// ONE-LIST (task #2902): the scripts the dashboard serves are ONE table, assets/scripts.tsv, one line each and sorted: the file, the cap of its own in bytes (0: none, the script is under the 16 KiB
// of one script) and its flags (w: it may POST; s: it is counted in the D94 sum of 40 KiB). The server serves what the table names, and every test of the scripts (the caps, the sum, what may write,
// what may mention POST, the record of ADR-038 A6, the gate's pinned routes) reads the same lines: a new script is its file and one line there, and no list of names in a test has to be edited.

// scriptSpec is one line of the table.
type scriptSpec struct {
	File   string
	Cap    int  // the cap of its own in bytes; 0: none
	Writes bool // it may POST (and does nothing else that writes)
	InSum  bool // counted in the D94 sum
}

const (
	// maxScriptCap is the most a line may give a script of its own: the 16 KiB every script is under (a cap above it would be no cap).
	maxScriptCap = 16 << 10
	scriptsTable = "assets/scripts.tsv"
	// scriptFlags are the letters a line may carry.
	scriptFlags = "ws"
)

// scriptTable is the table, in file order (the order of the lines, which are sorted).
var scriptTable = mustParseScripts(readScriptsTable())

func readScriptsTable() string {
	b, err := assets.ReadFile(scriptsTable)
	if err != nil {
		panic("dashboard: the scripts table is missing: " + err.Error())
	}
	return string(b)
}

// ParseScripts reads the table: blank lines and lines that start with # are skipped; every other line is `file TAB cap TAB flags`, the lines sorted by file name, no file twice.
func ParseScripts(text string) ([]scriptSpec, error) {
	var out []scriptSpec
	for i, line := range strings.Split(text, "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) != 3 {
			return nil, fmt.Errorf("line %d: want file TAB cap TAB flags, got %d columns", i+1, len(f))
		}
		if !strings.HasSuffix(f[0], ".js") || strings.ContainsAny(f[0], "/\\ ") || strings.Contains(f[0], "..") {
			return nil, fmt.Errorf("line %d: %q is not the name of a script file", i+1, f[0])
		}
		n, err := strconv.Atoi(f[1])
		if err != nil || n < 0 || n > maxScriptCap {
			return nil, fmt.Errorf("line %d: the cap %q is not a number of bytes (0 to %d, the 16 KiB of one script)", i+1, f[1], maxScriptCap)
		}
		flags := strings.TrimPrefix(f[2], "-") // - is the column of a script with no flag
		if f[2] == "" || (strings.HasPrefix(f[2], "-") && f[2] != "-") {
			return nil, fmt.Errorf("line %d: the flags are letters of %q, or - for none", i+1, scriptFlags)
		}
		for _, c := range flags {
			if !strings.ContainsRune(scriptFlags, c) || strings.Count(flags, string(c)) > 1 {
				return nil, fmt.Errorf("line %d: the flags %q are not letters of %q, each once", i+1, f[2], scriptFlags)
			}
		}
		s := scriptSpec{File: f[0], Cap: n, Writes: strings.Contains(flags, "w"), InSum: strings.Contains(flags, "s")}
		if s.InSum && s.Cap != 0 {
			return nil, fmt.Errorf("line %d: a script in the sum has no cap of its own", i+1)
		}
		if k := len(out); k > 0 && out[k-1].File >= s.File {
			return nil, fmt.Errorf("line %d: %q is not after %q: the lines are sorted by file name, each once", i+1, s.File, out[k-1].File)
		}
		out = append(out, s)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("the table holds no script")
	}
	return out, nil
}

func mustParseScripts(text string) []scriptSpec {
	t, err := ParseScripts(text)
	if err != nil {
		panic("dashboard: the scripts table: " + err.Error())
	}
	return t
}

// scriptNames are the file names of the table.
func scriptNames(t []scriptSpec) []string {
	out := make([]string, 0, len(t))
	for _, s := range t {
		out = append(out, s.File)
	}
	return out
}

// ScriptNames is every script the server serves, sorted: what the gate's routes and the tests of other packages need to know.
func ScriptNames() []string {
	out := scriptNames(scriptTable)
	sort.Strings(out)
	return out
}

// scriptSpecOf is the line of a script, and false for a name the table does not hold.
func scriptSpecOf(name string) (scriptSpec, bool) {
	for _, s := range scriptTable {
		if s.File == name {
			return s, true
		}
	}
	return scriptSpec{}, false
}
