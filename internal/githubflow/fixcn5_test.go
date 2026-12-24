package githubflow

import (
	"testing"
	"time"
)

// FIX-CN5 (task #1719, D108): the findings of the two reviews of CN5 that live in the flow.

// B's P3-1: a token that arrives with an `expires_in` or a `refresh_token` in ANY form that is not a plain absence is not stored: a string, a huge number, zero, null and an empty
// string are all a key the vendor sent.
func TestAnExpiryOrRefreshKeyInAnyFormMeansTheTokenIsNotStored(t *testing.T) {
	forms := []struct {
		name  string
		extra []any
	}{
		{"expires_in a string", []any{"expires_in", "28800"}},
		{"expires_in over a million", []any{"expires_in", 2000000}},
		{"expires_in zero", []any{"expires_in", 0}},
		{"expires_in null", []any{"expires_in", nil}},
		{"expires_in empty string", []any{"expires_in", ""}},
		{"expires_in negative", []any{"expires_in", -1}},
		{"refresh_token null", []any{"refresh_token", nil}},
		{"refresh_token empty", []any{"refresh_token", ""}},
		{"refresh_token_expires_in alone", []any{"refresh_token_expires_in", 15811200}},
	}
	for _, f := range forms {
		g := newFakeGitHub(t)
		m, _, store, _ := start(t, g, granted(f.extra...))
		if v := waitEnd(t, m); v.End != EndExpiring {
			t.Errorf("%s: ended %q, want %q", f.name, v.End, EndExpiring)
		}
		if len(store.saved) != 0 {
			t.Errorf("%s: a token was stored", f.name)
		}
	}
	// and the plain absence is stored
	g := newFakeGitHub(t)
	m, _, store, _ := start(t, g, granted())
	if v := waitEnd(t, m); v.End != EndConnected || len(store.saved) != 1 {
		t.Errorf("a token with neither key: %q %v", v.End, store.saved)
	}
}

// B's P3-2 (the `transient` mutant): "three in a row" means in a row. Failed calls with good answers between them do not end the flow.
func TestThreeFailedCallsThatAreNotInARowDoNotEndTheFlow(t *testing.T) {
	g := newFakeGitHub(t)
	g.tokCode = []int{500, 0, 500, 0, 500, 0}
	m, _, store, _ := start(t, g, pending(), pending(), pending(), pending(), pending(), granted())
	if v := waitEnd(t, m); v.End != EndConnected || len(store.saved) != 1 {
		t.Fatalf("ended %q, stored %v: a failure between good answers ended the flow", v.End, store.saved)
	}
	// three in a row still end it
	g2 := newFakeGitHub(t)
	g2.tokCode = []int{500, 500, 500}
	m2, _, store2, _ := start(t, g2, pending())
	if v := waitEnd(t, m2); v.End != EndUnreachable || len(store2.saved) != 0 {
		t.Fatalf("three in a row: %q %v", v.End, store2.saved)
	}
}

// D108 item 1: the Manager knows who pressed Connect and says so in its view (the page compares it with the reader), and forgets it when the flow ends.
func TestTheViewNamesTheOperatorWhoStartedTheFlowOnlyWhileItRuns(t *testing.T) {
	g := newFakeGitHub(t)
	g.tokens = []map[string]any{pending()}
	clock, store := &fakeClock{t: time.Unix(1_800_000_000, 0)}, &fakeStore{}
	m := New(g.cfg(clock, store))
	if v := m.View(); v.Starter != "" {
		t.Fatalf("an idle manager names %q", v.Starter)
	}
	if w := m.Start("alice", "default"); w != "" {
		t.Fatal(w)
	}
	if v := m.View(); v.State != StateConnecting || v.Starter != "alice" || v.Code == "" {
		t.Fatalf("view %+v", v)
	}
	if w := m.Cancel("default"); w != "" {
		t.Fatal(w)
	}
	if v := waitEnd(t, m); v.Starter != "" || v.Code != "" {
		t.Fatalf("after the end: %+v", v)
	}
}

// A's P3-1: a Cancel that lands between GitHub's answer and the store write wins: nothing is stored and the end is `cancelled`.
func TestACancelBetweenTheAnswerAndTheStoreWriteStoresNothing(t *testing.T) {
	g := newFakeGitHub(t)
	g.tokens = []map[string]any{granted()}
	clock, store := &fakeClock{t: time.Unix(1_800_000_000, 0)}, &fakeStore{}
	m := New(g.cfg(clock, store))
	m.beforeStore = func() { m.Cancel("default") }
	if w := m.Start("op", "default"); w != "" {
		t.Fatal(w)
	}
	if v := waitEnd(t, m); v.End != EndCancelled || len(store.saved) != 0 {
		t.Fatalf("ended %q, stored %v", v.End, store.saved)
	}
}

// FIX-CN5-2 (task #1724, A and B P3-1): a Cancel that lands while the token is being written is too late, and says so: it is not answered "accepted" for a flow that then ends connected.
type cancelDuringStore struct {
	fakeStore
	m      *Manager
	answer string
}

func (s *cancelDuringStore) SaveToken(profile, token string) (string, error) {
	s.answer = s.m.Cancel(profile)
	return s.fakeStore.SaveToken(profile, token)
}

func TestACancelDuringTheStoreWriteIsTooLateAndSaysSo(t *testing.T) {
	g := newFakeGitHub(t)
	g.tokens = []map[string]any{granted()}
	clock := &fakeClock{t: time.Unix(1_800_000_000, 0)}
	st := &cancelDuringStore{}
	m := New(g.cfg(clock, st))
	st.m = m
	if w := m.Start("op", "default"); w != "" {
		t.Fatal(w)
	}
	v := waitEnd(t, m)
	if st.answer != WordNotWaiting {
		t.Fatalf("a Cancel during the write was answered %q, want %q", st.answer, WordNotWaiting)
	}
	if v.End != EndConnected || len(st.saved) != 1 {
		t.Fatalf("ended %q, stored %v", v.End, st.saved)
	}
}
