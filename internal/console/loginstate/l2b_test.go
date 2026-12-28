package loginstate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// LOGIN-L2b (task #2224), the two items L2a left: the place of the state file is checked like the gate secret's, and the hot path reads the file only when it changed.

func me() uint32 { return uint32(os.Geteuid()) }

func TestThePlaceOfTheStateFileFollowsTheGateSecretsChainRules(t *testing.T) {
	s, _ := newStore(t)
	if err := s.CheckPlace(me()); err != nil {
		t.Fatalf("a private directory, no file yet: %v", err)
	}
	if err := s.Reset(); err != nil {
		t.Fatal(err)
	}
	if err := s.CheckPlace(me()); err != nil {
		t.Fatalf("a private directory and the service user's file: %v", err)
	}
	dir := filepath.Dir(s.Path)
	if err := os.Chmod(dir, 0o775); err != nil { // the directory itself writable by the group
		t.Fatal(err)
	}
	if err := s.CheckPlace(me()); err == nil || !strings.Contains(err.Error(), "login_state_place") {
		t.Fatalf("a group-writable directory: %v", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	// an ancestor that others can write into (not sticky): a rename of the directory above is a replacement of the file
	top := t.TempDir()
	open := filepath.Join(top, "open")
	if err := os.Mkdir(open, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(open, "state"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(open, 0o777); err != nil {
		t.Fatal(err)
	}
	if err := (&Store{Path: filepath.Join(open, "state", "s.json")}).CheckPlace(me()); err == nil {
		t.Fatal("an ancestor open to others was accepted")
	}
	os.Chmod(open, 0o700)
}

func TestThePlaceRefusesALinkAFileThatIsNotTheirsARelativePathAndAMissingDirectory(t *testing.T) {
	s, _ := newStore(t)
	dir := filepath.Dir(s.Path)
	if err := os.Symlink(filepath.Join(dir, "elsewhere"), s.Path); err != nil {
		t.Fatal(err)
	}
	if err := s.CheckPlace(me()); err == nil {
		t.Fatal("the state file is a link")
	}
	os.Remove(s.Path)
	if err := os.Mkdir(s.Path, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := s.CheckPlace(me()); err == nil {
		t.Fatal("the state file is a directory")
	}
	os.Remove(s.Path)
	if err := (&Store{Path: "relative/state.json"}).CheckPlace(me()); err == nil {
		t.Fatal("a relative path")
	}
	if err := (&Store{Path: filepath.Join(dir, "nothere", "s.json")}).CheckPlace(me()); err == nil {
		t.Fatal("a directory that does not exist")
	}
	if err := s.Reset(); err != nil {
		t.Fatal(err)
	}
	if err := s.CheckPlace(me() + 1); err == nil { // another service user: nothing here is theirs
		t.Fatal("a file and a directory of another user were accepted")
	}
	if err := (*Store)(nil).CheckPlace(me()); err != ErrNoStateFile {
		t.Fatalf("nil store: %v", err)
	}
}

func TestTheCachedReadReadsTheFileOnlyWhenItChangedAndSeesAResetAtOnce(t *testing.T) {
	s, _ := newStore(t)
	other := &Store{Path: s.Path, Now: s.Now}
	st := set(dig1, "alice")
	if err := other.Test(st, "alice"); err != nil {
		t.Fatal(err)
	}
	if err := other.On(st); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 50; i++ {
		r, err := s.ReadCached()
		if err != nil || !SignIn(r, st) {
			t.Fatalf("%d: %+v %v", i, r, err)
		}
	}
	if n := s.reads.Load(); n != 1 {
		t.Fatalf("50 requests read the file %d times", n)
	}
	if err := other.Reset(); err != nil { // another process: a new file, a new inode
		t.Fatal(err)
	}
	r, err := s.ReadCached()
	if err != nil || SignIn(r, st) || !r.Forced {
		t.Fatalf("the cache answered from before the reset: %+v %v", r, err)
	}
	if n := s.reads.Load(); n != 2 {
		t.Fatalf("reads after the reset: %d", n)
	}
}

func TestTheCachedReadNeverCachesAnErrorAndAMissingFileIsDraft(t *testing.T) {
	s, _ := newStore(t)
	r, err := s.ReadCached()
	if err != nil || r.State != Draft {
		t.Fatalf("missing: %+v %v", r, err)
	}
	if err := os.WriteFile(s.Path, []byte("garbage"), 0o600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := s.ReadCached(); err != ErrBadState {
			t.Fatalf("garbage: %v", err)
		}
	}
	if n := s.reads.Load(); n != 2 {
		t.Fatalf("an error was cached: %d reads", n)
	}
	other := &Store{Path: s.Path, Now: s.Now}
	if err := other.Reset(); err != nil {
		t.Fatal(err)
	}
	if r, err := s.ReadCached(); err != nil || !r.Forced {
		t.Fatalf("after the file was repaired: %+v %v", r, err)
	}
	os.Remove(s.Path) // a deleted file is draft, never the old record
	if r, err := s.ReadCached(); err != nil || r.State != Draft || r.Forced {
		t.Fatalf("deleted: %+v %v", r, err)
	}
}

func TestACachedFileThatBecameALinkOrLooseIsNotServedFromMemory(t *testing.T) {
	s, _ := newStore(t)
	if err := s.Reset(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReadCached(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(s.Path, 0o644); err != nil { // same inode, same size, new mode: the stamp does not change, Read would refuse it
		t.Fatal(err)
	}
	if _, err := s.ReadCached(); err == nil {
		t.Fatal("a file that others can read is served from the cache")
	}
}
