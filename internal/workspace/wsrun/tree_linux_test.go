package wsrun

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// K8S-7a (task #2684): `cirak-ws-run tree <root>...` is the read-only snapshot the Bridge reads of a Kubernetes workspace's trees (its /work and its CLI's directory), so that the
// harness's discovery can walk them without a host directory. One line per entry: the quoted path, the mode in octal with its type bits, dev, ino and mtime in nanoseconds. A link is
// listed as a link and never followed; a root that is missing is listed as missing; the walk stops at a depth and an entry bound, and says so on its last line.
func TestTreeListsTheRootsWithoutFollowingLinks(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "a", "b c"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "a", "f.jsonl"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc", filepath.Join(root, "l")); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	if code := Run([]string{TreeCommand, root, root + "/nope"}, Options{Stdout: &out, Stderr: &errb}); code != 0 {
		t.Fatalf("exit %d %q", code, errb.String())
	}
	lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
	var st syscall.Stat_t
	if err := syscall.Lstat(filepath.Join(root, "a", "f.jsonl"), &st); err != nil {
		t.Fatal(err)
	}
	got := map[string]TreeEntry{}
	for _, l := range lines[:len(lines)-1] {
		e, ok := ParseTreeLine(l)
		if !ok {
			t.Fatalf("a line that is not an entry: %q", l)
		}
		got[e.Path] = e
	}
	if lines[len(lines)-1] != "end complete" {
		t.Errorf("the last line %q", lines[len(lines)-1])
	}
	f := got[root+"/a/f.jsonl"]
	if !f.Mode.IsRegular() || f.Ino != st.Ino || f.Dev != uint64(st.Dev) || f.MTime.UnixNano() != st.Mtim.Nano() || f.Size != 1 || f.Nlink != 1 || f.UID != st.Uid { // K8S-7b: size, links and owner for the tail
		t.Errorf("the file %+v", f)
	}
	if e := got[root+"/l"]; e.Mode&os.ModeSymlink == 0 {
		t.Errorf("the link %+v", e)
	}
	if _, ok := got["/etc/passwd"]; ok {
		t.Error("the link was followed")
	}
	if !got[root+"/a/b c"].Mode.IsDir() || !got[root].Mode.IsDir() {
		t.Errorf("the directories: %+v %+v", got[root+"/a/b c"], got[root])
	}
	if e, ok := got[root+"/nope"]; !ok || !e.Missing {
		t.Errorf("the missing root: %+v %v", e, ok)
	}
	for _, bad := range [][]string{{}, {"rel"}, {root + "/../x"}, {root, root, root, root, root}} {
		if code := Run(append([]string{TreeCommand}, bad...), Options{Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}); code != 125 {
			t.Errorf("%q: exit %d", bad, code)
		}
	}
}

func TestTreeStopsAtItsBoundsAndSaysSo(t *testing.T) {
	root := t.TempDir()
	deep := root
	for i := 0; i < maxTreeDepth+3; i++ {
		deep = filepath.Join(deep, "d")
	}
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if code := Run([]string{TreeCommand, root}, Options{Stdout: &out, Stderr: &bytes.Buffer{}}); code != 0 {
		t.Fatal(code)
	}
	if !strings.HasSuffix(out.String(), "end truncated\n") || strings.Count(out.String(), "\n") != maxTreeDepth+2 {
		t.Errorf("depth: %d lines, %q", strings.Count(out.String(), "\n"), out.String()[max(0, out.Len()-40):])
	}
	wide := t.TempDir()
	for i := 0; i < 30; i++ {
		if err := os.WriteFile(filepath.Join(wide, "f"+string(rune('A'+i))), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	out.Reset()
	if code := Run([]string{TreeCommand, wide}, Options{Stdout: &out, Stderr: &bytes.Buffer{}, TreeMax: 10}); code != 0 {
		t.Fatal(code)
	}
	if n := strings.Count(out.String(), "\n"); n != 11 || !strings.HasSuffix(out.String(), "end truncated\n") {
		t.Errorf("entries: %d lines", n)
	}
}

func TestTheBridgeReadsOnlyTreeLinesAsTheWrapperWritesThem(t *testing.T) {
	for _, bad := range []string{"", "x", `"/a" 40755 1 2 3`, `"/a" 40755 1 2 3 4 5 6 7`, `/a 40755 1 2 3 4 5 6`, `"/a" 9z 1 2 3 4 5 6`, `"rel" 40755 1 2 3 4 5 6`, `"/a/../b" 40755 1 2 3 4 5 6`,
		`"/a" 40755 -1 2 3 4 5 6`, `"/a" 100600 1 2 3 -4 1 6`, `"/a" 100600 1 2 3 4 x 6`, `"/a" 100600 1 2 3 4 1 99999999999`} {
		if _, ok := ParseTreeLine(bad); ok {
			t.Errorf("%q read", bad)
		}
	}
	if e, ok := ParseTreeLine(`"/a" 100600 7 8 9 10 2 1000`); !ok || e.Dev != 7 || e.Ino != 8 || e.MTime.UnixNano() != 9 || e.Size != 10 || e.Nlink != 2 || e.UID != 1000 || !e.Mode.IsRegular() {
		t.Errorf("an entry: %+v %v", e, ok)
	}
	if e, ok := ParseTreeLine(`"/a b" missing`); !ok || !e.Missing || e.Path != "/a b" {
		t.Errorf("missing: %+v %v", e, ok)
	}
}

// An entry that goes away between the listing of its directory and its lstat is left out; any other error fails the whole snapshot (a part is never an answer).
func TestTreeLeavesOutWhatWentAwayAndFailsOnAnythingElse(t *testing.T) {
	root := t.TempDir()
	for _, n := range []string{"gone", "kept"} {
		if err := os.WriteFile(filepath.Join(root, n), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	defer func(f func(string, *syscall.Stat_t) error) { treeLstat = f }(treeLstat)
	fail := syscall.ENOENT
	treeLstat = func(p string, st *syscall.Stat_t) error {
		if filepath.Base(p) == "gone" {
			return fail
		}
		return syscall.Lstat(p, st)
	}
	var out bytes.Buffer
	if code := Run([]string{TreeCommand, root}, Options{Stdout: &out, Stderr: &bytes.Buffer{}}); code != 0 || strings.Contains(out.String(), "gone") || !strings.Contains(out.String(), "kept") {
		t.Fatalf("exit %d %q", code, out.String())
	}
	fail = syscall.EACCES
	out.Reset()
	if code := Run([]string{TreeCommand, root}, Options{Stdout: &out, Stderr: &bytes.Buffer{}}); code != 1 {
		t.Errorf("another error: exit %d", code)
	}
}
