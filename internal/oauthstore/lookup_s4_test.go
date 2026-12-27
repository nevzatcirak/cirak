package oauthstore

import (
	"os"
	"testing"
	"time"
)

// ADR-039 S4: the read path of /mcp does not wait behind a rotation's disk write (S1 held one mutex over both).
func TestALookupDoesNotWaitBehindARotationsWrite(t *testing.T) {
	s, _, _ := newStore(t)
	_, _, p := grantFor(t, s)
	_, _, q := grantFor(t, s)
	answered := make(chan error, 1)
	var took time.Duration
	s.beforeCommit = func() { // inside the write, under the store's lock, the file not yet replaced
		go func() {
			t0 := time.Now()
			_, err := s.Lookup(q.Access)
			took = time.Since(t0)
			answered <- err
		}()
		select {
		case <-answered:
		case <-time.After(2 * time.Second):
			took = 2 * time.Second
		}
	}
	if _, _, err := s.Rotate(p.Refresh); err != nil {
		t.Fatal(err)
	}
	s.beforeCommit = nil
	if took >= time.Second {
		t.Fatalf("a lookup waited %v behind a rotation's write", took)
	}
	if _, err := s.Lookup(q.Access); err != nil {
		t.Fatalf("lookup after the write: %v", err)
	}
	// the rotated pair is the one the file holds now
	if _, err := s.Lookup(p.Access); err != nil {
		t.Logf("the first access token after its own rotation: %v", err)
	}
}

// A lookup never answers from a file that is not private any more, and a deleted file is an empty store (nothing is accepted).
func TestALookupFailsClosedOnAFileThatStoppedBeingPrivateOrIsGone(t *testing.T) {
	s, path, _ := newStore(t)
	_, _, p := grantFor(t, s)
	if err := chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Lookup(p.Access); err != ErrNotPrivate {
		t.Errorf("a file made readable: %v", err)
	}
	if err := chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Lookup(p.Access); err != nil {
		t.Errorf("private again: %v", err)
	}
	if err := removeFile(path); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Lookup(p.Access); err != ErrUnknown {
		t.Errorf("a deleted file: %v, want ErrUnknown", err)
	}
}

// The refusal of a known, expired token carries the grant's id (for the audit) and nothing else of the token; a revoked grant keeps no access token, so its token is unknown.
func TestARefusedKnownTokenNamesTheGrantForTheAudit(t *testing.T) {
	s, _, c := newStore(t)
	id, _, p := grantFor(t, s)
	c.t = c.t.Add(AccessLife + time.Second)
	gi, err := s.Lookup(p.Access)
	if err != ErrExpired || gi.ID != id {
		t.Errorf("expired: %+v %v", gi, err)
	}
	if err := s.Revoke(id); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Lookup(p.Access); err == nil {
		t.Errorf("a revoked grant's token is accepted")
	}
}

func chmod(p string, m os.FileMode) error { return os.Chmod(p, m) }
func removeFile(p string) error           { return os.Remove(p) }

// The file is already replaced and the commit in memory not yet made (the rename is done, the directory is being synced): a lookup that finds the file changed still does not wait for the write.
func TestALookupDoesNotWaitWhileTheRenamedFileIsBeingSynced(t *testing.T) {
	s, _, _ := newStore(t)
	_, _, p := grantFor(t, s)
	_, _, q := grantFor(t, s)
	real := s.syncDir
	var took time.Duration
	s.syncDir = func(dir string) error {
		answered := make(chan struct{})
		go func() {
			t0 := time.Now()
			_, _ = s.Lookup(q.Access)
			took = time.Since(t0)
			close(answered)
		}()
		select {
		case <-answered:
		case <-time.After(2 * time.Second):
			took = 2 * time.Second
		}
		return real(dir)
	}
	if _, _, err := s.Rotate(p.Refresh); err != nil {
		t.Fatal(err)
	}
	if took >= time.Second {
		t.Fatalf("a lookup waited %v behind the write", took)
	}
}

// A grant that reached its absolute end stops its access tokens, whatever time they have left (a rotation near the end hands out a token of a full hour).
func TestAnAccessTokenOfAGrantPastItsAbsoluteEndIsRefused(t *testing.T) {
	s, _, c := newStore(t)
	_, _, p := grantFor(t, s)
	refresh := p.Refresh
	var q Pair
	for i := 0; i < 3; i++ { // a rotation at least every idle period keeps the grant alive until its absolute end
		c.t = c.t.Add(29 * 24 * time.Hour)
		var err error
		if _, q, err = s.Rotate(refresh); err != nil {
			t.Fatal(err)
		}
		refresh = q.Refresh
	}
	c.t = c.t.Add(AbsoluteLife - 87*24*time.Hour - 10*time.Minute)
	_, q, err := s.Rotate(refresh)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Lookup(q.Access); err != nil {
		t.Fatalf("before the end: %v", err)
	}
	c.t = c.t.Add(11 * time.Minute)
	if _, err := s.Lookup(q.Access); err != ErrExpired {
		t.Errorf("after the grant's absolute end: %v, want ErrExpired", err)
	}
}
