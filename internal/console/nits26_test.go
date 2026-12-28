package console

import (
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

// fakeLinkGate answers every question with "yes, it may be linked": the guard under test is the pending link's own.
type fakeLinkGate struct{}

func (fakeLinkGate) LinkTicket(string) error                     { return nil }
func (fakeLinkGate) CanLink(string) error                        { return nil }
func (fakeLinkGate) Link(string) error                           { return nil }
func (fakeLinkGate) AuditLink(_, _ string, _ error, _, _ string) {}

// NITS-26 (review #2246 P3-1): `holdSub` keeps a fresh login's subject only in a pending link whose ticket this browser spent (`started`). A pending link that was made but whose
// link route has not run (a replaced one, a ticket not opened) holds nothing: without the guard an OLDER login in the same browser would be held by the NEW pending link.
func TestAFreshLoginIsHeldOnlyByAPendingLinkWhoseTicketWasSpent(t *testing.T) {
	now := time.Date(2027, 1, 4, 10, 0, 0, 0, time.UTC)
	l := &oidcLogin{o: OIDCOptions{State: linkStateStub{}}, now: func() time.Time { return now }, pend: map[string]*pendingLink{}}
	bind, ok := l.newPending("alice", "ticket-1")
	if !ok {
		t.Fatal("no pending link")
	}
	r, _ := http.NewRequest("GET", "https://console.example/login/oidc/callback", nil)
	r.AddCookie(&http.Cookie{Name: linkCookie, Value: bind})
	if l.holdSub(r, "alice", "sub-1") {
		t.Fatal("a pending link whose ticket was never spent held a subject")
	}
	if p := l.pend["alice"]; p.sub != "" {
		t.Fatalf("the subject was stored: %q", p.sub)
	}
	// the same pending link after its ticket was spent in this browser holds it, once
	l.pend["alice"].started = true
	if !l.holdSub(r, "alice", "sub-1") {
		t.Fatal("a started pending link did not hold the subject")
	}
	if l.holdSub(r, "alice", "sub-2") || l.pend["alice"].sub != "sub-1" {
		t.Fatal("a second subject replaced the first")
	}
	// another operator's login is not held by alice's link
	l.pend["alice"].sub = ""
	if l.holdSub(r, "bob", "sub-3") {
		t.Fatal("another operator's login was held")
	}
}

// linkStateStub is a LoginStateGate (nil: holdSub never asks it) that is also a linkGate.
type linkStateStub struct {
	LoginStateGate
	fakeLinkGate
}

// NITS-26 (review #2245, FIX-2226 P3-2): the gate gives its state store the service user as the `Place`, so that ReadCached re-checks the directory chain whenever the file changes.
// Without it every test of ReadCached with a Place set still passes and the one line that makes the fix real is gone. Open needs a certificate, secrets and a provider to be run, so
// this pins the line in the source, as the other wiring pins of this repository do.
func TestTheGateGivesItsLoginStateStoreThePlaceOfTheServiceUser(t *testing.T) {
	b, err := os.ReadFile("server.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	i := strings.Index(s, "&loginstate.Store{")
	if i < 0 {
		t.Fatal("the gate no longer builds a loginstate.Store in server.go")
	}
	j := strings.Index(s[i:], "}")
	if !strings.Contains(s[i:i+j], "Place: &serviceUID") {
		t.Fatalf("the login state store of the gate has no Place: %q", s[i:i+j+1])
	}
	if strings.Count(s, "&loginstate.Store{") != 1 {
		t.Fatal("a second loginstate.Store is built in server.go: check its Place too")
	}
}

// NITS-26 (review #2247 P3-3): one pending link for an operator, a new one replacing it, and at most eight at once.
func TestAtMostEightPendingLinksAndANewOneReplacesTheOperatorsOwn(t *testing.T) {
	now := time.Date(2027, 1, 4, 10, 0, 0, 0, time.UTC)
	l := &oidcLogin{o: OIDCOptions{State: linkStateStub{}}, now: func() time.Time { return now }, pend: map[string]*pendingLink{}}
	for i := 0; i < maxPendingLinks; i++ {
		if _, ok := l.newPending("op-"+string(rune('a'+i)), "t"); !ok {
			t.Fatalf("pending link %d refused", i)
		}
	}
	if _, ok := l.newPending("op-z", "t"); ok {
		t.Fatal("a ninth operator got a pending link")
	}
	old := l.pend["op-a"]
	if _, ok := l.newPending("op-a", "t2"); !ok {
		t.Fatal("an operator who has one could not replace it")
	}
	if l.pend["op-a"] == old || len(l.pend) != maxPendingLinks {
		t.Fatalf("the replaced link stayed or another was added: %d", len(l.pend))
	}
	// ten minutes on, the old ones end and a new operator may start one
	now = now.Add(pendingLinkTTL + time.Second)
	if _, ok := l.newPending("op-z", "t"); !ok {
		t.Fatal("old pending links were not purged")
	}
}

// NITS-26 (review #2247 P3-3): of the socket's answer the gate passes at most three hashes of the shape of a fingerprint, and nothing else.
func TestTheGatePassesAtMostThreeFingerprintsOfTheSocketsAnswer(t *testing.T) {
	in := `{"linked":["0123456789ab","not-a-hash","ba9876543210","0000000000aa","1111111111bb","2222222222cc"],"junk":"x","ticket":"not a ticket"}`
	got := string(cleanLoginAnswer(200, []byte(in)))
	if got != `{"linked":["0123456789ab","ba9876543210","0000000000aa"]}` {
		t.Fatalf("%s", got)
	}
}
