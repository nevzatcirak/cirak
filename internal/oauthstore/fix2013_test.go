package oauthstore

import (
	"os"
	"sync"
	"testing"
	"time"
)

// #1999 P3-1: a read must not answer "not private" because another process renamed a new file in between the look at the file and the open. The hook stands for that other process.
func TestAReadThatRacesARenameReadsTheNewFileNotAnError(t *testing.T) {
	s, path, _ := newStore(t)
	_, cid, p := grantFor(t, s)
	other, err := Open(path, []string{tOwner}, WithClock(s.now))
	if err != nil {
		t.Fatal(err)
	}
	if err := other.Unlock(); err != nil { // another process wrote: s will look at the file again at its next read
		t.Fatal(err)
	}
	looks := 0
	var once sync.Once
	s.afterLook = func() {
		looks++
		once.Do(func() {
			if _, _, err := other.CreateClient([]string{tRedir}); err != nil { // renames a new file over the one just looked at
				t.Error(err)
			}
		})
	}
	if _, err := s.Lookup(p.Access); err != nil {
		t.Fatalf("a valid token failed while another process wrote: %v", err)
	}
	if looks < 2 {
		t.Errorf("%d looks: the hook did not fire inside a look, the test proves nothing", looks)
	}
	if !s.RedirectOK(cid, tRedir) {
		t.Error("the client is not there")
	}
}

// The retry is bounded: a file that is swapped every time is refused, never looped on.
func TestAReadThatKeepsRacingIsRefusedAfterAFewTries(t *testing.T) {
	s, path, _ := newStore(t)
	grantFor(t, s)
	other, _ := Open(path, []string{tOwner}, WithClock(s.now))
	_ = other.Unlock() // s now sees a changed file and looks at it
	n := 0
	s.afterLook = func() {
		n++
		_ = other.Unlock() // a new file every time
	}
	_, err := s.List()
	if err != ErrNotPrivate {
		t.Fatalf("err %v, want ErrNotPrivate after the bounded tries", err)
	}
	if n < 2 || n > 5 {
		t.Errorf("%d looks, want a few", n)
	}
}

// A file that is really not private is still refused at once (no retry hides it).
func TestARetryDoesNotHideAFileThatIsNotPrivate(t *testing.T) {
	s, path, _ := newStore(t)
	grantFor(t, s)
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, time.Now().Add(time.Hour), time.Now().Add(time.Hour)); err != nil { // the stamp changes, so the file is looked at again
		t.Fatal(err)
	}
	looks := 0
	s.afterLook = func() { looks++ }
	if _, err := s.List(); err != ErrNotPrivate {
		t.Fatalf("err %v", err)
	}
	if looks != 0 {
		t.Errorf("%d opens of a file that is plainly not private, want none (refused at the look)", looks)
	}
}
