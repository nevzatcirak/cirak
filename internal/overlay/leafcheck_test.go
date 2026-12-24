package overlay

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// F1667-FIX (review #1672 P1-1): the state directory of the workspace plane is not 0700, and its caller says what shape it pins (Options.LeafCheck); the owner rule and the default
// 0700 rule are unchanged.
func TestLeafCheckReplacesOnlyTheModeRule(t *testing.T) {
	mk := func(mode os.FileMode) string {
		d := filepath.Join(t.TempDir(), "o")
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(d, mode); err != nil {
			t.Fatal(err)
		}
		return d
	}
	var seen *os.File
	accept := func(f *os.File) error {
		seen = f
		st, err := f.Stat()
		if err != nil || !st.IsDir() || st.Mode().Perm() != 0o710 {
			return errors.New("not the shape")
		}
		return nil
	}
	// a 0710 directory: refused by the default rule, opened by a check that pins it
	d := mk(0o710)
	if s, err := Open(d, Options{Writer: true}); err == nil {
		s.Close()
		t.Fatal("the default rule accepted 0710")
	}
	s, err := Open(d, Options{Writer: true, LeafCheck: accept})
	if err != nil {
		t.Fatalf("a directory the check accepts: %v", err)
	}
	s.Close()
	if seen == nil {
		t.Fatal("the check was never called")
	}
	// the check decides: it refuses 0700 here, and its error is the store's
	d2 := mk(0o700)
	if s, err := Open(d2, Options{Writer: true, LeafCheck: accept}); err == nil {
		s.Close()
		t.Fatal("a directory the check refuses was opened")
	}
	// without a check the old rule holds: 0700 opens, 0770 and 0755 do not
	for mode, want := range map[os.FileMode]bool{0o700: true, 0o770: false, 0o755: false, 0o750: false} {
		dd := mk(mode)
		s, err := Open(dd, Options{Writer: true})
		if (err == nil) != want {
			t.Errorf("mode %o: opened %v, want %v (%v)", mode, err == nil, want, err)
		}
		if s != nil {
			s.Close()
		}
	}
}
