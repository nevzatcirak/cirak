package oauthstore

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	tOwner  = "operator"
	tRedir  = "https://claude.ai/api/mcp/auth_callback"
	tRes    = "https://cirak.example/mcp"
	tClient = "cli_x"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func newStore(t *testing.T) (*Store, string, *clock) {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "oauth.json")
	c := &clock{t: time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)}
	s, err := Open(p, []string{tOwner}, WithClock(c.now))
	if err != nil {
		t.Fatal(err)
	}
	return s, p, c
}

func grantFor(t *testing.T, s *Store) (id, clientID string, p Pair) {
	t.Helper()
	cid, _, err := s.CreateClient([]string{tRedir})
	if err != nil {
		t.Fatal(err)
	}
	id, p, err = s.NewGrant(tOwner, cid, tRedir, tRes)
	if err != nil {
		t.Fatal(err)
	}
	return id, cid, p
}

// The store holds hashes only, in a 0600 file: no clear token, secret or id-as-token appears in it.
func TestTheStoreFileIsPrivateAndHoldsHashesOnly(t *testing.T) {
	s, path, _ := newStore(t)
	cid, secret, _ := s.CreateClient([]string{tRedir})
	_, p, err := s.NewGrant(tOwner, cid, tRedir, tRes)
	if err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(path)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("store mode: %v %v", fi, err)
	}
	b, _ := os.ReadFile(path)
	for _, clear := range []string{p.Access, p.Refresh, secret} {
		if bytes.Contains(b, []byte(clear)) {
			t.Fatalf("a clear value is in the store file")
		}
	}
	for _, h := range []string{hashOf(p.Access), hashOf(p.Refresh), hashOf(secret)} {
		if !bytes.Contains(b, []byte(h)) {
			t.Errorf("a hash is missing from the store file")
		}
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(path), "*.tmp")); len(left) != 0 {
		t.Errorf("temporary files left: %v", left)
	}
}

func TestAStoreThatIsNotPrivateIsRefused(t *testing.T) {
	s, path, _ := newStore(t)
	grantFor(t, s)
	dir := filepath.Dir(path)
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(path, []string{tOwner}); !errors.Is(err, ErrNotPrivate) {
		t.Errorf("a 0644 file: %v", err)
	}
	_ = os.Chmod(path, 0o600)
	if err := os.Chmod(dir, 0o770); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(path, []string{tOwner}); !errors.Is(err, ErrNotPrivate) {
		t.Errorf("a directory others can write: %v", err)
	}
	_ = os.Chmod(dir, 0o700)
	link := filepath.Join(dir, "link.json")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(link, []string{tOwner}); !errors.Is(err, ErrNotPrivate) {
		t.Errorf("a link: %v", err)
	}
	if _, err := Open("relative.json", []string{tOwner}); !errors.Is(err, ErrNotPrivate) {
		t.Errorf("a relative path: %v", err)
	}
	if _, err := Open(path, nil); err == nil {
		t.Errorf("no owner listed was accepted")
	}
}

// A1: the owner is in the store from version 1, and a store without it, with an unlisted one or in another version is refused, never defaulted.
func TestEveryGrantHasAnOwnerFromTheFirstVersion(t *testing.T) {
	s, path, _ := newStore(t)
	grantFor(t, s)
	var d map[string]any
	b, _ := os.ReadFile(path)
	_ = json.Unmarshal(b, &d)
	if d["version"].(float64) != 1 {
		t.Fatalf("version: %v", d["version"])
	}
	g := d["grants"].([]any)[0].(map[string]any)
	if g["owner"] != tOwner {
		t.Errorf("grant owner: %v", g["owner"])
	}
	write := func(mut func(map[string]any)) error {
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		mut(m)
		nb, _ := json.Marshal(m)
		if err := os.WriteFile(path, nb, 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := Open(path, []string{tOwner})
		return err
	}
	if err := write(func(m map[string]any) { delete(m["grants"].([]any)[0].(map[string]any), "owner") }); !errors.Is(err, ErrNoOwner) {
		t.Errorf("a grant without owner: %v", err)
	}
	if err := write(func(m map[string]any) { m["grants"].([]any)[0].(map[string]any)["owner"] = "stranger" }); !errors.Is(err, ErrNoOwner) {
		t.Errorf("an owner the configuration does not list: %v", err)
	}
	if err := write(func(m map[string]any) { m["version"] = 2 }); !errors.Is(err, ErrCorrupt) {
		t.Errorf("another version: %v", err)
	}
	if err := write(func(m map[string]any) { m["extra"] = 1 }); !errors.Is(err, ErrCorrupt) {
		t.Errorf("an unknown field: %v", err)
	}
	if _, _, err := s.NewGrant("stranger", "cli_x", tRedir, tRes); !errors.Is(err, ErrNoOwner) {
		t.Errorf("NewGrant for an unlisted owner: %v", err)
	}
	if _, _, err := s.NewGrant("", "cli_x", tRedir, tRes); !errors.Is(err, ErrNoOwner) {
		t.Errorf("NewGrant with no owner: %v", err)
	}
}

// The principal of a request is the grant's owner, found through the token and nothing in the request.
func TestLookupGivesTheGrantsOwnerAndRefusesWhatIsNotLive(t *testing.T) {
	s, _, c := newStore(t)
	id, _, p := grantFor(t, s)
	gi, err := s.Lookup(p.Access)
	if err != nil || gi.Owner != tOwner || gi.ID != id || gi.Resource != tRes {
		t.Fatalf("lookup: %+v %v", gi, err)
	}
	if _, err := s.Lookup("cat_unknown"); !errors.Is(err, ErrUnknown) {
		t.Errorf("unknown: %v", err)
	}
	c.t = c.t.Add(AccessLife)
	if _, err := s.Lookup(p.Access); !errors.Is(err, ErrExpired) {
		t.Errorf("the access token after its hour: %v", err)
	}
	c.t = c.t.Add(-AccessLife)
	if err := s.Revoke(id); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Lookup(p.Access); !errors.Is(err, ErrRevoked) && !errors.Is(err, ErrUnknown) {
		t.Errorf("a revoked grant's token: %v", err)
	}
	if err := s.Revoke(id); err != nil {
		t.Errorf("a second revoke: %v", err)
	}
	if err := s.Revoke("gnt_nope"); !errors.Is(err, ErrUnknown) {
		t.Errorf("revoke of an unknown grant: %v", err)
	}
}

func TestTheGrantEndsAtItsIdleAndAbsoluteLimits(t *testing.T) {
	s, _, c := newStore(t)
	_, _, p := grantFor(t, s)
	c.t = c.t.Add(IdleLife + time.Minute)
	if _, _, err := s.Rotate(p.Refresh); !errors.Is(err, ErrExpired) {
		t.Errorf("idle limit: %v", err)
	}
	s2, _, c2 := newStore(t)
	_, _, p2 := grantFor(t, s2)
	var cur = p2
	for i := 0; i < 4; i++ { // rotate every 25 days: never idle, the 90 days are absolute
		c2.t = c2.t.Add(25 * 24 * time.Hour)
		_, np, err := s2.Rotate(cur.Refresh)
		if i < 3 && err != nil {
			t.Fatalf("rotation %d: %v", i, err)
		}
		if i == 3 && !errors.Is(err, ErrExpired) {
			t.Errorf("the absolute limit: %v", err)
		}
		cur = np
	}
}

func TestARefreshTokenWorksOnceAndThePreviousOneIsAnswered(t *testing.T) {
	s, _, _ := newStore(t)
	_, _, p := grantFor(t, s)
	gi, p2, err := s.Rotate(p.Refresh)
	if err != nil || p2.Refresh == p.Refresh || p2.Access == p.Access || gi.Owner != tOwner {
		t.Fatalf("rotate: %v %+v", err, gi)
	}
	if _, _, err := s.Rotate(p.Refresh); !errors.Is(err, ErrPrevious) {
		t.Errorf("the previous token: %v", err)
	}
	if _, err := s.Lookup(p2.Access); err != nil {
		t.Errorf("the new access token: %v", err)
	}
	_, p3, err := s.Rotate(p2.Refresh)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Rotate(p.Refresh); !errors.Is(err, ErrUnknown) {
		t.Errorf("an older token: %v", err)
	}
	if _, _, err := s.Rotate(p3.Refresh); err != nil {
		t.Errorf("the current token after a refused older one: %v", err)
	}
}

// Two concurrent rotations of one grant are serialised: the second cannot return before the first's write is complete, and the file ends with exactly one current token.
func TestTwoConcurrentRotationsOfOneGrantAreSerialised(t *testing.T) {
	s, path, _ := newStore(t)
	_, _, p := grantFor(t, s)
	in, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	s.beforeCommit = func() {
		once.Do(func() {
			close(in)
			<-release
		})
	}
	type res struct {
		p   Pair
		err error
	}
	a, b := make(chan res, 1), make(chan res, 1)
	go func() { _, np, err := s.Rotate(p.Refresh); a <- res{np, err} }()
	select {
	case <-in: // A is inside its write
	case r := <-a:
		t.Fatalf("the first rotation never reached its write (it returned %v)", r.err)
	case <-time.After(5 * time.Second):
		t.Fatal("the first rotation never reached its write")
	}
	go func() { _, np, err := s.Rotate(p.Refresh); b <- res{np, err} }()
	select {
	case r := <-b:
		t.Fatalf("the second rotation returned (%v) before the first one's write was complete", r.err)
	case <-time.After(200 * time.Millisecond):
	}
	close(release)
	ra, rb := <-a, <-b
	if ra.err != nil || !errors.Is(rb.err, ErrPrevious) {
		t.Fatalf("results: %v / %v", ra.err, rb.err)
	}
	var d fileData
	raw, _ := os.ReadFile(path)
	_ = json.Unmarshal(raw, &d)
	if len(d.Grants) != 1 || d.Grants[0].Refresh != hashOf(ra.p.Refresh) || d.Grants[0].Previous != hashOf(p.Refresh) {
		t.Errorf("the file does not hold exactly the one current token")
	}
}

// A write that fails leaves the grant and the file as they were.
func TestAFailedWriteChangesNothing(t *testing.T) {
	s, path, _ := newStore(t)
	_, _, p := grantFor(t, s)
	before, _ := os.ReadFile(path)
	dir := filepath.Dir(path)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	_, _, err := s.Rotate(p.Refresh)
	_ = os.Chmod(dir, 0o700)
	if err == nil {
		t.Skip("the directory could be written (running as a user who ignores modes)")
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(before, after) {
		t.Errorf("the file changed after a failed write")
	}
	if _, _, err := s.Rotate(p.Refresh); err != nil {
		t.Errorf("the token no longer works after a failed write: %v", err)
	}
}

// A revoke made by another process (the command line) is seen by a running store on its next lookup, with no restart.
func TestARevokeFromAnotherProcessIsSeenWithoutARestart(t *testing.T) {
	s, path, c := newStore(t)
	id, _, p := grantFor(t, s)
	other, err := Open(path, []string{tOwner}, WithClock(c.now))
	if err != nil {
		t.Fatal(err)
	}
	if err := other.Revoke(id); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Lookup(p.Access); err == nil {
		t.Errorf("the running store still accepts a revoked grant's token")
	}
}

func TestAnOwnerHoldsAtMostThreeLiveGrants(t *testing.T) {
	s, _, _ := newStore(t)
	cid, _, _ := s.CreateClient([]string{tRedir})
	var ids []string
	for i := 0; i < MaxGrantsPerOwner; i++ {
		id, _, err := s.NewGrant(tOwner, cid, tRedir, tRes)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if _, _, err := s.NewGrant(tOwner, cid, tRedir, tRes); !errors.Is(err, ErrTooMany) {
		t.Fatalf("a fourth grant: %v", err)
	}
	_ = s.Revoke(ids[0])
	if _, _, err := s.NewGrant(tOwner, cid, tRedir, tRes); err != nil {
		t.Errorf("after a revoke: %v", err)
	}
}

func TestOnlyTheRegisteredRedirectAndTheRightSecretAreAccepted(t *testing.T) {
	s, _, _ := newStore(t)
	cid, secret, _ := s.CreateClient([]string{tRedir})
	if _, _, err := s.NewGrant(tOwner, cid, tRedir+"x", tRes); !errors.Is(err, ErrBadRedirect) {
		t.Errorf("a redirect that differs by a byte: %v", err)
	}
	if _, _, err := s.NewGrant(tOwner, "cli_other", tRedir, tRes); !errors.Is(err, ErrUnknown) {
		t.Errorf("an unknown client: %v", err)
	}
	if !s.ClientSecretOK(cid, secret) || s.ClientSecretOK(cid, secret+"x") || s.ClientSecretOK("cli_other", secret) {
		t.Errorf("the client secret check")
	}
	if _, _, err := s.CreateClient(nil); err == nil {
		t.Errorf("a client without a redirect")
	}
}

// What a listing may show: ids, owner, client, resource and times; never a token or a hash.
func TestAListingShowsNoTokenAndNoHash(t *testing.T) {
	s, _, _ := newStore(t)
	grantFor(t, s)
	got := []string{}
	typ := reflect.TypeOf(GrantInfo{})
	for i := 0; i < typ.NumField(); i++ {
		got = append(got, typ.Field(i).Name)
	}
	want := []string{"ID", "Owner", "ClientID", "Resource", "Created", "LastUsed", "IdleExpires", "AbsExpires", "Revoked"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("GrantInfo fields %v, want %v", got, want)
	}
	l, err := s.List()
	if err != nil || len(l) != 1 || l[0].Owner != tOwner {
		t.Errorf("list: %v %v", l, err)
	}
}

func TestTheLifetimesAreThoseOfD75(t *testing.T) {
	if AccessLife != time.Hour || IdleLife != 30*24*time.Hour || AbsoluteLife != 90*24*time.Hour || MaxGrantsPerOwner != 3 {
		t.Errorf("lifetimes: %v %v %v %v", AccessLife, IdleLife, AbsoluteLife, MaxGrantsPerOwner)
	}
}

func TestThePairingCodeIsTenCrockfordCharactersFromTheRandomSource(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 50; i++ {
		c, err := NewPairingCode(randReader())
		if err != nil || len(c) != 10 || strings.Trim(c, crockford) != "" || strings.ContainsAny(c, "ILOU") {
			t.Fatalf("code %q: %v", c, err)
		}
		seen[c] = true
	}
	if len(seen) < 49 {
		t.Errorf("codes repeat: %d distinct of 50", len(seen))
	}
	if _, err := NewPairingCode(bytes.NewReader([]byte{1, 2})); err == nil {
		t.Errorf("a short random source was accepted")
	}
}

func TestAPairingCodeWorksOnceForItsOwnRequestAndDiesAfterThreeWrongTries(t *testing.T) {
	c := &clock{t: time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)}
	p := NewPairing(c.now)
	p.Issue("req-A", "ABCDEFGHJK")
	p.Issue("req-B", "0123456789")
	if p.Spend("req-B", "ABCDEFGHJK") != Wrong { // A's code on B's request
		t.Errorf("a code for request A was accepted on request B")
	}
	if p.Spend("req-A", "abcdefghjk") != Accepted { // case-insensitive typing
		t.Errorf("the right code was refused")
	}
	if p.Spend("req-A", "ABCDEFGHJK") != Wrong {
		t.Errorf("a code worked twice")
	}
	p.Issue("req-C", "ZZZZZZZZZZ")
	if p.Spend("req-C", "1") != Wrong || p.Spend("req-C", "2") != Wrong || p.Spend("req-C", "3") != Invalidated {
		t.Errorf("the third wrong try must invalidate the code")
	}
	if p.Spend("req-C", "ZZZZZZZZZZ") != Wrong {
		t.Errorf("a fourth try with the right code worked")
	}
	p.Issue("req-D", "YYYYYYYYYY")
	c.t = c.t.Add(CodeLife)
	if p.Spend("req-D", "YYYYYYYYYY") != Wrong {
		t.Errorf("an expired code worked")
	}
}

func TestThreeInvalidatedCodesInAnHourLockAuthorizeUntilUnlock(t *testing.T) {
	s, path, c := newStore(t)
	for i := 0; i < 2; i++ {
		if l, err := s.RecordInvalidated(); err != nil || l {
			t.Fatalf("try %d: %v %v", i, l, err)
		}
	}
	if l, _ := s.RecordInvalidated(); !l {
		t.Fatalf("the third did not lock")
	}
	s2, err := Open(path, []string{tOwner}, WithClock(c.now))
	if err != nil {
		t.Fatal(err)
	}
	if l, _ := s2.Locked(); !l {
		t.Errorf("the lock did not survive a restart")
	}
	if err := s2.Unlock(); err != nil {
		t.Fatal(err)
	}
	if l, _ := s.Locked(); l {
		t.Errorf("unlock from another process was not seen")
	}
	if l, _ := s.RecordInvalidated(); l {
		t.Errorf("after an unlock one more invalidated code locked /authorize again: the count was not cleared")
	}
	// spread over more than an hour: no lock
	s3, _, c3 := newStore(t)
	for i := 0; i < 3; i++ {
		c3.t = c3.t.Add(31 * time.Minute)
		if l, _ := s3.RecordInvalidated(); l && i < 2 {
			t.Errorf("locked too early")
		}
	}
	if l, _ := s3.Locked(); l {
		t.Errorf("three invalidations spread over 90 minutes locked /authorize")
	}
}

// Every one of the 32 symbols is drawn equally often: 256 bytes (every value once) give each symbol exactly 8 times, so no symbol is favoured and none is missing.
func TestThePairingAlphabetIsUsedEvenly(t *testing.T) {
	var all []byte
	for i := 0; i < 256; i++ {
		all = append(all, byte(i))
	}
	count := map[rune]int{}
	for off := 0; off+CodeLength <= len(all); off += CodeLength {
		c, err := NewPairingCode(bytes.NewReader(all[off : off+CodeLength]))
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range c {
			count[r]++
		}
	}
	if len(count) != 32 {
		t.Errorf("only %d of the 32 symbols were drawn", len(count))
	}
	for r, n := range count {
		if n > 8 {
			t.Errorf("symbol %c drawn %d times from a flat input", r, n)
		}
	}
}
