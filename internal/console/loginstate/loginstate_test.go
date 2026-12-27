package loginstate

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)

const (
	dig1 = "1111111111111111111111111111111111111111111111111111111111111111"
	dig2 = "2222222222222222222222222222222222222222222222222222222222222222"
)

func newStore(t *testing.T) (*Store, *time.Time) {
	t.Helper()
	now := t0
	return &Store{Path: filepath.Join(t.TempDir(), "login-state.json"), Now: func() time.Time { return now }}, &now
}

func set(d string, subs ...string) Settings { return Settings{Digest: d, Identities: subs} }

func TestAMissingFileIsDraftAndNoSettingIsEverOn(t *testing.T) {
	s, _ := newStore(t)
	r, err := s.Read()
	if err != nil || Effective(r, set(dig1, "a")) != Draft || SignIn(r, set(dig1, "a")) {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestTheWayFromDraftThroughTestedToOn(t *testing.T) {
	s, now := newStore(t)
	st := set(dig1, "alice", "bob")
	if err := s.On(st); !errors.Is(err, ErrNotTested) {
		t.Fatalf("on without a test: %v", err)
	}
	if err := s.Test(st, "mallory"); !errors.Is(err, ErrNoIdentity) {
		t.Fatalf("a subject that is nobody's: %v", err)
	}
	if err := s.Test(st, "alice"); err != nil {
		t.Fatal(err)
	}
	if r, _ := s.Read(); Effective(r, st) != Tested || SignIn(r, st) {
		t.Fatalf("tested is not a way in: %+v", r)
	}
	*now = now.Add(9 * time.Minute)
	if err := s.On(st); err != nil {
		t.Fatalf("on within ten minutes: %v", err)
	}
	if r, _ := s.Read(); !SignIn(r, st) {
		t.Fatalf("not on: %+v", r)
	}
}

func TestATestOlderThanTenMinutesDoesNotTurnItOn(t *testing.T) {
	s, now := newStore(t)
	st := set(dig1, "alice")
	_ = s.Test(st, "alice")
	*now = now.Add(TestedFor + time.Second)
	if err := s.On(st); !errors.Is(err, ErrTestStale) {
		t.Fatalf("a stale test: %v", err)
	}
	if r, _ := s.Read(); SignIn(r, st) {
		t.Fatal("it is on")
	}
}

func TestAChangeOfTheSettingsReturnsTheProviderToDraft(t *testing.T) {
	s, _ := newStore(t)
	a := set(dig1, "alice")
	_ = s.Test(a, "alice")
	_ = s.On(a)
	b := set(dig2, "alice") // another issuer, client, secret file or identity list
	r, _ := s.Read()
	if Effective(r, b) != Draft || SignIn(r, b) {
		t.Fatalf("the old state counts for new settings: %+v", r)
	}
	if err := s.On(b); !errors.Is(err, ErrNotTested) {
		t.Fatalf("on for settings that were never tested: %v", err)
	}
	if err := s.Test(b, "alice"); err != nil {
		t.Fatal(err)
	}
	if r, _ = s.Read(); r.State != Tested || r.Digest != dig2 {
		t.Fatalf("a test of new settings starts from draft: %+v", r)
	}
}

func TestATestedSubjectThatIsNoLongerAnIdentityCannotTurnItOn(t *testing.T) {
	s, _ := newStore(t)
	_ = s.Test(set(dig1, "alice", "bob"), "alice")
	if err := s.On(set(dig1, "bob")); !errors.Is(err, ErrNotTested) { // alice was removed from the list, the digest would differ in life; the check stands by itself
		t.Fatalf("%v", err)
	}
}

func TestTheLastWayInCannotBeClosed(t *testing.T) {
	s, _ := newStore(t)
	st := set(dig1, "alice")
	_ = s.Test(st, "alice")
	_ = s.On(st)
	r, _ := s.Read()
	// proxy and both keep the proxy path: turning the provider off is allowed
	for _, mode := range []string{"", "proxy", "both"} {
		if err := WayIn(mode, r, st, true); err != nil {
			t.Errorf("%q: %v", mode, err)
		}
	}
	// oidc alone: on with a tested identity is a way in; nothing else is
	if err := WayIn("oidc", r, st, true); err != nil {
		t.Fatalf("oidc with the provider on and tested: %v", err)
	}
	if err := s.Off("oidc", st); !errors.Is(err, ErrLastWayIn) {
		t.Fatalf("turning the only provider off under oidc alone: %v", err)
	}
	if r2, _ := s.Read(); !SignIn(r2, st) {
		t.Fatal("the refused change was written")
	}
	if err := s.Off("both", st); err != nil {
		t.Fatalf("off under both: %v", err)
	}
	if err := WayIn("oidc", r, set(dig2, "alice"), true); !errors.Is(err, ErrLastWayIn) {
		t.Fatalf("oidc with changed settings: %v", err)
	}
	if err := WayIn("oidc", r, st, false); !errors.Is(err, ErrLastWayIn) {
		t.Fatalf("oidc with no provider: %v", err)
	}
	r.TestedSub = ""
	if err := WayIn("oidc", r, st, true); !errors.Is(err, ErrLastWayIn) {
		t.Fatalf("oidc with no tested identity: %v", err)
	}
}

func TestTheResetMakesEverythingDraftReadsTheModeAsProxyAndTurnsOnClearsIt(t *testing.T) {
	s, _ := newStore(t)
	st := set(dig1, "alice")
	_ = s.Test(st, "alice")
	_ = s.On(st)
	if err := s.Reset(); err != nil {
		t.Fatal(err)
	}
	r, _ := s.Read()
	if SignIn(r, st) || Effective(r, st) != Draft || ReadAs("oidc", r) != "proxy" || !r.Forced || r.ResetAt.IsZero() {
		t.Fatalf("after the reset: %+v", r)
	}
	if err := WayIn("oidc", r, st, true); err != nil {
		t.Fatalf("the reset is a way in: %v", err)
	}
	_ = s.Test(st, "alice") // a test is possible again, the mark stays
	if r, _ = s.Read(); !r.Forced {
		t.Fatal("a test cleared the mark")
	}
	if err := s.On(st); err != nil {
		t.Fatal(err)
	}
	if r, _ = s.Read(); r.Forced || ReadAs("oidc", r) != "oidc" {
		t.Fatalf("on did not end the mark: %+v", r)
	}
}

func TestAnUnreadableOrForeignFileIsNeverReadAsOnAndTheResetReplacesIt(t *testing.T) {
	for name, content := range map[string]string{
		"not json":      "on",
		"unknown field": `{"version":1,"state":"on","digest":"` + dig1 + `","extra":1}`,
		"bad state":     `{"version":1,"state":"yes","digest":"` + dig1 + `"}`,
		"version":       `{"version":2,"state":"on","digest":"` + dig1 + `"}`,
		"bad digest":    `{"version":1,"state":"on","digest":"zz"}`,
		"two objects":   `{"version":1,"state":"on","digest":"` + dig1 + `"}{"version":1}`,
		"too big":       `{"version":1,"state":"draft","tested_sub":"` + strings.Repeat("a", 5000) + `"}`,
	} {
		s, _ := newStore(t)
		if err := os.WriteFile(s.Path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if r, err := s.Read(); !errors.Is(err, ErrBadState) || SignIn(r, set(dig1, "a")) {
			t.Errorf("%s: %+v %v", name, r, err)
		}
		if err := s.Reset(); err != nil {
			t.Errorf("%s: the reset could not replace it: %v", name, err)
		} else if r, err := s.Read(); err != nil || !r.Forced {
			t.Errorf("%s: after the reset %+v %v", name, r, err)
		}
	}
	// a file other people can read, and a link
	s, _ := newStore(t)
	_ = os.WriteFile(s.Path, []byte(`{"version":1,"state":"draft"}`), 0o644)
	if _, err := s.Read(); !errors.Is(err, ErrBadState) {
		t.Fatalf("a world-readable file: %v", err)
	}
	s2, _ := newStore(t)
	target := filepath.Join(filepath.Dir(s2.Path), "target")
	_ = os.WriteFile(target, []byte(`{"version":1,"state":"on","digest":"`+dig1+`"}`), 0o600)
	_ = os.Symlink(target, s2.Path)
	if _, err := s2.Read(); !errors.Is(err, ErrBadState) {
		t.Fatalf("a link: %v", err)
	}
	var none *Store
	if _, err := none.Read(); !errors.Is(err, ErrNoStateFile) {
		t.Fatalf("no store: %v", err)
	}
}

func TestTheFileIsPrivateAndWrittenWhole(t *testing.T) {
	s, _ := newStore(t)
	_ = s.Test(set(dig1, "alice"), "alice")
	fi, err := os.Stat(s.Path)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("%v %v", fi, err)
	}
	ents, _ := os.ReadDir(filepath.Dir(s.Path))
	if len(ents) != 2 { // the state file and its lock file
		t.Fatalf("a temporary file is left: %v", ents)
	}
	b, _ := os.ReadFile(s.Path)
	for _, bad := range []string{"secret", "token", "http"} {
		if strings.Contains(string(b), bad) {
			t.Fatalf("the file says %q: %s", bad, b)
		}
	}
}

func TestATestTicketOpensTheTestOnceAndOnlyWhileItIsYoung(t *testing.T) {
	s, now := newStore(t)
	tk, err := s.NewTicket()
	if err != nil || len(tk) != 32 {
		t.Fatalf("%q %v", tk, err)
	}
	b, _ := os.ReadFile(s.Path)
	if strings.Contains(string(b), tk) {
		t.Fatalf("the ticket itself is in the file: %s", b)
	}
	for _, bad := range []string{"", "x", strings.Repeat("0", 32), strings.ToUpper(tk), tk + "0", tk[:31]} {
		if err := s.TakeTicket(bad); !errors.Is(err, ErrNoTicket) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	if err := s.TakeTicket(tk); err != nil {
		t.Fatalf("the right ticket after wrong ones: %v", err)
	}
	if err := s.TakeTicket(tk); !errors.Is(err, ErrNoTicket) {
		t.Fatalf("a second use: %v", err)
	}
	tk2, _ := s.NewTicket()
	*now = now.Add(TicketFor + time.Second)
	if err := s.TakeTicket(tk2); !errors.Is(err, ErrNoTicket) {
		t.Fatalf("an old ticket: %v", err)
	}
	tk3, _ := s.NewTicket()
	tk4, _ := s.NewTicket()
	if err := s.TakeTicket(tk3); !errors.Is(err, ErrNoTicket) {
		t.Fatalf("a replaced ticket: %v", err)
	}
	if err := s.TakeTicket(tk4); err != nil {
		t.Fatal(err)
	}
}

func TestTheResetKillsAnOpenTicket(t *testing.T) {
	s, _ := newStore(t)
	tk, _ := s.NewTicket()
	_ = s.Reset()
	if err := s.TakeTicket(tk); !errors.Is(err, ErrNoTicket) {
		t.Fatalf("a ticket outlived the reset: %v", err)
	}
}
