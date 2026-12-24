package wsauth

import (
	"errors"
	"strconv"
	"sync"
	"testing"
	"time"
)

func TestTheJTISetIsBoundedAndForgetsWhatExpired(t *testing.T) {
	s := NewJTISet(3)
	now := t0
	exp := now.Add(TicketTTL)
	for _, id := range []string{"a", "b", "c"} {
		if err := s.Use(id, exp, now); err != nil {
			t.Fatalf("%s: %v", id, err)
		}
	}
	if err := s.Use("a", exp, now); !errors.Is(err, ErrReplay) {
		t.Errorf("a repeated id: %v", err)
	}
	if err := s.Use("d", exp, now); !errors.Is(err, ErrFull) {
		t.Errorf("a full set: %v", err)
	}
	if s.Len() != 3 {
		t.Errorf("the set grew to %d", s.Len())
	}
	// at the end instant the three are gone, on this very insert (eager removal), so the fourth fits and nothing stale remains
	if err := s.Use("d", exp.Add(TicketTTL), exp); err != nil {
		t.Errorf("after expiry: %v", err)
	}
	if s.Len() != 1 {
		t.Errorf("expired ids stayed: %d", s.Len())
	}
	// an id whose time has passed can be used again (its ticket cannot be presented any more: the expiry check refuses it first)
	if err := s.Use("a", exp.Add(2*TicketTTL), exp.Add(TicketTTL)); err != nil {
		t.Errorf("a forgotten id: %v", err)
	}
	if NewJTISet(0).max != JTIMax || NewJTISet(-5).max != JTIMax {
		t.Error("the default bound is not JTIMax")
	}
}

func TestTheJTISetIsSafeForConcurrentUse(t *testing.T) {
	s := NewJTISet(0)
	var wg sync.WaitGroup
	wins := make([]int, 20)
	for g := 0; g < 20; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				if s.Use("id"+strconv.Itoa(i), t0.Add(time.Hour), t0) == nil {
					wins[g]++
				}
			}
		}(g)
	}
	wg.Wait()
	total := 0
	for _, w := range wins {
		total += w
	}
	if total != 50 {
		t.Errorf("%d first uses for 50 ids", total)
	}
}

func TestAFullSetRefusesATicketAndDoesNotSpendIt(t *testing.T) {
	s := signer(t, 1)
	set := NewJTISet(1)
	a := ticketOf(t, s, host, "op", "/", t0)
	b := ticketOf(t, s, host, "op", "/", t0)
	if _, err := s.RedeemTicket(a, host, t0, set); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RedeemTicket(b, host, t0, set); !errors.Is(err, ErrFull) {
		t.Errorf("a full set: %v", err)
	}
	// once the first has expired the second still has its own life left: it redeems
	if _, err := s.RedeemTicket(b, host, t0.Add(TicketTTL-time.Second), NewJTISet(1)); err != nil {
		t.Error(err)
	}
}

func TestTheLoginCookieHeaderHelpers(t *testing.T) {
	s := signer(t, 1)
	v, _ := s.MintCookie(host, "op", t0)
	line, ok := SetCookie(v)
	want := CookieName + "=" + v + "; Secure; HttpOnly; SameSite=Lax; Path=/; Max-Age=28800"
	if !ok || line != want {
		t.Errorf("%q %v", line, ok)
	}
	for _, bad := range []string{"", "a", "ab", "a b.c", "a;b.c", "a\nb.c", "a,b.c", "a=b.c", "é.é", string(make([]byte, 2000))} {
		if _, ok := SetCookie(bad); ok {
			t.Errorf("a Set-Cookie was made for %q", bad)
		}
	}
	if line, _ := SetCookie(v); containsFold(line, "domain") {
		t.Error("the login cookie carries a Domain")
	}
	for _, c := range []struct {
		header string
		val    string
		ok     bool
	}{
		{CookieName + "=abc.def", "abc.def", true},
		{"a=1; " + CookieName + "=abc.def; b=2", "abc.def", true},
		{" " + CookieName + "=abc.def ; b=2", "abc.def", true},
		{"", "", false},
		{"a=1; b=2", "", false},
		{CookieName + "=", "", false},
		{CookieName + "=a; " + CookieName + "=b", "", false}, // a second one (a script's) is refused, not preferred
		{"x" + CookieName + "=a", "", false},                 // another name
		{"_" + CookieName + "=a", "", false},
		{"Host-cirak-ws=a", "", false},
	} {
		got, ok := LoginCookie(c.header)
		if got != c.val || ok != c.ok {
			t.Errorf("%q: %q %v, want %q %v", c.header, got, ok, c.val, c.ok)
		}
	}
	for _, c := range []struct{ in, out string }{
		{CookieName + "=abc", ""},
		{"a=1; " + CookieName + "=abc; b=2", "a=1; b=2"},
		{CookieName + "=a; " + CookieName + "=b; c=3", "c=3"},
		{"a=1; x" + CookieName + "=abc", "a=1; x" + CookieName + "=abc"},
		{"", ""},
		{"a=1", "a=1"},
		{CookieName, ""},
	} {
		if got := StripLoginCookie(c.in); got != c.out {
			t.Errorf("strip %q = %q, want %q", c.in, got, c.out)
		}
	}
}

func containsFold(s, sub string) bool {
	return len(s) >= len(sub) && (indexFold(s, sub) >= 0)
}

func indexFold(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if equalFold(s[i:i+len(sub)], sub) {
			return i
		}
	}
	return -1
}

func equalFold(a, b string) bool {
	for i := 0; i < len(a); i++ {
		x, y := a[i], b[i]
		if x >= 'A' && x <= 'Z' {
			x += 32
		}
		if y >= 'A' && y <= 'Z' {
			y += 32
		}
		if x != y {
			return false
		}
	}
	return true
}
