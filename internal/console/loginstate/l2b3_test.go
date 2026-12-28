package loginstate

import (
	"errors"
	"testing"
)

// LOGIN-L2b-3 (task #2262, D161 item 3): a change of the provider's settings spends the shell code, makes the state draft for the new settings, and ends what the old settings had.

func TestChangedSpendsTheCodeAndMakesTheProviderDraftForTheNewSettings(t *testing.T) {
	s, _ := newStore(t)
	old := set(dig1, "alice")
	if err := s.Test(old, "alice"); err != nil {
		t.Fatal(err)
	}
	if err := s.On(old); err != nil {
		t.Fatal(err)
	}
	if err := s.Link("both", []string{"alice"}, "bob"); err != nil { // makes it draft; linked is kept
		t.Fatal(err)
	}
	_ = s.Test(set(dig1, "alice", "bob"), "alice")
	_ = s.On(set(dig1, "alice", "bob"))
	if _, err := s.NewTicket(); err != nil {
		t.Fatal(err)
	}
	code, _ := s.NewCode()
	next := set(dig2, "carol")
	if err := s.Changed("both", code, func(l []string) (Settings, []string) { return next, nil }); err != nil {
		t.Fatal(err)
	}
	r, _ := s.Read()
	if r.State != Draft || r.Digest != dig2 || r.TestedSub != "" || !r.TestedAt.IsZero() || len(r.Linked) != 0 || r.TicketHash != "" || r.CodeHash != "" {
		t.Fatalf("%+v", r)
	}
	if SignIn(r, set(dig1, "alice", "bob")) || SignIn(r, next) {
		t.Fatal("a provider whose settings changed is on")
	}
	if err := s.Changed("both", code, func(l []string) (Settings, []string) { return next, nil }); !errors.Is(err, ErrNoCode) {
		t.Fatalf("the code twice: %v", err)
	}
}

func TestChangedRefusesWithoutSpendingTheCodeUnderOidcAndWithAWrongOne(t *testing.T) {
	s, _ := newStore(t)
	old := set(dig1, "alice")
	_ = s.Test(old, "alice")
	_ = s.On(old)
	code, _ := s.NewCode()
	called := false
	next := func(l []string) (Settings, []string) { called = true; return set(dig2, "x"), l }
	if err := s.Changed("oidc", code, next); !errors.Is(err, ErrLastWayIn) {
		t.Fatalf("under oidc: %v", err)
	}
	if err := s.Changed("both", "00000000000000000000", next); !errors.Is(err, ErrNoCode) {
		t.Fatalf("a wrong code: %v", err)
	}
	if called {
		t.Fatal("the new settings were asked for after a refusal")
	}
	r, _ := s.Read()
	if r.State != On || r.Digest != dig1 || r.CodeHash == "" {
		t.Fatalf("a refusal changed the state or spent the code: %+v", r)
	}
	if err := s.Changed("both", code, next); err != nil {
		t.Fatalf("the code still stands after the refusals: %v", err)
	}
}

func TestChangedAfterAResetIsAllowedUnderOidcBecauseTheProxyIsTheWayIn(t *testing.T) {
	s, _ := newStore(t)
	_ = s.Reset()
	code, _ := s.NewCode()
	if err := s.Changed("oidc", code, func(l []string) (Settings, []string) { return set(dig2, "x"), nil }); err != nil {
		t.Fatalf("%v", err)
	}
	if r, _ := s.Read(); !r.Forced {
		t.Fatal("the reset's mark was dropped by a change of settings")
	}
}
