package oauthstore

import (
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// ADR-039 S3, the refresh rotation of the store: one use, the grace window, the revocation of a spent token, the restart.

func TestARefreshTokenWorksOnceAndTheNewPairReplacesIt(t *testing.T) {
	s, _, _ := newStore(t)
	gid, cid, p := grantFor(t, s)
	gi, p2, oc, err := s.Refresh(cid, p.Refresh, "")
	if err != nil || oc != Rotated || gi.ID != gid || p2.Access == p.Access || p2.Refresh == p.Refresh || !strings.HasPrefix(p2.Refresh, "crt_") {
		t.Fatalf("%+v %v %v %v", gi, oc, err, p2)
	}
	if _, err := s.Lookup(p2.Access); err != nil {
		t.Errorf("the new access token: %v", err)
	}
	if _, err := s.Lookup(p.Access); err != nil { // the old access token lives out its hour
		t.Errorf("the old access token: %v", err)
	}
	// the new refresh token works, once
	if _, p3, _, err := s.Refresh(cid, p2.Refresh, ""); err != nil || p3.Refresh == p2.Refresh {
		t.Errorf("the second rotation: %v", err)
	}
}

func TestTheLostResponseGetsTheSamePairAndTheGrantStaysValid(t *testing.T) {
	s, _, c := newStore(t)
	gid, cid, p := grantFor(t, s)
	_, first, _, err := s.Refresh(cid, p.Refresh, "")
	if err != nil {
		t.Fatal(err)
	}
	c.t = c.t.Add(RefreshGrace - time.Second)
	_, again, oc, err := s.Refresh(cid, p.Refresh, "")
	if err != nil || oc != Replayed || again != first {
		t.Fatalf("the replay inside the window: %v %v %+v vs %+v", oc, err, again, first)
	}
	// a third pair was not made: the current token is still the first answer's
	if _, p3, _, err := s.Refresh(cid, first.Refresh, ""); err != nil || p3.Refresh == first.Refresh {
		t.Errorf("the current token after a replay: %v", err)
	}
	if gl, _ := s.List(); len(gl) != 1 || gl[0].ID != gid || gl[0].Revoked {
		t.Errorf("the grant: %+v", gl)
	}
}

func TestTwoConcurrentRefreshesWithOneTokenGetTheSamePair(t *testing.T) {
	s, _, _ := newStore(t)
	_, cid, p := grantFor(t, s)
	var wg sync.WaitGroup
	res := make([]Pair, 8)
	errs := make([]error, 8)
	for i := range res {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, res[i], _, errs[i] = s.Refresh(cid, p.Refresh, "")
		}(i)
	}
	wg.Wait()
	for i := range res {
		if errs[i] != nil || res[i] != res[0] {
			t.Fatalf("%d: %v %+v vs %+v", i, errs[i], res[i], res[0])
		}
	}
	if _, _, _, err := s.Refresh(cid, res[0].Refresh, ""); err != nil {
		t.Errorf("the one current token: %v", err)
	}
}

// The acceptance item of review #1990 P3-1: a spent token replayed after the window revokes the grant.
func TestThePreviousTokenAfterTheWindowRevokesTheGrant(t *testing.T) {
	s, _, c := newStore(t)
	gid, cid, p := grantFor(t, s)
	_, p2, _, _ := s.Refresh(cid, p.Refresh, "")
	c.t = c.t.Add(RefreshGrace + time.Second)
	if _, _, _, err := s.Refresh(cid, p.Refresh, ""); !errors.Is(err, ErrReuse) {
		t.Fatalf("the previous token after the window: %v", err)
	}
	if _, err := s.Lookup(p2.Access); err == nil {
		t.Errorf("the access token of a revoked grant: %v", err)
	}
	if _, _, _, err := s.Refresh(cid, p2.Refresh, ""); !errors.Is(err, ErrRevoked) {
		t.Errorf("the current token of a revoked grant: %v", err)
	}
	if gl, _ := s.List(); !gl[0].Revoked || gl[0].ID != gid {
		t.Errorf("not revoked: %+v", gl)
	}
}

func TestAnOlderTokenRevokesTheGrantEvenInsideTheWindow(t *testing.T) {
	s, _, c := newStore(t)
	_, cid, p := grantFor(t, s)
	_, p2, _, _ := s.Refresh(cid, p.Refresh, "")
	c.t = c.t.Add(RefreshGrace + time.Second)
	_, p3, _, err := s.Refresh(cid, p2.Refresh, "") // a second rotation: p is now two behind
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := s.Refresh(cid, p.Refresh, ""); !errors.Is(err, ErrReuse) {
		t.Fatalf("the token two behind, inside the window of the last rotation: %v", err)
	}
	if _, err := s.Lookup(p3.Access); err == nil {
		t.Error("the grant survived the reuse of an old token")
	}
}

func TestAnUnknownTokenRevokesNothing(t *testing.T) {
	s, _, _ := newStore(t)
	_, cid, p := grantFor(t, s)
	for _, v := range []string{"", "crt_nothing", strings.Repeat("a", 4000)} {
		if _, _, _, err := s.Refresh(cid, v, ""); !errors.Is(err, ErrUnknown) {
			t.Errorf("%q: %v", v[:min(len(v), 10)], err)
		}
	}
	if _, _, _, err := s.Refresh(cid, p.Refresh, ""); err != nil {
		t.Errorf("the real token after the noise: %v", err)
	}
}

func TestARestartInsideTheWindowAnswersThePreviousTokenWithoutRevoking(t *testing.T) {
	s, path, c := newStore(t)
	_, cid, p := grantFor(t, s)
	_, p2, _, _ := s.Refresh(cid, p.Refresh, "")
	s2, err := Open(path, []string{tOwner}, WithClock(c.now)) // the replay was in memory only
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := s2.Refresh(cid, p.Refresh, ""); !errors.Is(err, ErrPrevious) {
		t.Fatalf("the previous token after a restart: %v", err)
	}
	if gl, _ := s2.List(); gl[0].Revoked {
		t.Fatal("the grant was revoked by a restart")
	}
	if _, _, _, err := s2.Refresh(cid, p2.Refresh, ""); err != nil {
		t.Errorf("the current token after a restart: %v", err)
	}
	// the clear pair was never written
	b, _ := os.ReadFile(path)
	if strings.Contains(string(b), p2.Refresh) || strings.Contains(string(b), p2.Access) || strings.Contains(string(b), p.Refresh) {
		t.Error("a clear token is in the file")
	}
}

func TestARefreshIsBoundToItsClientAndResourceAndSpendsNothingOtherwise(t *testing.T) {
	s, _, _ := newStore(t)
	_, cid, p := grantFor(t, s)
	other, _, _ := s.CreateClient([]string{tRedir})
	if _, _, _, err := s.Refresh(other, p.Refresh, ""); !errors.Is(err, ErrUnknown) {
		t.Errorf("another client: %v", err)
	}
	if _, _, _, err := s.Refresh(cid, p.Refresh, "https://other.example/mcp"); !errors.Is(err, ErrTarget) {
		t.Errorf("another resource: %v", err)
	}
	if _, _, oc, err := s.Refresh(cid, p.Refresh, tRes); err != nil || oc != Rotated {
		t.Errorf("the right client and resource after the refusals: %v", err)
	}
}

func TestARefreshOfAnExpiredGrantFailsAndTheIdleTimeMovesOnUse(t *testing.T) {
	s, _, c := newStore(t)
	_, cid, p := grantFor(t, s)
	c.t = c.t.Add(IdleLife - time.Hour)
	_, p2, _, err := s.Refresh(cid, p.Refresh, "")
	if err != nil {
		t.Fatal(err)
	}
	c.t = c.t.Add(IdleLife - time.Hour) // inside the new idle window, but 2 x 29 days in
	if _, _, _, err := s.Refresh(cid, p2.Refresh, ""); err != nil {
		t.Errorf("the idle time did not move: %v", err)
	}
	c.t = c.t.Add(AbsoluteLife)
	if _, _, _, err := s.Refresh(cid, p2.Refresh, ""); !errors.Is(err, ErrExpired) && !errors.Is(err, ErrUnknown) {
		t.Errorf("after the absolute life: %v", err)
	}
}

func TestOnlyEightRetiredTokensAreRemembered(t *testing.T) {
	s, _, _ := newStore(t)
	_, cid, p := grantFor(t, s)
	first := p.Refresh
	cur := p
	for i := 0; i < maxRetired+3; i++ {
		var err error
		_, cur, _, err = s.Refresh(cid, cur.Refresh, "")
		if err != nil {
			t.Fatal(err)
		}
	}
	// the very first token is older than the memory: unknown, not a revocation
	if _, _, _, err := s.Refresh(cid, first, ""); !errors.Is(err, ErrUnknown) {
		t.Errorf("a token older than the memory: %v", err)
	}
	if _, _, _, err := s.Refresh(cid, cur.Refresh, ""); err != nil {
		t.Errorf("the grant should be alive: %v", err)
	}
}
