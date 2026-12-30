package wsrun

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// K8S-7a (task #2684): `cirak-ws-run read <root> <rel> <offset> <max>` writes at most max bytes of one regular file under root, from offset. The file is opened inside the root (os.Root:
// a link that leads out of it, or a ".." that does, is refused) and only read; a directory, a link, a pipe or a device is refused before a byte is read.
func TestReadGivesABoundedPartOfARegularFileUnderTheRoot(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "p"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "p", "s.jsonl"), []byte("0123456789"), 0o600); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(outside, []byte("no"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "out")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("s.jsonl", filepath.Join(root, "p", "in")); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		args []string
		want string
	}{{[]string{"p/s.jsonl", "0", "4"}, "0123"}, {[]string{"p/s.jsonl", "7", "100"}, "789"}, {[]string{"p/s.jsonl", "10", "5"}, ""}, {[]string{"p/s.jsonl", "20", "5"}, ""}} {
		var out bytes.Buffer
		if code := Run(append([]string{ReadCommand, root}, c.args...), Options{Stdout: &out, Stderr: &bytes.Buffer{}}); code != 0 || out.String() != c.want {
			t.Errorf("%q: exit %d %q", c.args, code, out.String())
		}
	}
	for _, rel := range []string{"out", "p/in", "p", "../" + filepath.Base(filepath.Dir(outside)) + "/secret", "nope"} {
		var out bytes.Buffer
		if code := Run([]string{ReadCommand, root, rel, "0", "10"}, Options{Stdout: &out, Stderr: &bytes.Buffer{}}); code != 1 || out.Len() != 0 {
			t.Errorf("%q: exit %d %q", rel, code, out.String())
		}
	}
	for _, bad := range [][]string{{root, "p/s.jsonl", "0"}, {"rel", "p/s.jsonl", "0", "1"}, {root, "/abs", "0", "1"}, {root, "p/s.jsonl", "-1", "1"}, {root, "p/s.jsonl", "0", "0"},
		{root, "p/s.jsonl", "0", "x"}, {root, "p/s.jsonl", "0", strings.Repeat("9", 12)}, {root, "", "0", "1"}} {
		if code := Run(append([]string{ReadCommand}, bad...), Options{Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}); code != 125 {
			t.Errorf("%q: exit %d", bad, code)
		}
	}
}
