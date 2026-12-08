//go:build unix

package console

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

const goodSecretText = "decoy-gate-secret-0123456789abcdef-DECOY"

func uid() uint32 { return uint32(os.Geteuid()) }

// secretDir is a fresh directory the current user owns, mode 0700, under a real (not symlinked) temp root.
func secretDir(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("", "cgs")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(d) })
	real, err := filepath.EvalSymlinks(d)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(real, 0o700); err != nil {
		t.Fatal(err)
	}
	return real
}

func writeSecret(t *testing.T, dir string, mode os.FileMode, content string) string {
	t.Helper()
	p := filepath.Join(dir, "gate.secret")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestSecretFileHappyPath(t *testing.T) {
	d := secretDir(t)
	p := writeSecret(t, d, 0o600, goodSecretText+"\n")
	got, err := ReadGateSecret(p, uid())
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != goodSecretText {
		t.Fatalf("secret = %q", got)
	}
}

func TestSecretFileModesWiderOrDifferentFrom0600AreRefused(t *testing.T) {
	for _, m := range []os.FileMode{0o640, 0o644, 0o660, 0o666, 0o700, 0o400, 0o602, 0o604} {
		d := secretDir(t)
		p := writeSecret(t, d, m, goodSecretText)
		if _, err := ReadGateSecret(p, uid()); err == nil {
			t.Errorf("mode %o accepted", m)
		}
	}
}

func TestSecretFileSymlinkIsRefused(t *testing.T) {
	d := secretDir(t)
	target := writeSecret(t, d, 0o600, goodSecretText)
	link := filepath.Join(d, "link.secret")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadGateSecret(link, uid()); err == nil {
		t.Fatal("a symlink to a valid secret file was accepted (the open must use O_NOFOLLOW)")
	}
}

func TestSecretFileSymlinkedAncestorIsResolvedAndChecked(t *testing.T) {
	d := secretDir(t)
	real := filepath.Join(d, "real")
	if err := os.Mkdir(real, 0o700); err != nil {
		t.Fatal(err)
	}
	writeSecret(t, real, 0o600, goodSecretText)
	link := filepath.Join(d, "linkdir")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	// A symlinked directory in the path is followed once and its real ancestors are what is checked: this passes
	// here because every real ancestor is private.
	if _, err := ReadGateSecret(filepath.Join(link, "gate.secret"), uid()); err != nil {
		t.Fatalf("a symlinked ancestor with private real ancestors was refused: %v", err)
	}
	// Make the real directory group-writable: the same symlinked path is now refused.
	if err := os.Chmod(real, 0o770); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadGateSecret(filepath.Join(link, "gate.secret"), uid()); err == nil {
		t.Fatal("a group-writable real ancestor behind a symlink was accepted")
	}
}

func TestSecretFileForeignOwnerIsRefused(t *testing.T) {
	d := secretDir(t)
	p := writeSecret(t, d, 0o600, goodSecretText)
	if _, err := ReadGateSecret(p, uid()+1); err == nil {
		t.Fatal("a file owned by someone other than the service user was accepted")
	}
}

func TestSecretFileGroupOrOtherWritableParentIsRefused(t *testing.T) {
	for _, m := range []os.FileMode{0o770, 0o707, 0o777, 0o720, 0o702} {
		d := secretDir(t)
		p := writeSecret(t, d, 0o600, goodSecretText)
		if err := os.Chmod(d, m); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadGateSecret(p, uid()); err == nil {
			t.Errorf("parent directory mode %o accepted", m)
		}
	}
}

func TestSecretFileGroupOrOtherWritableAncestorIsRefused(t *testing.T) {
	d := secretDir(t)
	mid := filepath.Join(d, "mid")
	leaf := filepath.Join(mid, "leaf")
	if err := os.MkdirAll(leaf, 0o700); err != nil {
		t.Fatal(err)
	}
	p := writeSecret(t, leaf, 0o600, goodSecretText)
	if _, err := ReadGateSecret(p, uid()); err != nil {
		t.Fatalf("private ancestors were refused: %v", err)
	}
	for _, m := range []os.FileMode{0o770, 0o777} {
		if err := os.Chmod(mid, m); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadGateSecret(p, uid()); err == nil {
			t.Errorf("an ancestor with mode %o was accepted", m)
		}
		_ = os.Chmod(mid, 0o700)
	}
}

func TestSecretFileSizeAndShapeRefusals(t *testing.T) {
	d := secretDir(t)
	for name, content := range map[string]string{
		"empty":         "",
		"newline only":  "\n",
		"31 bytes":      strings.Repeat("a", 31),
		"too large":     strings.Repeat("a", 4097),
		"embedded NUL":  goodSecretText + "\x00x",
		"embedded line": goodSecretText + "\nsecond",
		"carriage":      goodSecretText + "\rx",
	} {
		p := writeSecret(t, d, 0o600, content)
		if _, err := ReadGateSecret(p, uid()); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := ReadGateSecret(writeSecret(t, d, 0o600, strings.Repeat("a", 32)), uid()); err != nil {
		t.Errorf("exactly 32 bytes refused: %v", err)
	}
}

func TestSecretFileNonRegularRelativeAndMissing(t *testing.T) {
	d := secretDir(t)
	if _, err := ReadGateSecret(d, uid()); err == nil {
		t.Error("a directory was accepted")
	}
	if _, err := ReadGateSecret("gate.secret", uid()); err == nil {
		t.Error("a relative path was accepted")
	}
	if _, err := ReadGateSecret(filepath.Join(d, "missing"), uid()); err == nil {
		t.Error("a missing file was accepted")
	}
	if _, err := ReadGateSecret("", uid()); err == nil {
		t.Error("an empty path was accepted")
	}
	fifo := filepath.Join(d, "fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := ReadGateSecret(fifo, uid()); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Error("a FIFO was accepted")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("reading a FIFO blocked")
	}
}

func TestSecretErrorsNeverContainTheSecret(t *testing.T) {
	d := secretDir(t)
	p := writeSecret(t, d, 0o644, goodSecretText)
	_, err := ReadGateSecret(p, uid())
	if err == nil || strings.Contains(err.Error(), goodSecretText) {
		t.Fatalf("error = %v", err)
	}
}

// fakeInfo is a stat result with an owner, for the ancestor rule that cannot be set up with chown in an unprivileged test.
type fakeInfo struct {
	mode fs.FileMode
	uid  uint32
}

func (f fakeInfo) Name() string       { return "x" }
func (f fakeInfo) Size() int64        { return 0 }
func (f fakeInfo) Mode() fs.FileMode  { return f.mode }
func (f fakeInfo) ModTime() time.Time { return time.Time{} }
func (f fakeInfo) IsDir() bool        { return f.mode.IsDir() }
func (f fakeInfo) Sys() any           { return &syscall.Stat_t{Uid: f.uid} }

func TestAncestorRuleTable(t *testing.T) {
	const svc = 1000
	dir := func(perm fs.FileMode, owner uint32, sticky bool) fakeInfo {
		m := fs.ModeDir | perm
		if sticky {
			m |= fs.ModeSticky
		}
		return fakeInfo{mode: m, uid: owner}
	}
	cases := []struct {
		name string
		info fakeInfo
		ok   bool
	}{
		{"root 755", dir(0o755, 0, false), true},
		{"service user 700", dir(0o700, svc, false), true},
		{"service user 755", dir(0o755, svc, false), true},
		{"root-owned sticky 1777 like /tmp", dir(0o777, 0, true), true},
		{"foreign owner 755", dir(0o755, 2000, false), false},
		{"foreign owner 700", dir(0o700, 2000, false), false},
		{"group writable", dir(0o775, 0, false), false},
		{"other writable", dir(0o757, svc, false), false},
		{"sticky world-writable owned by the service user", dir(0o777, svc, true), false},
		{"sticky group-writable foreign owner", dir(0o775, 2000, true), false},
		{"not a directory", fakeInfo{mode: 0o755, uid: 0}, false},
	}
	for _, c := range cases {
		stat := func(string) (fs.FileInfo, error) { return c.info, nil }
		err := checkAncestors("/a/b/c", svc, stat)
		if (err == nil) != c.ok {
			t.Errorf("%s: err = %v, want ok=%v", c.name, err, c.ok)
		}
	}
	// A failing stat anywhere refuses.
	stat := func(p string) (fs.FileInfo, error) {
		if p == "/a" {
			return nil, errors.New("denied")
		}
		return dir(0o755, 0, false), nil
	}
	if err := checkAncestors("/a/b/c", svc, stat); err == nil {
		t.Error("a stat failure on an ancestor was accepted")
	}
	// Every ancestor up to the root is visited.
	var seen []string
	stat = func(p string) (fs.FileInfo, error) { seen = append(seen, p); return dir(0o755, 0, false), nil }
	if err := checkAncestors("/a/b/c", svc, stat); err != nil {
		t.Fatal(err)
	}
	// ADR-032 S1: the shared private path chain walks from the root down; every component is still visited exactly once
	if strings.Join(seen, ",") != "/,/a,/a/b,/a/b/c" {
		t.Errorf("visited %v", seen)
	}
}

func TestSecretOpenUsesNoFollow(t *testing.T) {
	src, err := os.ReadFile("secretfile_unix.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(src), "O_NOFOLLOW") {
		t.Fatal("the secret file must be opened with O_NOFOLLOW")
	}
}
