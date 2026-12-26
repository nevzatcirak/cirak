package oauthstore

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// FIX-1985 P2-1 (review #1990): a revoke by another process that lands between a write's temporary file and its rename must not be lost. The second store stands for `cirak oauth revoke`.
// With the inter-process lock the revoke waits until the rotation's write is complete and then applies to the new file; without it the rename overwrites the revoke.
func TestARevokeLandingInsideARotationsWriteIsNotLost(t *testing.T) {
	s, path, c := newStore(t)
	id, _, p := grantFor(t, s)
	other, err := Open(path, []string{tOwner}, WithClock(c.now))
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	finishedInside := false
	s.beforeCommit = func() {
		go func() { done <- other.Revoke(id) }()
		select {
		case <-done:
			finishedInside = true
			done <- nil
		case <-time.After(300 * time.Millisecond):
		}
	}
	if _, _, err := s.Rotate(p.Refresh); err != nil {
		t.Fatal(err)
	}
	s.beforeCommit = nil
	if err := <-done; err != nil {
		t.Fatalf("the revoke: %v", err)
	}
	if finishedInside {
		t.Errorf("the revoke wrote inside the rotation's write: there is no lock between the two processes")
	}
	fresh, err := Open(path, []string{tOwner}, WithClock(c.now))
	if err != nil {
		t.Fatal(err)
	}
	gs, _ := fresh.List()
	if len(gs) != 1 || !gs[0].Revoked {
		t.Fatalf("the revoke was lost: %+v", gs)
	}
	if _, err := s.Lookup(p.Access); err == nil {
		t.Errorf("the running store still accepts the revoked grant")
	}
}

// Many processes (stores of one file) changing it at once: every change is in the file at the end.
func TestStoresOfOneFileDoNotLoseEachOthersWrites(t *testing.T) {
	s, path, c := newStore(t)
	const n = 3
	if _, _, err := s.CreateClient([]string{tRedir}); err != nil {
		t.Fatal(err)
	}
	cid, _, _ := s.CreateClient([]string{tRedir})
	var gids []string
	for i := 0; i < MaxGrantsPerOwner; i++ {
		id, _, err := s.NewGrant(tOwner, cid, tRedir, tRes)
		if err != nil {
			t.Fatal(err)
		}
		gids = append(gids, id)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 2*n+3)
	for i := 0; i < len(gids); i++ {
		o, err := Open(path, []string{tOwner}, WithClock(c.now))
		if err != nil {
			t.Fatal(err)
		}
		wg.Add(1)
		go func(id string) { defer wg.Done(); errs <- o.Revoke(id) }(gids[i])
	}
	for i := 0; i < 3; i++ {
		o, err := Open(path, []string{tOwner}, WithClock(c.now))
		if err != nil {
			t.Fatal(err)
		}
		wg.Add(1)
		go func() { defer wg.Done(); _, _, err := o.CreateClient([]string{tRedir}); errs <- err }()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Errorf("a concurrent change: %v", err)
		}
	}
	fresh, err := Open(path, []string{tOwner}, WithClock(c.now))
	if err != nil {
		t.Fatal(err)
	}
	gs, _ := fresh.List()
	for _, g := range gs {
		if !g.Revoked {
			t.Errorf("grant %s was revoked by one store and is live in the file: a write was lost", g.ID)
		}
	}
	if len(fresh.data.Clients) != 5 {
		t.Errorf("clients in the file: %d, want 5 (two made before and three concurrently)", len(fresh.data.Clients))
	}
}

// FIX-1985 P2-2: the operator who deletes the store file to cut everything off must cut it off: the running store reads a file that was there and is gone as an EMPTY store, never as its old memory.
func TestARemovedStoreFileIsAnEmptyStoreNotTheOldMemory(t *testing.T) {
	s, path, _ := newStore(t)
	_, cid, p := grantFor(t, s)
	if _, err := s.Lookup(p.Access); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Lookup(p.Access); err == nil {
		t.Errorf("the access token still works after the store file was removed")
	}
	if _, _, err := s.Rotate(p.Refresh); err == nil {
		t.Errorf("the refresh token still works after the store file was removed")
	}
	if s.ClientSecretOK(cid, "anything") {
		t.Errorf("a client of the removed file is still known")
	}
	// a write after the removal starts from the empty store: nothing of the old file comes back
	if _, _, err := s.CreateClient([]string{tRedir}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Lookup(p.Access); err == nil {
		t.Errorf("the removed grant came back with the next write")
	}
}

// FIX-1985 P2-3: revoked and expired grants do not fill the store. One live grant at a time, made and revoked over and over, is possible for ever.
func TestDeadGrantsDoNotFillTheStore(t *testing.T) {
	s, _, c := newStore(t)
	cid, _, _ := s.CreateClient([]string{tRedir})
	for i := 0; i < 3*maxGrants; i++ {
		id, _, err := s.NewGrant(tOwner, cid, tRedir, tRes)
		if err != nil {
			t.Fatalf("grant %d of one live at a time: %v", i, err)
		}
		if err := s.Revoke(id); err != nil {
			t.Fatal(err)
		}
		c.t = c.t.Add(time.Minute)
	}
	if n := len(s.data.Grants); n > 16 {
		t.Errorf("%d dead records kept, the bound is %d", n, 16)
	}
	// expired ones go too, and a tombstone is not kept past its age
	g, _, err := s.NewGrant(tOwner, cid, tRedir, tRes)
	if err != nil {
		t.Fatal(err)
	}
	c.t = c.t.Add(AbsoluteLife + (7 * 24 * time.Hour) + time.Hour)
	if _, _, err := s.NewGrant(tOwner, cid, tRedir, tRes); err != nil {
		t.Fatal(err)
	}
	for _, r := range s.data.Grants {
		if r.ID == g {
			t.Errorf("a grant expired for longer than the tombstone life is still in the store")
		}
	}
}

func TestRedirectsAreValidatedWhenAClientIsRegistered(t *testing.T) {
	s, _, _ := newStore(t)
	for _, bad := range [][]string{
		{"claude.ai/cb"}, {"/cb"}, {"ftp://claude.ai/cb"}, {"http://claude.ai/cb"}, {"https://claude.ai/cb#frag"}, {"https://user:pw@claude.ai/cb"},
		{"https://claude.ai/cb", "https://claude.ai/cb"}, {"https:///cb"}, {"javascript:alert(1)"}, {"mailto:a@b.c"}, nil, {""},
	} {
		if _, _, err := s.CreateClient(bad); !errors.Is(err, ErrBadRedirect) {
			t.Errorf("%q registered: %v", bad, err)
		}
	}
	for _, ok := range [][]string{{"https://claude.ai/api/mcp/auth_callback"}, {"http://127.0.0.1:8080/cb"}, {"http://localhost/cb"}, {"http://[::1]:9/cb"}} {
		if _, _, err := s.CreateClient(ok); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
		if len(s.data.Clients) >= maxClients { // make room: a registration test, not the client limit's
			_ = s.mutate(func(d *fileData, _ time.Time) (bool, error) { d.Clients = nil; return true, nil })
		}
	}
}

func TestADeletedClientAndItsGrantsStopWorkingAtOnce(t *testing.T) {
	s, _, _ := newStore(t)
	cid, secret, _ := s.CreateClient([]string{tRedir})
	_, p, err := s.NewGrant(tOwner, cid, tRedir, tRes)
	if err != nil {
		t.Fatal(err)
	}
	other, _, _ := s.CreateClient([]string{tRedir})
	_, q, err := s.NewGrant(tOwner, other, tRedir, tRes)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteClient(cid); err != nil {
		t.Fatal(err)
	}
	if s.ClientSecretOK(cid, secret) {
		t.Errorf("the secret of a deleted client is still accepted")
	}
	if _, err := s.Lookup(p.Access); err == nil {
		t.Errorf("a grant of a deleted client still works")
	}
	if _, _, err := s.Rotate(p.Refresh); err == nil {
		t.Errorf("a grant of a deleted client still rotates")
	}
	if _, err := s.Lookup(q.Access); err != nil {
		t.Errorf("a grant of another client was touched: %v", err)
	}
	if err := s.DeleteClient(cid); !errors.Is(err, ErrUnknown) {
		t.Errorf("a second delete: %v", err)
	}
}

// Clients do not fill the store for good either: with the limit reached the error says what to do, and a delete frees the place.
func TestTheClientLimitSaysWhatToDo(t *testing.T) {
	s, _, _ := newStore(t)
	var first string
	for i := 0; i < maxClients; i++ {
		id, _, err := s.CreateClient([]string{tRedir})
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = id
		}
	}
	if _, _, err := s.CreateClient([]string{tRedir}); !errors.Is(err, ErrFull) || !strings.Contains(err.Error(), "--delete") {
		t.Fatalf("the ninth client: %v", err)
	}
	if err := s.DeleteClient(first); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.CreateClient([]string{tRedir}); err != nil {
		t.Errorf("after a delete: %v", err)
	}
}

// The grant limit of an owner keeps its own sentence; the store's limit has another.
func TestTheTwoLimitsAreToldApart(t *testing.T) {
	s, _, _ := newStore(t)
	cid, _, _ := s.CreateClient([]string{tRedir})
	for i := 0; i < MaxGrantsPerOwner; i++ {
		if _, _, err := s.NewGrant(tOwner, cid, tRedir, tRes); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := s.NewGrant(tOwner, cid, tRedir, tRes); !errors.Is(err, ErrTooMany) || errors.Is(err, ErrFull) {
		t.Errorf("a fourth live grant: %v", err)
	}
}

// Only the most recently dead are kept, and none of them counts against a limit.
func TestOnlyTheLatestDeadGrantsAreKept(t *testing.T) {
	s, _, c := newStore(t)
	cid, _, _ := s.CreateClient([]string{tRedir})
	for i := 0; i < TombstoneCount+5; i++ {
		id, _, err := s.NewGrant(tOwner, cid, tRedir, tRes)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Revoke(id); err != nil {
			t.Fatal(err)
		}
		c.t = c.t.Add(time.Minute)
	}
	if n := len(s.data.Grants); n != TombstoneCount {
		t.Errorf("%d dead records kept, want exactly %d", n, TombstoneCount)
	}
}

// A failed directory fsync is reported, memory is not committed, and the next call reads the file that is now there.
func TestAFailedDirectorySyncIsReportedAndTheFileIsReread(t *testing.T) {
	s, _, _ := newStore(t)
	boom := errors.New("sync failed")
	s.syncDir = func(string) error { return boom }
	if _, _, err := s.CreateClient([]string{tRedir}); !errors.Is(err, boom) {
		t.Fatalf("the error of the sync: %v", err)
	}
	s.syncDir = fsyncDir
	if _, _, err := s.CreateClient([]string{tRedir}); err != nil {
		t.Fatal(err)
	}
	if n := len(s.data.Clients); n != 2 {
		t.Errorf("clients after a reported failure and a retry: %d, want 2 (the renamed file counts)", n)
	}
}

// A hand-edited file whose idle expiry is past its absolute expiry is refused.
func TestAnIdleExpiryPastTheAbsoluteOneIsRefused(t *testing.T) {
	s, path, c := newStore(t)
	grantFor(t, s)
	b, _ := os.ReadFile(path)
	var d fileData
	if err := json.Unmarshal(b, &d); err != nil {
		t.Fatal(err)
	}
	d.Grants[0].IdleExpires = d.Grants[0].AbsExpires.Add(time.Hour)
	b, _ = json.Marshal(d)
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(path, []string{tOwner}, WithClock(c.now)); !errors.Is(err, ErrCorrupt) {
		t.Errorf("idle past absolute: %v", err)
	}
}

// The wait for the inter-process lock is bounded: a process that holds it for good gives ErrBusy, not a hang.
func TestAHeldLockEndsInBusyNotAHang(t *testing.T) {
	s, path, _ := newStore(t)
	unlock, err := lockFile(path+".lock", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	start := time.Now()
	done := make(chan error, 1)
	go func() { _, _, err := s.CreateClient([]string{tRedir}); done <- err }()
	select {
	case err := <-done:
		if !errors.Is(err, ErrBusy) || time.Since(start) < lockWait-time.Second {
			t.Errorf("a held lock: %v after %v", err, time.Since(start))
		}
	case <-time.After(lockWait + 5*time.Second):
		t.Fatal("the write hangs on a held lock")
	}
}

// The lock file is private too, and a link in its place is refused.
func TestTheLockFileIsPrivateAndNotALink(t *testing.T) {
	s, path, _ := newStore(t)
	if _, _, err := s.CreateClient([]string{tRedir}); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Lstat(path + ".lock")
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("lock file: %v %v", fi, err)
	}
	if err := os.Remove(path + ".lock"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path, path+".lock"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.CreateClient([]string{tRedir}); !errors.Is(err, ErrNotPrivate) {
		t.Errorf("a link as the lock file: %v", err)
	}
}

// The record (ADR-039 S1) states the bounds the code keeps and the limits it hands on.
func TestTheADRRecordsTheBoundsOfS1(t *testing.T) {
	b, err := os.ReadFile("../../docs/adr/ADR-039-connector-oauth.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"flock", "<store>.lock", "A removed file is an empty store", "7 days", "16 most", "client --delete", "no unauthenticated path may call `Pairing.Issue`", "replayed old refresh token revokes the grant"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("ADR-039 does not say %q", want)
		}
	}
	if TombstoneLife != 7*24*time.Hour || TombstoneCount != 16 {
		t.Errorf("the code's bounds are not the record's: %v %d", TombstoneLife, TombstoneCount)
	}
}

// The map of pairing codes has a sweep: a code past its life is gone when the next one is issued (FIX-1985 P3-3).
func TestExpiredPairingCodesAreSweptWhenAnotherIsIssued(t *testing.T) {
	c := &clock{t: time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)}
	p := NewPairing(c.now)
	for i := 0; i < 20; i++ {
		p.Issue("req"+strings.Repeat("x", i), "ABCDEFGHJK")
	}
	c.t = c.t.Add(CodeLife + time.Second)
	p.Issue("fresh", "ABCDEFGHJK")
	if n := len(p.codes); n != 1 {
		t.Errorf("%d codes held after the sweep, want 1", n)
	}
}
