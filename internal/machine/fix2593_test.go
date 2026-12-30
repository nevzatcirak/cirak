package machine

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// FIX-2593 (task #2604): the P2 and the P3s of R2593-C (#2599) on NODE-N2.

// P2-1: a clock never acts on a choice made after the absence it counted.
func TestAChoiceMadeLaterNeverRemovesAMachineForAnAbsenceThatWasAllowedWhenItHappened(t *testing.T) {
	r := newPairRig(t)
	r.p.gap = 4000 * day
	r.addMachine(t, "laptop")
	if err := r.p.SetAbsence("default", "laptop", AbsenceNever); err != nil {
		t.Fatal(err)
	}
	r.p.Tick(r.now())
	r.advance(100 * day)
	r.p.Tick(r.now())
	if m := r.info(t, "laptop"); m.AwayS != 0 {
		t.Fatalf("a machine under never counted %d s", m.AwayS)
	}
	if err := r.p.SetAbsence("default", "laptop", 30); err != nil {
		t.Fatal(err)
	}
	if got := r.p.Tick(r.now()); len(got) != 0 {
		t.Fatalf("100 days that never allowed removed the machine the minute 30 was chosen: %v", got)
	}
	r.advance(29 * day)
	if got := r.p.Tick(r.now()); len(got) != 0 {
		t.Fatalf("removed 29 days after the choice: %v", got)
	}
	r.advance(2 * day)
	if got := r.p.Tick(r.now()); len(got) != 1 {
		t.Fatalf("not removed 31 days after the choice: %v", got)
	}
}

func TestAShorterChoiceStartsTheClockFromNowAndTheSameChoiceChangesNothing(t *testing.T) {
	r := newPairRig(t)
	r.p.gap = 4000 * day
	r.addMachine(t, "laptop")
	r.p.Tick(r.now())
	r.advance(29 * day)
	r.p.Tick(r.now())
	if err := r.p.SetAbsence("default", "laptop", 30); err != nil { // the same as the default in force
		t.Fatal(err)
	}
	if m := r.info(t, "laptop"); !near(m.AwayS, int64(29*day/time.Second), 5) {
		t.Fatalf("choosing what is already in force reset the clock: %+v", m)
	}
	if b, _ := os.ReadFile(r.dir + "/registry.json"); !strings.Contains(string(b), `"away_s":`) {
		t.Fatalf("the test needs the 29 days in the file first: %s", b)
	}
	if err := r.p.SetAbsence("default", "laptop", 7); err != nil {
		t.Fatal(err)
	}
	// the file holds the reset at once (before any count): a restart does not bring the 29 days back
	if b, _ := os.ReadFile(r.dir + "/registry.json"); strings.Contains(string(b), `"away_s":`) {
		t.Fatalf("the registry still holds the old clock: %s", b)
	}
	if got := r.p.Tick(r.now()); len(got) != 0 {
		t.Fatalf("a machine away 29 days was removed the minute 7 was chosen: %v", got)
	}
	if m := r.info(t, "laptop"); m.AwayS != 0 || m.RemovesInS < int64(6*day/time.Second) {
		t.Fatalf("%+v", m)
	}
}

// P3-1
func TestTheRegistryMethodRefusesAChoiceThatTheLoaderWouldRefuse(t *testing.T) {
	r := newPairRig(t)
	r.addMachine(t, "laptop")
	for _, bad := range []int{5, -2, 365} {
		if ok, err := r.reg.SetAbsence("laptop", bad); ok || !errors.Is(err, ErrAbsenceChoice) {
			t.Errorf("%d: %v %v", bad, ok, err)
		}
	}
	if _, err := OpenFileRegistry(r.dir+"/registry.json", false); err != nil {
		t.Fatalf("the file no longer loads: %v", err)
	}
}

// P3-2: the decision to remove is made again at the moment of removal.
func TestAMachineThatLinksOrIsGivenMoreTimeInTheWindowBeforeTheRemovalIsKept(t *testing.T) {
	for _, c := range []string{"links", "never", "ninety"} {
		r := newPairRig(t)
		r.p.gap = 4000 * day
		priv := r.addMachine(t, "laptop")
		r.p.Tick(r.now())
		r.advance(31 * day)
		var stop func()
		r.p.afterDue = func() {
			if c == "links" {
				stop = r.link(t, "laptop", priv)
			} else if err := r.p.SetAbsence("default", "laptop", map[string]int{"never": AbsenceNever, "ninety": 90}[c]); err != nil {
				t.Error(err)
			}
		}
		got := r.p.Tick(r.now())
		r.p.afterDue = nil
		if stop != nil {
			defer stop()
		}
		if len(got) != 0 {
			t.Errorf("%s: removed %v", c, got)
		}
		if _, known := r.reg.Key("laptop"); !known {
			t.Errorf("%s: the machine is gone", c)
		}
	}
}

// P3-3
func TestPairingIsSwitchedOnOnceAndASecondCallIsRefusedAndStartsNothing(t *testing.T) {
	r := newPairRig(t)
	first := r.h.Pairing()
	p, err := r.h.EnablePairing(r.key, r.reg, joinName)
	if p != nil || !errors.Is(err, ErrPairingOn) {
		t.Fatalf("%v %v", p, err)
	}
	if r.h.Pairing() != first {
		t.Fatal("the second call replaced the first")
	}
}

// P3-4: the link held for a minute is measured from the moment it was up, and the first dial is spread.
func TestAStableLinkIsMeasuredFromWhenItWasUpAndNotFromTheDial(t *testing.T) {
	var mu sync.Mutex
	clock := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	var pauses []time.Duration
	calls := 0
	ctx, cancel := context.WithCancel(context.Background())
	l := &Link{Addr: "x", Now: func() time.Time { mu.Lock(); defer mu.Unlock(); return clock }, Spread: func() float64 { return 0.5 },
		Sleep: func(_ context.Context, d time.Duration) error {
			mu.Lock()
			pauses = append(pauses, d)
			mu.Unlock()
			return nil
		}}
	adv := func(d time.Duration) { mu.Lock(); clock = clock.Add(d); mu.Unlock() }
	l.serve = func(context.Context, string) error {
		mu.Lock()
		calls++
		n := calls
		mu.Unlock()
		switch n {
		case 1, 2:
			adv(2 * time.Minute) // a dial that hangs two minutes and fails: never linked
			return errors.New("timeout")
		case 3:
			l.up()
			adv(2 * time.Minute) // linked for two minutes
			return nil
		case 4:
			l.up()
			adv(10 * time.Second) // linked for ten seconds only
			return nil
		}
		cancel()
		return nil
	}
	_ = l.Run(ctx)
	mu.Lock()
	defer mu.Unlock()
	// pauses[0] is the first dial's own; then after dial 1: 1 s, after dial 2: 2 s, after dial 3 (stable): 1 s, after dial 4 (short): 2 s
	want := []time.Duration{2500 * time.Millisecond, time.Second, 2 * time.Second, time.Second, 2 * time.Second}
	if len(pauses) < len(want) {
		t.Fatalf("%v", pauses)
	}
	for i, w := range want {
		if pauses[i] != w {
			t.Fatalf("pause %d is %v, want %v (all %v)", i, pauses[i], w, pauses)
		}
	}
}

func TestNoPauseIsLongerThanFiveMinutesWhateverTheSpread(t *testing.T) {
	for n := 1; n < 40; n++ {
		for _, u := range []float64{0, 0.3, 0.5, 0.999999, 1, 5} {
			if d := linkPause(n, u); d > 5*time.Minute || d <= 0 {
				t.Fatalf("pause %d at %v is %v", n, u, d)
			}
		}
	}
}

// P3-6: the survivors of the review.
func TestTheFirstCountAfterAStartAddsExactlyNothing(t *testing.T) {
	r := newPairRig(t)
	r.addMachine(t, "laptop")
	r.advance(time.Hour) // a long while after the hub was made
	r.p.lastTick = time.Time{}
	r.p.Tick(r.now())
	if m := r.info(t, "laptop"); m.AwayS != 0 {
		t.Fatalf("the first count added %d s", m.AwayS)
	}
}

func TestTheClockIsWrittenOnlyWhenItGrewTenMinutesOrFell(t *testing.T) {
	r := newPairRig(t)
	r.addMachine(t, "laptop")
	file := r.dir + "/registry.json"
	r.p.Tick(r.now())
	for i := 0; i < 8; i++ { // 8 minutes in minute steps
		r.advance(time.Minute)
		r.p.Tick(r.now())
	}
	if b, _ := os.ReadFile(file); strings.Contains(string(b), "away_s") {
		t.Fatalf("written before ten minutes: %s", b)
	}
	for i := 0; i < 3; i++ {
		r.advance(time.Minute)
		r.p.Tick(r.now())
	}
	if b, _ := os.ReadFile(file); !strings.Contains(string(b), "away_s") {
		t.Fatalf("not written after eleven minutes: %s", b)
	}
}

func TestAMachineIsRemovedAtTheMinuteItsTimeIsOverNotAfter(t *testing.T) {
	r := newPairRig(t)
	r.p.gap = 4000 * day
	r.addMachine(t, "laptop")
	if err := r.p.SetAbsence("default", "laptop", 7); err != nil {
		t.Fatal(err)
	}
	r.p.Tick(r.now())
	r.advance(7*day - time.Second)
	if got := r.p.Tick(r.now()); len(got) != 0 {
		t.Fatalf("removed a second early: %v", got)
	}
	r.advance(time.Second) // exactly 7 days
	if got := r.p.Tick(r.now()); len(got) != 1 {
		t.Fatalf("not removed at exactly its limit: %v", got)
	}
}

func TestTheAuditOfAnAbsenceRemovalNamesTheMachineAndNeverItsKey(t *testing.T) {
	r := newPairRig(t)
	r.p.gap = 4000 * day
	priv := r.addMachine(t, "laptop")
	r.p.Tick(r.now())
	r.advance(31 * day)
	r.p.Tick(r.now())
	if !r.audit.has("machine_removed_absent") {
		t.Fatal("no audit line")
	}
	if strings.Contains(r.audit.text(), hex.EncodeToString(priv.Public().(ed25519.PublicKey))) {
		t.Fatal("the audit holds the key")
	}
}

func TestAForgottenKeyGetsTheSameRefusalAsAKeyThatWasNeverPaired(t *testing.T) {
	r := newPairRig(t)
	priv := r.addMachine(t, "laptop")
	if err := r.p.RemoveAndForget("default", "laptop"); err != nil {
		t.Fatal(err)
	}
	try := func(id string, key ed25519.PrivateKey) string {
		a, _ := NewAgent(id, key, newFake("docker"), nil)
		a.Pin(r.key.Public())
		err := a.Serve(context.Background(), r.addr)
		if err == nil {
			t.Fatal("connected")
		}
		return err.Error()
	}
	_, other, _ := ed25519.GenerateKey(nil)
	if a, b := try("laptop", priv), try("never-paired", other); a != b {
		t.Fatalf("a forgotten key is told %q, a stranger %q", a, b)
	}
}
