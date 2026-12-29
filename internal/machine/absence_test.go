package machine

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/owner"
)

// NODE-N2 (ADR-042 A2 sections 3 and 7, N5 main side): the time a machine may be away, the away clock, the view and the removal. Fake keys, loopback, a clock the test moves.

const day = 24 * time.Hour

func (r *pairRig) addMachine(t *testing.T, id string) ed25519.PrivateKey {
	t.Helper()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	if err := r.reg.Add(Entry{ID: id, Name: id, PublicKey: hex.EncodeToString(pub)}); err != nil {
		t.Fatal(err)
	}
	return priv
}

// link connects the machine and waits for the hub to see it; the returned function ends the link and waits for the hub to see that.
func (r *pairRig) link(t *testing.T, id string, priv ed25519.PrivateKey) (stop func()) {
	t.Helper()
	a, err := NewAgent(id, priv, newFake("docker"), nil)
	if err != nil {
		t.Fatal(err)
	}
	a.Pin(r.key.Public())
	return (&rig{t: t, hub: r.h, addr: r.addr}).serve(a)
}

func (r *pairRig) waitConnected(t *testing.T, id string, want bool) {
	t.Helper()
	for i := 0; i < 500; i++ {
		if r.h.Connected(id) == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%s connected=%v did not become %v", id, !want, want)
}

func (r *pairRig) waitAway(t *testing.T, id string) {
	t.Helper()
	for i := 0; i < 300; i++ {
		if !r.h.Connected(id) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the hub still sees " + id)
}

func (r *pairRig) info(t *testing.T, id string) MachineInfo {
	t.Helper()
	for _, m := range r.p.Machines() {
		if m.ID == id {
			return m
		}
	}
	t.Fatalf("no %s in %+v", id, r.p.Machines())
	return MachineInfo{}
}

func near(got, want, slack int64) bool { return got >= want-slack && got <= want+slack }

func TestAMachineAwayLongerThanItsTimeIsRemovedAndNotBefore(t *testing.T) {
	r := newPairRig(t)
	r.p.gap = 48 * time.Hour // so that a test can move the clock by days in one count
	r.addMachine(t, "laptop")
	t0 := r.now()
	if got := r.p.Tick(t0); len(got) != 0 {
		t.Fatalf("the first count removed %v", got)
	}
	r.advance(29 * day)
	if got := r.p.Tick(r.now()); len(got) != 0 {
		t.Fatalf("removed after 29 days with the default of 30: %v", got)
	}
	m := r.info(t, "laptop")
	if m.State != "away" || m.RemoveAfterDays != 30 || !near(m.AwayS, int64(29*day/time.Second), 5) || !near(m.RemovesInS, int64(day/time.Second), 5) {
		t.Fatalf("%+v", m)
	}
	r.advance(2 * day)
	got := r.p.Tick(r.now())
	if len(got) != 1 || got[0] != "laptop" {
		t.Fatalf("not removed after 31 days: %v", got)
	}
	if _, known := r.reg.Key("laptop"); known || r.reg.Len() != 0 {
		t.Fatal("the removed machine is still in the registry")
	}
	if !r.audit.has("machine_removed_absent") {
		t.Error("no audit line of the removal")
	}
}

func TestTheOwnerChoosesSevenThirtyNinetyOrNever(t *testing.T) {
	if got := AbsenceChoices(); len(got) != 4 || got[0] != 7 || got[1] != 30 || got[2] != 90 || got[3] != AbsenceNever {
		t.Fatalf("the choices are %v", got)
	}
	for _, c := range []struct {
		days         int
		before, over time.Duration
	}{{7, 6 * day, 2 * day}, {90, 89 * day, 2 * day}} {
		r := newPairRig(t)
		r.p.gap = 400 * day
		r.addMachine(t, "laptop")
		if err := r.p.SetAbsence("default", "laptop", c.days); err != nil {
			t.Fatal(err)
		}
		r.p.Tick(r.now())
		r.advance(c.before)
		if got := r.p.Tick(r.now()); len(got) != 0 {
			t.Fatalf("%d days: removed after %v", c.days, c.before)
		}
		r.advance(c.over)
		if got := r.p.Tick(r.now()); len(got) != 1 {
			t.Fatalf("%d days: not removed after %v more", c.days, c.over)
		}
	}
	r := newPairRig(t)
	r.p.gap = 4000 * day
	r.addMachine(t, "laptop")
	if err := r.p.SetAbsence("default", "laptop", AbsenceNever); err != nil {
		t.Fatal(err)
	}
	r.p.Tick(r.now())
	r.advance(2000 * day)
	if got := r.p.Tick(r.now()); len(got) != 0 {
		t.Fatalf("never: removed %v", got)
	}
	if m := r.info(t, "laptop"); m.RemoveAfterDays != AbsenceNever || m.RemovesInS != -1 {
		t.Fatalf("%+v", m)
	}
	// anything else is refused and changes nothing
	for _, bad := range []int{0, 1, 14, 365, -2} {
		if err := r.p.SetAbsence("default", "laptop", bad); !errors.Is(err, ErrAbsenceChoice) {
			t.Errorf("%d: %v", bad, err)
		}
	}
	if err := r.p.SetAbsence("default", "nobody", 7); !errors.Is(err, ErrNoMachine) {
		t.Errorf("an unknown machine: %v", err)
	}
	if err := r.p.SetAbsence("someone-else", "laptop", 7); !errors.Is(err, owner.ErrNotSupported) {
		t.Errorf("another owner: %v", err)
	}
	if m := r.info(t, "laptop"); m.RemoveAfterDays != AbsenceNever {
		t.Fatalf("a refused choice changed it: %+v", m)
	}
}

func TestALinkedMachineNeverCountsAndTheClockStartsAgainAtZeroWhenItLinks(t *testing.T) {
	r := newPairRig(t)
	r.p.gap = 48 * time.Hour
	priv := r.addMachine(t, "laptop")
	stop := r.link(t, "laptop", priv)
	r.p.Tick(r.now())
	r.advance(60 * day)
	if got := r.p.Tick(r.now()); len(got) != 0 {
		t.Fatalf("a linked machine was removed: %v", got)
	}
	if m := r.info(t, "laptop"); m.State != "connected" || m.AwayS != 0 {
		t.Fatalf("%+v", m)
	}
	stop()
	r.waitAway(t, "laptop")
	r.p.Tick(r.now())
	r.advance(20 * day)
	if got := r.p.Tick(r.now()); len(got) != 0 {
		t.Fatalf("20 days away: %v", got)
	}
	if m := r.info(t, "laptop"); m.State != "away" || !near(m.AwayS, int64(20*day/time.Second), 5) {
		t.Fatalf("the 60 linked days counted: %+v", m)
	}
	stop = r.link(t, "laptop", priv) // it comes back: the clock is zero again
	r.p.Tick(r.now())
	if m := r.info(t, "laptop"); m.AwayS != 0 || m.State != "connected" {
		t.Fatalf("%+v", m)
	}
	stop()
	r.waitAway(t, "laptop")
	r.p.Tick(r.now())
	r.advance(20 * day) // 20 + 20 would be over 30 days if the clock had not started again
	if got := r.p.Tick(r.now()); len(got) != 0 {
		t.Fatalf("the clock did not start again: %v", got)
	}
}

func TestTheBridgesOwnDowntimeIsNotCounted(t *testing.T) {
	r := newPairRig(t)
	r.p.gap = 48 * time.Hour
	r.addMachine(t, "laptop")
	r.p.Tick(r.now())
	r.advance(10 * day)
	r.p.Tick(r.now())
	// the Bridge stops; a hundred days pass; it starts again on the same registry file
	r.h.Close()
	r.advance(100 * day)
	reg, err := OpenFileRegistry(r.dir+"/registry.json", false)
	if err != nil {
		t.Fatal(err)
	}
	h2 := NewHub(reg, r.audit.add)
	h2.setNow(r.now)
	p2, err := h2.EnablePairing(r.key, reg, joinName)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h2.Close)
	p2.gap = 48 * time.Hour
	if got := p2.Tick(r.now()); len(got) != 0 {
		t.Fatalf("the first count after a start removed %v", got)
	}
	var m MachineInfo
	for _, x := range p2.Machines() {
		m = x
	}
	if !near(m.AwayS, int64(10*day/time.Second), 600) {
		t.Fatalf("the downtime was counted, or the clock was lost: %+v", m)
	}
	r.advance(time.Hour)
	p2.Tick(r.now())
	for _, x := range p2.Machines() {
		m = x
	}
	if !near(m.AwayS, int64((10*day+time.Hour)/time.Second), 600) {
		t.Fatalf("the clock does not go on after the start: %+v", m)
	}
}

func TestAClockThatJumpsOrAHubThatStoodStillCountsAtMostFiveMinutes(t *testing.T) {
	r := newPairRig(t)
	r.addMachine(t, "laptop")
	r.p.Tick(r.now())
	r.advance(40 * day)
	r.p.Tick(r.now())
	if m := r.info(t, "laptop"); m.AwayS < 0 || m.AwayS > 300 {
		t.Fatalf("a jump of 40 days counted %d s", m.AwayS)
	}
	before := r.info(t, "laptop").AwayS
	r.advance(-3 * day) // the clock goes back
	r.p.Tick(r.now())
	if m := r.info(t, "laptop"); m.AwayS != before {
		t.Fatalf("a clock that went back changed the count: %d -> %d", before, m.AwayS)
	}
}

func TestRemoveAndForgetLeavesNothingAndTheOldKeyIsAStranger(t *testing.T) {
	r := newPairRig(t)
	priv := r.addMachine(t, "laptop")
	hexKey := hex.EncodeToString(priv.Public().(ed25519.PublicKey))
	stop := r.link(t, "laptop", priv)
	defer stop()
	if err := r.p.RemoveAndForget("someone-else", "laptop"); !errors.Is(err, owner.ErrNotSupported) {
		t.Fatalf("another owner: %v", err)
	}
	if err := r.p.RemoveAndForget("default", "nobody"); !errors.Is(err, ErrNoMachine) {
		t.Fatalf("an unknown machine: %v", err)
	}
	if !r.h.Connected("laptop") {
		t.Fatal("a refused removal ended the link")
	}
	if err := r.p.RemoveAndForget("default", "laptop"); err != nil {
		t.Fatal(err)
	}
	r.waitAway(t, "laptop")
	if _, known := r.reg.Key("laptop"); known {
		t.Fatal("the key is still a machine's")
	}
	b, err := os.ReadFile(r.dir + "/registry.json")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "laptop") || strings.Contains(string(b), hexKey) {
		t.Fatalf("a trace of the machine is in the registry file: %s", b)
	}
	if !r.audit.has("machine_forgotten") {
		t.Error("no audit line")
	}
	if strings.Contains(r.audit.text(), hexKey) {
		t.Error("the audit holds the key")
	}
	// the old key asks to connect: it is a stranger, the same refusal as any other
	a, _ := NewAgent("laptop", priv, newFake("docker"), nil)
	a.Pin(r.key.Public())
	if err := a.Serve(t.Context(), r.addr); err == nil {
		t.Fatal("a forgotten machine connected")
	}
	if len(r.p.Machines()) != 0 {
		t.Fatalf("%+v", r.p.Machines())
	}
}

func TestTheRegistryRefusesAChoiceOrAClockOutOfRangeAndAnOldFileStillLoads(t *testing.T) {
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	k := hex.EncodeToString(pub)
	mk := func(extra string) []byte {
		return []byte(`{"machines":[{"id":"laptop","public_key":"` + k + `"` + extra + `}]}`)
	}
	for _, bad := range []string{`,"remove_after_days":14`, `,"remove_after_days":-2`, `,"remove_after_days":365`, `,"away_s":-1`, `,"away_s":99999999999`} {
		if _, err := ParseRegistry(mk(bad)); !errors.Is(err, ErrRegistry) {
			t.Errorf("%s: %v", bad, err)
		}
	}
	for _, ok := range []string{``, `,"remove_after_days":7`, `,"remove_after_days":-1,"away_s":86400`} {
		if _, err := ParseRegistry(mk(ok)); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
}
