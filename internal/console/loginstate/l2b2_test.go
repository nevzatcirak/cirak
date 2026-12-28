package loginstate

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

// LOGIN-L2b-2 (task #2232, D161): linked identities, the one-time shell code, the kinds of ticket.

func TestLinkAddsASubjectAndReturnsTheProviderToDraft(t *testing.T) {
	s, _ := newStore(t)
	st := set(dig1, "alice")
	if err := s.Test(st, "alice"); err != nil {
		t.Fatal(err)
	}
	if err := s.On(st); err != nil {
		t.Fatal(err)
	}
	if err := s.Link("both", []string{"alice"}, "bob"); err != nil {
		t.Fatal(err)
	}
	r, _ := s.Read()
	if r.State != Draft || r.Digest != "" || r.TestedSub != "" || len(r.Linked) != 1 || r.Linked[0] != "bob" {
		t.Fatalf("after a link: %+v", r)
	}
	if SignIn(r, st) || SignIn(r, set(dig1, "alice", "bob")) {
		t.Fatal("a linked provider is on before its new test")
	}
}

func TestLinkRefusesKnownFullAndOidcAndUnlinkOnlyWhatWasLinked(t *testing.T) {
	s, _ := newStore(t)
	if err := s.Link("both", []string{"alice"}, "alice"); !errors.Is(err, ErrLinkKnown) {
		t.Fatalf("a configured subject: %v", err)
	}
	if err := s.Link("oidc", []string{"alice"}, "bob"); !errors.Is(err, ErrLastWayIn) {
		t.Fatalf("under oidc: %v", err)
	}
	if err := s.Link("both", []string{"alice"}, "bad sub"); !errors.Is(err, ErrNoIdentity) {
		t.Fatalf("a bad subject: %v", err)
	}
	for _, sub := range []string{"b", "c", "d"} {
		if err := s.Link("both", []string{"alice"}, sub); err != nil {
			t.Fatal(sub, err)
		}
	}
	if err := s.Link("both", []string{"alice"}, "e"); !errors.Is(err, ErrLinkFull) {
		t.Fatalf("a fifth: %v", err)
	}
	if err := s.Link("both", []string{"alice"}, "b"); !errors.Is(err, ErrLinkKnown) {
		t.Fatalf("twice: %v", err)
	}
	if err := s.Unlink("both", "alice"); !errors.Is(err, ErrNoIdentity) {
		t.Fatalf("a configured subject is not the console's to remove: %v", err)
	}
	if err := s.Unlink("oidc", "b"); !errors.Is(err, ErrLastWayIn) {
		t.Fatalf("unlink under oidc: %v", err)
	}
	if err := s.Unlink("both", "b"); err != nil {
		t.Fatal(err)
	}
	if r, _ := s.Read(); len(r.Linked) != 2 {
		t.Fatalf("%+v", r)
	}
	// a forced reset reads as proxy: the mode is the configured one for the refusal only when the mark does not stand
	_ = s.Reset()
	if err := s.Link("oidc", []string{"alice"}, "f"); err != nil {
		t.Fatalf("after a reset oidc is read as proxy, linking is fine: %v", err)
	}
}

func TestTheResetAndATestKeepTheLinkedIdentities(t *testing.T) {
	s, _ := newStore(t)
	_ = s.Link("both", []string{"alice"}, "bob")
	if err := s.Test(set(dig1, "alice", "bob"), "bob"); err != nil {
		t.Fatal(err)
	}
	if r, _ := s.Read(); len(r.Linked) != 1 {
		t.Fatalf("a test lost the linked: %+v", r)
	}
	if err := s.Test(set("2"+dig1[1:], "alice", "bob"), "bob"); err != nil { // other settings start again from draft
		t.Fatal(err)
	}
	if r, _ := s.Read(); len(r.Linked) != 1 {
		t.Fatalf("a restart from draft lost the linked: %+v", r)
	}
	if err := s.Reset(); err != nil {
		t.Fatal(err)
	}
	if r, _ := s.Read(); len(r.Linked) != 1 || !r.Forced {
		t.Fatalf("the reset must keep the identities: %+v", r)
	}
}

func TestOnWithSpendsTheCodeOnlyWhenTheTestStandsAndOnlyOnce(t *testing.T) {
	s, now := newStore(t)
	st := set(dig1, "alice")
	code, err := s.NewCode()
	if err != nil || len(code) != 20 {
		t.Fatalf("%q %v", code, err)
	}
	if err := s.OnWith(st, code); !errors.Is(err, ErrNotTested) {
		t.Fatalf("no test: %v", err)
	}
	if r, _ := s.Read(); r.CodeHash == "" {
		t.Fatal("a refusal of the state spent the code")
	}
	_ = s.Test(st, "alice")
	if err := s.OnWith(st, strings.Repeat("0", 20)); !errors.Is(err, ErrNoCode) {
		t.Fatalf("a wrong code: %v", err)
	}
	if r, _ := s.Read(); r.State == On || r.CodeHash == "" {
		t.Fatalf("a wrong code turned it on or spent the code: %+v", r)
	}
	if err := s.OnWith(st, strings.ToUpper(code)); !errors.Is(err, ErrNoCode) {
		t.Fatalf("an upper-case code: %v", err)
	}
	if err := s.OnWith(st, code); err != nil {
		t.Fatal(err)
	}
	if err := s.OnWith(st, code); !errors.Is(err, ErrNoCode) {
		t.Fatalf("the code twice: %v", err)
	}
	// an old code
	c2, _ := s.NewCode()
	*now = now.Add(CodeFor + time.Second)
	_ = s.Test(st, "alice")
	if err := s.OnWith(st, c2); !errors.Is(err, ErrNoCode) {
		t.Fatalf("an old code: %v", err)
	}
	if err := s.OnWith(st, ""); !errors.Is(err, ErrNoCode) {
		t.Fatalf("no code: %v", err)
	}
}

func TestALinkTicketNeedsTheCodeAndOpensOnlyTheLinkRoute(t *testing.T) {
	s, _ := newStore(t)
	if _, err := s.NewLinkTicket(strings.Repeat("a", 20)); !errors.Is(err, ErrNoCode) {
		t.Fatalf("no code asked for: %v", err)
	}
	code, _ := s.NewCode()
	tk, err := s.NewLinkTicket(code)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.TakeTicket(tk); !errors.Is(err, ErrNoTicket) { // the test route's check
		t.Fatalf("a link ticket opened the test route: %v", err)
	}
	if err := s.TakeTicketFor(tk, KindLink); err != nil {
		t.Fatalf("the link route: %v", err)
	}
	if err := s.TakeTicketFor(tk, KindLink); !errors.Is(err, ErrNoTicket) {
		t.Fatalf("twice: %v", err)
	}
	if _, err := s.NewLinkTicket(code); !errors.Is(err, ErrNoCode) {
		t.Fatalf("the code twice: %v", err)
	}
	tt, _ := s.NewTicket()
	if err := s.TakeTicketFor(tt, KindLink); !errors.Is(err, ErrNoTicket) {
		t.Fatalf("a test ticket opened the link route: %v", err)
	}
	if err := s.TakeTicket(tt); err != nil {
		t.Fatalf("a test ticket after a wrong-route try (a wrong route spends nothing): %v", err)
	}
	if _, err := s.NewTicketFor("other"); err == nil {
		t.Fatal("an unknown kind")
	}
}

func TestTheAuditLineNamesTheOperatorOfAConsoleChangeAndNeverACode(t *testing.T) {
	s, _ := newStore(t)
	code, _ := s.NewCode()
	if err := s.AuditAs(ActionOn, OutcomeRefused, ErrNoCode, 1000, "maintainer"); err != nil {
		t.Fatal(err)
	}
	if err := s.AuditAs(ActionLink, OutcomeDone, nil, 1000, "bad operator;"); err != nil {
		t.Fatal(err)
	}
	b := readAll(t, s.Path+".audit")
	if !strings.Contains(b, `"operator":"maintainer"`) || strings.Contains(b, "bad operator") || strings.Contains(b, code) || !strings.Contains(b, `"reason":"login_no_code"`) {
		t.Fatalf("%s", b)
	}
}

func readAll(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
