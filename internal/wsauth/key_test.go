//go:build unix

package wsauth

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/security"
)

func keyDir(t *testing.T) string {
	t.Helper()
	d := filepath.Join(t.TempDir(), "k")
	if err := os.Mkdir(d, 0o700); err != nil {
		t.Fatal(err)
	}
	// the test's own directory above it: t.TempDir makes it with the umask of whoever runs the test, and the key file's rule wants no ancestor writable by group or others
	if err := os.Chmod(filepath.Dir(d), 0o700); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestTheKeyFileIsReadLikeTheGateSecret(t *testing.T) {
	uid := uint32(os.Getuid())
	d := keyDir(t)
	write := func(name string, b []byte, mode os.FileMode) string {
		p := filepath.Join(d, name)
		if err := os.WriteFile(p, b, mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
		return p
	}
	k := bytes.Repeat([]byte("0123456789abcdef"), 4)
	got, err := LoadKey(write("good", k, 0o600), uid)
	if err != nil || !bytes.Equal(got, k) {
		t.Fatalf("the good key: %v", err)
	}
	if got, err := LoadKey(write("nl", append(append([]byte(nil), k...), '\n'), 0o600), uid); err != nil || !bytes.Equal(got, k) {
		t.Errorf("one trailing newline is dropped: %v %q", err, got)
	}
	if got, err := LoadKey(write("exact", k[:32], 0o600), uid); err != nil || len(got) != 32 {
		t.Errorf("32 bytes: %v", err)
	}
	bad := map[string]string{
		"mode 0644":      write("m644", k, 0o644),
		"mode 0640":      write("m640", k, 0o640),
		"mode 0400":      write("m400", k, 0o400),
		"mode 0700":      write("m700", k, 0o700),
		"31 bytes":       write("short", k[:31], 0o600),
		"31 and newline": write("shortnl", append(append([]byte(nil), k[:31]...), '\n'), 0o600),
		"empty":          write("empty", nil, 0o600),
		"too long":       write("long", bytes.Repeat([]byte("a"), 4098), 0o600),
		"a directory":    d,
		"missing":        filepath.Join(d, "missing"),
		"relative":       "k/good",
		"unclean":        d + "/../k/good",
	}
	for name, p := range bad {
		if _, err := LoadKey(p, uid); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// a link as the last component, a file of another owner, a group-writable ancestor
	link := filepath.Join(d, "link")
	if err := os.Symlink(filepath.Join(d, "good"), link); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadKey(link, uid); err == nil {
		t.Error("a symbolic link was accepted")
	}
	if _, err := LoadKey(filepath.Join(d, "good"), uid+1); err == nil {
		t.Error("a file of another user was accepted")
	}
	// the owner of the file, checked on its own (the chain of ancestors is what refuses another service user first, so it is stood aside here)
	real := ancestorCheck
	ancestorCheck = func(string, int, security.ChainOptions) ([]security.ChainIssue, bool, error) { return nil, true, nil }
	_, errOwner := LoadKey(filepath.Join(d, "good"), uid+1)
	ancestorCheck = real
	if errOwner == nil || !strings.Contains(errOwner.Error(), "owned by the service user") {
		t.Errorf("a key file of another owner: %v", errOwner)
	}
	if err := os.Chmod(d, 0o770); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadKey(filepath.Join(d, "good"), uid); err == nil {
		t.Error("a group-writable directory was accepted")
	}
	_ = os.Chmod(d, 0o700)
	// no path and no byte of the file in an error
	_, err = LoadKey(filepath.Join(d, "m644"), uid)
	if err == nil || strings.Contains(err.Error(), d) || strings.Contains(err.Error(), "0123456789") {
		t.Errorf("the error names the path or the key: %v", err)
	}
}
