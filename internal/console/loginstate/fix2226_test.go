package loginstate

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// FIX-2226 (task #2236): the P2 of reviews #2231 and #2233 (a link in the directory chain was resolved away before it was looked at) and the P3 of #2231.

func TestALinkInTheDirectoryChainIsRefusedWhereverItLives(t *testing.T) {
	top := t.TempDir()
	real := filepath.Join(top, "safe")
	if err := os.Mkdir(real, 0o700); err != nil {
		t.Fatal(err)
	}
	// a link that lives in a world-writable directory
	open := filepath.Join(top, "open")
	os.Mkdir(open, 0o700)
	if err := os.Symlink(real, filepath.Join(open, "lnk")); err != nil {
		t.Fatal(err)
	}
	os.Chmod(open, 0o777)
	defer os.Chmod(open, 0o700)
	if err := (&Store{Path: filepath.Join(open, "lnk", "s.json")}).CheckPlace(me()); err == nil {
		t.Fatal("a link in a world-writable directory passed")
	}
	// a link that lives in a private directory: still refused (a link that is not root's is never followed)
	priv := filepath.Join(top, "priv")
	os.Mkdir(priv, 0o700)
	if err := os.Symlink(real, filepath.Join(priv, "lnk")); err != nil {
		t.Fatal(err)
	}
	err := (&Store{Path: filepath.Join(priv, "lnk", "s.json")}).CheckPlace(me())
	if err == nil || !strings.Contains(err.Error(), "link") {
		t.Fatalf("a link in a private directory: %v", err)
	}
	// the relative path through a link is refused as relative, and an unclean one too
	cwd, _ := os.Getwd()
	defer os.Chdir(cwd)
	os.Chdir(priv)
	if err := (&Store{Path: "lnk/s.json"}).CheckPlace(me()); err == nil {
		t.Fatal("a relative path through a link passed")
	}
	if err := (&Store{Path: real + "/../safe/s.json"}).CheckPlace(me()); err == nil {
		t.Fatal("an unclean path passed")
	}
}

func TestAMissingDirectoryHasItsOwnWords(t *testing.T) {
	s, _ := newStore(t)
	err := (&Store{Path: filepath.Join(filepath.Dir(s.Path), "nothere", "s.json")}).CheckPlace(me())
	if err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("%v", err)
	}
}

func TestAFifoAtTheStatePathNeverBlocksTheReads(t *testing.T) {
	s, _ := newStore(t)
	if err := syscall.Mkfifo(s.Path, 0o600); err != nil {
		t.Skip("no fifo here")
	}
	done := make(chan error, 2)
	go func() { _, err := s.ReadCached(); done <- err }()
	go func() { _, err := s.Read(); done <- err }()
	for i := 0; i < 2; i++ {
		select {
		case err := <-done:
			if err != ErrBadState {
				t.Fatalf("%v", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("a FIFO at the state path blocks the read")
		}
	}
	if err := s.CheckPlace(me()); err == nil {
		t.Fatal("a FIFO passed the place check")
	}
}

func TestAnInPlaceEditWithTheOldTimeBackIsSeenBecauseTheStampHasTheChangeTime(t *testing.T) {
	s, _ := newStore(t)
	if err := s.Reset(); err != nil {
		t.Fatal(err)
	}
	r1, err := s.ReadCached()
	if err != nil || !r1.Forced {
		t.Fatal(err)
	}
	fi, _ := os.Stat(s.Path)
	b, _ := os.ReadFile(s.Path)
	nb := []byte(strings.Repeat("x", len(b)))               // same size, same inode
	if err := os.WriteFile(s.Path, nb, 0o600); err != nil { // in place: same inode
		t.Fatal(err)
	}
	if err := os.Chtimes(s.Path, fi.ModTime(), fi.ModTime()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReadCached(); err == nil {
		t.Fatal("an in-place edit with the old time put back was served from the cache")
	}
}

func TestTheCachedReadChecksThePlaceAgainWhenTheFileChangedAndFailsClosed(t *testing.T) {
	s, _ := newStore(t)
	uid := me()
	s.Place = &uid
	if err := s.Reset(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReadCached(); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(s.Path)
	os.Chmod(dir, 0o777)
	defer os.Chmod(dir, 0o700)
	if err := s.Reset(); err != nil { // the file changes (a new inode): the place is looked at again
		t.Fatal(err)
	}
	if _, err := s.ReadCached(); err != ErrBadState {
		t.Fatalf("a directory that became writable was not noticed when the file changed: %v", err)
	}
	os.Chmod(dir, 0o700)
	if _, err := s.ReadCached(); err != nil {
		t.Fatalf("after it was fixed: %v", err)
	}
}
