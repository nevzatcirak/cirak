package profiles

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// ADR-038 A2 HP2 (and review #1485 P3-5): OpenSecret is the ONE reader of a secret file. It fails closed: names, the two directories, a link, a mode, an owner, a second name.

func putOne(t *testing.T, s *Store, name, value string) string {
	t.Helper()
	if _, _, err := s.PutSecret("default", name, value, false, t0.AddDate(0, 0, 40)); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(s.Dir, SecretsDir, "default", name)
}

func TestOpenSecretReturnsTheValueAndNothingElse(t *testing.T) {
	s := newStore(t)
	putOne(t, s, "tok", canary)
	rc, err := s.OpenSecret("default", "tok")
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	b, _ := io.ReadAll(rc)
	if string(b) != canary {
		t.Errorf("content %q", b)
	}
}

func TestOpenSecretRefusesWhatIsNotExactlyTheStoresOwnFile(t *testing.T) {
	notRoot(t)
	mk := func(t *testing.T) (*Store, string) {
		s := newStore(t)
		return s, putOne(t, s, "tok", canary)
	}
	cases := map[string]func(t *testing.T, s *Store, p string){
		"owner exec": func(t *testing.T, s *Store, p string) { _ = os.Chmod(p, 0o700) },
		"wide mode":  func(t *testing.T, s *Store, p string) { _ = os.Chmod(p, 0o640) },
		"world mode": func(t *testing.T, s *Store, p string) { _ = os.Chmod(p, 0o604) },
		"a link": func(t *testing.T, s *Store, p string) {
			v := filepath.Join(t.TempDir(), "v")
			_ = os.WriteFile(v, []byte("x"), 0o600)
			_ = os.Remove(p)
			_ = os.Symlink(v, p)
		},
		"a second name": func(t *testing.T, s *Store, p string) { _ = os.Link(p, filepath.Join(filepath.Dir(p), "other")) },
		"a directory":   func(t *testing.T, s *Store, p string) { _ = os.Remove(p); _ = os.Mkdir(p, 0o700) },
		"a fifo":        func(t *testing.T, s *Store, p string) { _ = os.Remove(p); _ = syscall.Mkfifo(p, 0o600) },
		"empty":         func(t *testing.T, s *Store, p string) { _ = os.Truncate(p, 0) },
		"too long": func(t *testing.T, s *Store, p string) {
			_ = os.WriteFile(p, []byte(strings.Repeat("a", MaxSecretLen+1)), 0o600)
		},
		"secrets wide": func(t *testing.T, s *Store, p string) { _ = os.Chmod(filepath.Join(s.Dir, SecretsDir), 0o755) },
		"profile wide": func(t *testing.T, s *Store, p string) { _ = os.Chmod(filepath.Dir(p), 0o770) },
		"profile link": func(t *testing.T, s *Store, p string) {
			d := filepath.Dir(p)
			o := filepath.Join(t.TempDir(), "o")
			_ = os.Rename(d, o)
			_ = os.Symlink(o, d)
		},
		"store dir wide": func(t *testing.T, s *Store, p string) { _ = os.Chmod(s.Dir, 0o755) },
	}
	for name, mod := range cases {
		s, p := mk(t)
		mod(t, s, p)
		rc, err := s.OpenSecret("default", "tok")
		if err == nil {
			rc.Close()
			t.Errorf("%s: opened", name)
			continue
		}
		if !errors.Is(err, ErrStore) || strings.Contains(err.Error(), canary) || strings.Contains(err.Error(), s.Dir) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestOpenSecretNeedsARecordAndValidNamesAndCreatesNothing(t *testing.T) {
	s := newStore(t)
	putOne(t, s, "tok", canary)
	// a file the record does not list is not a secret of the profile
	if err := os.WriteFile(filepath.Join(s.Dir, SecretsDir, "default", "stray"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.OpenSecret("default", "stray"); !errors.Is(err, ErrNoSuchSec) {
		t.Errorf("a stray file: %v", err)
	}
	if _, err := s.OpenSecret("nope", "tok"); !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrNoSuchSec) {
		t.Errorf("a missing profile: %v", err)
	}
	for _, bad := range [][2]string{{"Default", "tok"}, {"default", "../tok"}, {"default", "Tok"}, {"", "tok"}, {"default", ""}, {"../x", "tok"}} {
		if _, err := s.OpenSecret(bad[0], bad[1]); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
	// a store that does not exist yet: nothing is made
	root := t.TempDir()
	e := &Store{Dir: filepath.Join(root, "state", "profiles"), Now: s.Now}
	if _, err := e.OpenSecret("default", "tok"); err == nil {
		t.Error("opened from nothing")
	}
	if ents, _ := os.ReadDir(root); len(ents) != 0 {
		t.Errorf("a read created %v", ents)
	}
}
