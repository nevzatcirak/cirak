package wsrun

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// K8S-6b (D201 DQ-2640-2 (b)): without image volumes the parts image's init container copies its programs into the pod's emptyDir: the regular files of one directory, read-only and
// executable (0555), nothing else; a link, a directory or a special file in it refuses the whole copy, and a destination that already holds a file of the name is never written over.
func TestCopyPartsCopiesTheProgramsOfOneDirectory(t *testing.T) {
	src, dst := t.TempDir(), filepath.Join(t.TempDir(), "bin")
	for n, b := range map[string]string{"cirak-ws-run": "w", "claude": "c"} {
		if err := os.WriteFile(filepath.Join(src, n), []byte(b), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	run := func(args ...string) (int, string) {
		var e bytes.Buffer
		return Run(append([]string{CopyPartsCommand}, args...), Options{Stdout: &bytes.Buffer{}, Stderr: &e}), e.String()
	}
	if code, e := run(src, dst); code != 0 {
		t.Fatalf("exit %d %q", code, e)
	}
	for n, b := range map[string]string{"cirak-ws-run": "w", "claude": "c"} {
		fi, err := os.Stat(filepath.Join(dst, n))
		got, _ := os.ReadFile(filepath.Join(dst, n))
		if err != nil || fi.Mode().Perm() != 0o555 || string(got) != b {
			t.Errorf("%s: %v %v %q", n, err, fi, got)
		}
	}
	if code, _ := run(src, dst); code == 0 {
		t.Error("a second copy wrote over the first")
	}
	// a file of the name already there, even a writable one, is never written over
	other := filepath.Join(t.TempDir(), "bin")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, "claude"), []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, _ := run(src, other); code == 0 {
		t.Error("a copy over a file that was there")
	}
	if got, _ := os.ReadFile(filepath.Join(other, "claude")); string(got) != "mine" {
		t.Errorf("the file that was there became %q", got)
	}
	// a strict umask does not take the read and execute bits of the others: the workspace's user is not the copier
	old := syscall.Umask(0o077)
	strict := filepath.Join(t.TempDir(), "bin")
	code, _ := run(src, strict)
	syscall.Umask(old)
	if fi, err := os.Stat(filepath.Join(strict, "claude")); code != 0 || err != nil || fi.Mode().Perm() != 0o555 {
		t.Errorf("under umask 077: exit %d %v %v", code, err, fi)
	}
	if fi, err := os.Stat(strict); err != nil || fi.Mode().Perm() != 0o755 {
		t.Errorf("under umask 077 the directory: %v %v", err, fi)
	}
	if err := os.Symlink("claude", filepath.Join(src, "l")); err != nil {
		t.Fatal(err)
	}
	if code, _ := run(src, filepath.Join(t.TempDir(), "x")); code == 0 {
		t.Error("a link was copied")
	}
	for _, bad := range [][]string{{"rel", dst}, {src, "rel"}, {src + "/../x", dst}, {src}, {src, dst, dst}} {
		if code, e := run(bad...); code != 125 || !strings.Contains(e, "refused command line") {
			t.Errorf("%q: exit %d", bad, code)
		}
	}
}
