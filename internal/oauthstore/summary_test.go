package oauthstore

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

// ADR-039 S5 (task #2225): what `cirak config check` and `cirak doctor` may say of the store: counts, the lockout and when the next live grant ends. No id, token, hash or secret.
func TestSummaryCountsClientsAndGrantsByStateAndSaysWhenTheNextOneEnds(t *testing.T) {
	s, _, c := newStore(t)
	t0 := c.t
	if got, err := s.Summary(); err != nil || got != (Summary{}) {
		t.Fatalf("an empty store: %+v %v", got, err)
	}
	cid, _, err := s.CreateClient([]string{tRedir})
	if err != nil {
		t.Fatal(err)
	}
	old, _, err := s.NewGrant(tOwner, cid, tRedir, tRes) // made 31 days before the others: past its 30 idle days, dead for one day (a grant dead for a week is dropped)
	if err != nil {
		t.Fatal(err)
	}
	_ = old
	c.t = t0.Add(31 * 24 * time.Hour)
	live, _, err := s.NewGrant(tOwner, cid, tRedir, tRes)
	if err != nil {
		t.Fatal(err)
	}
	gone, _, err := s.NewGrant(tOwner, cid, tRedir, tRes)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Revoke(gone); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecordInvalidated(); err != nil {
		t.Fatal(err)
	}
	got, err := s.Summary()
	if err != nil {
		t.Fatal(err)
	}
	if got.Clients != 1 || got.Live != 1 || got.Expired != 1 || got.Revoked != 1 || got.Locked {
		t.Fatalf("counts: %+v", got)
	}
	if want := c.t.Add(IdleLife); !got.NextEnd.Equal(want) {
		t.Fatalf("the next end is the idle end of the live grant: %v, want %v (grant %s)", got.NextEnd, want, live)
	}
	for i := 0; i < LockAfter; i++ {
		if _, err := s.RecordInvalidated(); err != nil {
			t.Fatal(err)
		}
	}
	if got, _ := s.Summary(); !got.Locked {
		t.Fatalf("three invalidated codes lock /authorize: %+v", got)
	}
	rt := reflect.TypeOf(Summary{})
	for i := 0; i < rt.NumField(); i++ {
		if n := strings.ToLower(rt.Field(i).Name); strings.Contains(n, "token") || strings.Contains(n, "hash") || strings.Contains(n, "id") || strings.Contains(n, "secret") {
			t.Fatalf("a summary has a field that could hold a token, a hash or an id: %s", rt.Field(i).Name)
		}
		if k := rt.Field(i).Type.Kind(); k == reflect.String || k == reflect.Slice || k == reflect.Map {
			t.Fatalf("a summary field of kind %v can hold text: %s", k, rt.Field(i).Name)
		}
	}
}

// A change by another process (the command line's revoke) is seen, as by List.
func TestSummarySeesAChangeOfAnotherProcess(t *testing.T) {
	s, path, c := newStore(t)
	id, _, _ := grantFor(t, s)
	other, err := Open(path, []string{tOwner}, WithClock(c.now))
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Summary(); got.Live != 1 {
		t.Fatalf("before: %+v", got)
	}
	if err := other.Revoke(id); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Summary(); got.Live != 0 || got.Revoked != 1 {
		t.Fatalf("after another process revoked it: %+v", got)
	}
}

// NITS-26 (review #2245 P3-3): with two live grants the next end is the EARLIER of their ends, not the later or the last one counted; and a grant whose absolute end is
// before its idle end ends on the absolute one.
func TestTheNextEndOfTwoLiveGrantsIsTheEarlierOne(t *testing.T) {
	s, _, c := newStore(t)
	t0 := c.t
	cid, _, err := s.CreateClient([]string{tRedir})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.NewGrant(tOwner, cid, tRedir, tRes); err != nil { // the first: made at t0, ends first
		t.Fatal(err)
	}
	c.t = t0.Add(48 * time.Hour)
	if _, _, err := s.NewGrant(tOwner, cid, tRedir, tRes); err != nil { // the second: made later, ends later
		t.Fatal(err)
	}
	got, err := s.Summary()
	if err != nil {
		t.Fatal(err)
	}
	if got.Live != 2 {
		t.Fatalf("%+v", got)
	}
	if want := t0.Add(IdleLife); !got.NextEnd.Equal(want) {
		t.Fatalf("the next end is the earlier grant's: %v, want %v", got.NextEnd, want)
	}
}
