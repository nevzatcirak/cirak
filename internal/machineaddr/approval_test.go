package machineaddr

import (
	"fmt"
	"net/netip"
	"reflect"
	"strings"
	"testing"
	"time"
)

type rig struct {
	a      *Approvals
	now    time.Time
	events []Event
}

func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{now: time.Date(2027, 1, 4, 10, 0, 0, 0, time.UTC)}
	r.a = New(ProposedPolicy(), func() time.Time { return r.now }, func(e Event) { r.events = append(r.events, e) })
	return r
}

func (r *rig) tick(d time.Duration) { r.now = r.now.Add(d) }

func (r *rig) try(machine, addr string) Decision {
	return r.a.Admit(Attempt{Owner: "default", MachineID: machine, MachineName: "box-" + machine, Addr: netip.MustParseAddr(addr), Proven: true, Paired: true})
}

func (r *rig) names() []string {
	var out []string
	for _, e := range r.events {
		out = append(out, e.Name)
	}
	return out
}

func (r *rig) count(name string) int {
	n := 0
	for _, e := range r.events {
		if e.Name == name {
			n++
		}
	}
	return n
}

func key(t *testing.T, s string) Key {
	t.Helper()
	k, err := Normalize(netip.MustParseAddr(s))
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestTheProposedNumbersAreSection14s(t *testing.T) {
	want := Policy{MaxApproved: 8, MaxWaitingOwner: 8, MaxWaitingMachine: 2, SuspendAfter: 3, WaitFor: 10 * time.Minute, RefuseFor: 24 * time.Hour, Backoff: 30 * time.Second,
		UnusedFor: 90 * 24 * time.Hour, SuspendWithin: 24 * time.Hour, AuditEvery: time.Minute}
	if got := ProposedPolicy(); got != want {
		t.Fatalf("%+v", got)
	}
}

func TestAnAddressIsComparedWholeForIPv4AndByItsSlash64ForIPv6(t *testing.T) {
	cases := map[string]Key{
		"203.0.113.7":                    "203.0.113.7",
		"::ffff:203.0.113.7":             "203.0.113.7",
		"2001:db8:1:2::1":                "2001:db8:1:2::/64",
		"2001:db8:1:2:ffff:ffff:ffff:ff": "2001:db8:1:2::/64",
		"2001:db8:1:3::1":                "2001:db8:1:3::/64",
		"127.0.0.1":                      "127.0.0.1",
		"::1":                            "::/64",
	}
	for in, want := range cases {
		if got := key(t, in); got != want {
			t.Errorf("%s: %q, want %q", in, got, want)
		}
	}
	for _, bad := range []string{"0.0.0.0", "::", "fe80::1%eth0", "fe80::1", "169.254.1.1", "::ffff:169.254.1.1", "224.0.0.1", "ff02::1"} {
		if _, err := Normalize(netip.MustParseAddr(bad)); err == nil {
			t.Errorf("%s was normalised", bad)
		}
	}
	if _, err := Normalize(netip.Addr{}); err == nil {
		t.Error("the zero address was normalised")
	}
}

func TestAnUnpairedOrUnprovenKeyGetsTheSameAnswerAndLeavesNothing(t *testing.T) {
	r := newRig(t)
	for i, at := range []Attempt{
		{Owner: "default", MachineID: "m1", Addr: netip.MustParseAddr("203.0.113.7"), Proven: true, Paired: false},
		{Owner: "default", MachineID: "m1", Addr: netip.MustParseAddr("203.0.113.7"), Proven: false, Paired: true},
		{Owner: "default", MachineID: "m1", Addr: netip.MustParseAddr("203.0.113.8"), Proven: false, Paired: false},
	} {
		d := r.a.Admit(at)
		if d.Outcome != Refused || d.Reason != ReasonUnpaired || d.Conn != nil {
			t.Fatalf("%d: %+v", i, d)
		}
	}
	if len(r.a.Waiting("default")) != 0 {
		t.Fatal("an unpaired machine is in the approval list")
	}
	// counted and rate-limited: one line now, the rest counted into the next one
	if r.count("machine.unpaired_refused") != 1 {
		t.Fatalf("%v", r.names())
	}
	for _, e := range r.events {
		if e.MachineID != "" || e.Address != "" {
			t.Fatalf("an unpaired line names a machine or an address: %+v", e)
		}
	}
	r.tick(time.Minute)
	r.a.Admit(Attempt{Owner: "default", MachineID: "m9", Addr: netip.MustParseAddr("198.51.100.1")})
	if r.count("machine.unpaired_refused") != 2 || r.events[len(r.events)-1].Suppressed != 2 {
		t.Fatalf("%+v", r.events)
	}
}

func TestANewAddressWaitsAndIsClosedAtOnceWithNoWork(t *testing.T) {
	r := newRig(t)
	d := r.try("m1", "203.0.113.7")
	if d.Outcome != Waiting || d.Reason != ReasonWaiting || d.Conn != nil || d.Key != "203.0.113.7" {
		t.Fatalf("%+v", d)
	}
	w := r.a.Waiting("default")
	if len(w) != 1 || w[0].MachineID != "m1" || w[0].MachineName != "box-m1" || w[0].Key != "203.0.113.7" || !w[0].Since.Equal(r.now) {
		t.Fatalf("%+v", w)
	}
	if got := r.names(); !reflect.DeepEqual(got, []string{"machine.address_waiting"}) {
		t.Fatalf("%v", got)
	}
	e := r.events[0]
	if e.Owner != "default" || e.MachineID != "m1" || e.MachineName != "box-m1" || e.Address != "203.0.113.7" {
		t.Fatalf("%+v", e)
	}
}

func TestTheBridgeEnforcesTheBackOffAndAnEarlyAttemptRenewsNothing(t *testing.T) {
	r := newRig(t)
	r.try("m1", "203.0.113.7")
	r.tick(10 * time.Second)
	if d := r.try("m1", "203.0.113.7"); d.Outcome != Waiting || d.Reason != ReasonWaiting {
		t.Fatalf("%+v", d)
	}
	if r.count("machine.address_waiting") != 1 {
		t.Fatalf("an early attempt was logged: %v", r.names())
	}
	// the entry's ten minutes run from when it was made: renewals do not keep it alive
	for i := 0; i < 20; i++ {
		r.tick(31 * time.Second)
		r.try("m1", "203.0.113.7")
	}
	if r.count("machine.address_expired") != 1 {
		t.Fatalf("renewals kept the entry beyond its ten minutes: %v", r.names())
	}
	// a renewal after the back-off is logged, at most once a minute per machine and address
	r2 := newRig(t)
	r2.try("m1", "203.0.113.7")
	r2.tick(31 * time.Second)
	r2.try("m1", "203.0.113.7")
	r2.tick(31 * time.Second)
	r2.try("m1", "203.0.113.7")
	if r2.count("machine.address_waiting") != 2 {
		t.Fatalf("%v", r2.names())
	}
	// an attempt inside the back-off is not a renewal: it does not write the line the minute would allow
	r3 := newRig(t)
	r3.try("m1", "203.0.113.7")
	r3.tick(40 * time.Second)
	r3.try("m1", "203.0.113.7") // a renewal, not logged (inside the minute)
	r3.tick(25 * time.Second)
	r3.try("m1", "203.0.113.7") // 65 s after the line, but 25 s after the renewal: inside the back-off
	if r3.count("machine.address_waiting") != 1 {
		t.Fatalf("an attempt inside the back-off renewed the entry: %v", r3.names())
	}
	// another machine's lines are not hidden by the first one's
	r2.try("m2", "198.51.100.9")
	if r2.count("machine.address_waiting") != 3 {
		t.Fatalf("%v", r2.names())
	}
}

func TestAFullWaitingListRefusesAndMakesNoEntry(t *testing.T) {
	r := newRig(t)
	r.try("m1", "203.0.113.1")
	r.try("m1", "203.0.113.2")
	if d := r.try("m1", "203.0.113.3"); d.Outcome != Refused || d.Reason != ReasonRefused {
		t.Fatalf("third entry of one machine: %+v", d)
	}
	if len(r.a.Waiting("default")) != 2 || r.count("machine.address_refused") != 1 {
		t.Fatalf("%v %v", r.a.Waiting("default"), r.names())
	}
	for i := 2; i <= 4; i++ {
		r.try(fmt.Sprintf("m%d", i), "198.51.100.1")
		r.try(fmt.Sprintf("m%d", i), "198.51.100.2")
	}
	if len(r.a.Waiting("default")) != 8 {
		t.Fatalf("%d", len(r.a.Waiting("default")))
	}
	if d := r.try("m5", "192.0.2.1"); d.Outcome != Refused || d.Reason != ReasonRefused {
		t.Fatalf("ninth entry of one owner: %+v", d)
	}
	if len(r.a.Waiting("default")) != 8 {
		t.Fatal("an entry was made past the owner's bound")
	}
	// another owner has its own list
	d := r.a.Admit(Attempt{Owner: "other", MachineID: "m1", Addr: netip.MustParseAddr("192.0.2.1"), Proven: true, Paired: true})
	if d.Outcome != Waiting {
		t.Fatalf("%+v", d)
	}
}

func TestOnceAdmitsOneConnectionAndIsNeverStored(t *testing.T) {
	r := newRig(t)
	k := r.try("m1", "203.0.113.7").Key
	if _, err := r.a.Answer("default", "m1", k, Once, "alice"); err != nil {
		t.Fatal(err)
	}
	d := r.try("m1", "203.0.113.7")
	if d.Outcome != Admitted || d.Conn == nil || d.Conn.Answer != Once || d.Conn.Key != k {
		t.Fatalf("%+v", d)
	}
	if len(r.a.Approved("default", "m1")) != 0 {
		t.Fatal("once was stored")
	}
	r.a.End(d.Conn)
	r.tick(time.Minute)
	if d := r.try("m1", "203.0.113.7"); d.Outcome != Waiting {
		t.Fatalf("once lasted beyond its connection: %+v", d)
	}
	found := false
	for _, e := range r.events {
		if e.Name == "machine.address_approved" && e.Answer == Once && e.By == "alice" && e.Address == k {
			found = true
		}
	}
	if !found {
		t.Fatalf("%+v", r.events)
	}
}

func TestOnceThatIsNotUsedEndsWithTheWait(t *testing.T) {
	r := newRig(t)
	k := r.try("m1", "203.0.113.7").Key
	_, _ = r.a.Answer("default", "m1", k, Once, "alice")
	r.tick(11 * time.Minute)
	if d := r.try("m1", "203.0.113.7"); d.Outcome != Waiting {
		t.Fatalf("an unused once lasted: %+v", d)
	}
}

func TestAlwaysApprovesTheAddressAndRecordsItsLastUse(t *testing.T) {
	r := newRig(t)
	k := r.try("m1", "2001:db8:1:2::1").Key
	if _, err := r.a.Answer("default", "m1", k, Always, "alice"); err != nil {
		t.Fatal(err)
	}
	r.tick(time.Hour)
	d := r.try("m1", "2001:db8:1:2::abcd") // the same /64
	if d.Outcome != Admitted || d.Conn.Answer != Always {
		t.Fatalf("%+v", d)
	}
	r.a.End(d.Conn)
	ap := r.a.Approved("default", "m1")
	if len(ap) != 1 || ap[0].Key != k || !ap[0].LastUsed.Equal(r.now) || !ap[0].Added.Equal(r.now.Add(-time.Hour)) {
		t.Fatalf("%+v", ap)
	}
	if d := r.try("m1", "2001:db8:1:3::1"); d.Outcome != Waiting {
		t.Fatalf("another /64 was admitted: %+v", d)
	}
	// another machine of the same owner is not approved by it
	if d := r.try("m2", "2001:db8:1:2::1"); d.Outcome != Waiting {
		t.Fatalf("%+v", d)
	}
	if err := r.a.Remove("default", "m1", k); err != nil {
		t.Fatal(err)
	}
	if d := r.try("m1", "2001:db8:1:2::1"); d.Outcome != Waiting {
		t.Fatalf("a removed approval admitted: %+v", d)
	}
}

func TestAnAlwaysThatIsNotUsedForNinetyDaysEnds(t *testing.T) {
	r := newRig(t)
	k := r.try("m1", "203.0.113.7").Key
	_, _ = r.a.Answer("default", "m1", k, Always, "alice")
	r.tick(89 * 24 * time.Hour)
	d := r.try("m1", "203.0.113.7")
	if d.Outcome != Admitted {
		t.Fatalf("%+v", d)
	}
	r.a.End(d.Conn)
	r.tick(89 * 24 * time.Hour) // used on day 89: the ninety days run from the last use
	d = r.try("m1", "203.0.113.7")
	if d.Outcome != Admitted {
		t.Fatalf("%+v", d)
	}
	r.a.End(d.Conn)
	r.tick(90*24*time.Hour + time.Second)
	if d := r.try("m1", "203.0.113.7"); d.Outcome != Waiting {
		t.Fatalf("an approval unused for ninety days admitted: %+v", d)
	}
	if len(r.a.Approved("default", "m1")) != 0 {
		t.Fatal("the ended approval is still listed")
	}
}

func TestTheNinthApprovalReplacesTheOldestUnusedAndSaysWhich(t *testing.T) {
	r := newRig(t)
	var keys []Key
	for i := 1; i <= 8; i++ {
		k := r.try("m1", fmt.Sprintf("203.0.113.%d", i)).Key
		if _, err := r.a.Answer("default", "m1", k, Always, "alice"); err != nil {
			t.Fatal(err)
		}
		keys = append(keys, k)
		r.tick(time.Minute)
	}
	// use every one but the third, so the third is the oldest unused
	for i, k := range keys {
		if i == 2 {
			continue
		}
		d := r.try("m1", string(k))
		r.a.End(d.Conn)
		r.tick(time.Second)
	}
	k9 := r.try("m1", "203.0.113.99").Key
	res, err := r.a.Answer("default", "m1", k9, Always, "alice")
	if err != nil || res.Replaced != keys[2] {
		t.Fatalf("%+v %v", res, err)
	}
	ap := r.a.Approved("default", "m1")
	if len(ap) != 8 {
		t.Fatalf("%d approvals", len(ap))
	}
	for _, a := range ap {
		if a.Key == keys[2] {
			t.Fatal("the replaced approval is still there")
		}
	}
	last := r.events[len(r.events)-1]
	if last.Name != "machine.address_approved" || last.Replaced != string(keys[2]) {
		t.Fatalf("%+v", last)
	}
}

func TestRefuseHoldsForADayThenTheAddressMayAskAgain(t *testing.T) {
	r := newRig(t)
	k := r.try("m1", "203.0.113.7").Key
	if _, err := r.a.Answer("default", "m1", k, Refuse, "alice"); err != nil {
		t.Fatal(err)
	}
	r.tick(23 * time.Hour)
	if d := r.try("m1", "203.0.113.7"); d.Outcome != Refused || d.Reason != ReasonRefused {
		t.Fatalf("%+v", d)
	}
	if len(r.a.Waiting("default")) != 0 {
		t.Fatal("a refused address made an entry")
	}
	r.tick(time.Hour + time.Second)
	if d := r.try("m1", "203.0.113.7"); d.Outcome != Waiting {
		t.Fatalf("%+v", d)
	}
	if r.count("machine.address_refused") != 1 {
		t.Fatalf("%v", r.names())
	}
}

func TestNoAnswerForTenMinutesExpiresTheEntryWithoutTheDay(t *testing.T) {
	r := newRig(t)
	r.try("m1", "203.0.113.7")
	r.tick(10*time.Minute + time.Second)
	if len(r.a.Waiting("default")) != 0 || r.count("machine.address_expired") != 1 {
		t.Fatalf("%v %v", r.a.Waiting("default"), r.names())
	}
	if _, err := r.a.Answer("default", "m1", "203.0.113.7", Always, "alice"); err == nil {
		t.Fatal("an expired entry was answered")
	}
	if d := r.try("m1", "203.0.113.7"); d.Outcome != Waiting {
		t.Fatalf("an expiry held like a refusal: %+v", d)
	}
}

func TestThreeNewAddressesRefusedOrExpiredInADaySuspendTheMachine(t *testing.T) {
	r := newRig(t)
	k := r.try("m1", "203.0.113.1").Key
	_, _ = r.a.Answer("default", "m1", k, Refuse, "alice")
	r.try("m1", "203.0.113.2")
	r.tick(11 * time.Minute) // expired
	k3 := r.try("m1", "203.0.113.3").Key
	r.try("m1", "203.0.113.4") // waits beside the third; the suspension takes it away
	if r.a.Suspended("default", "m1") {
		t.Fatal("suspended after two")
	}
	_, _ = r.a.Answer("default", "m1", k3, Refuse, "alice")
	if !r.a.Suspended("default", "m1") || r.count("machine.suspended") != 1 {
		t.Fatalf("not suspended after three: %v", r.names())
	}
	if d := r.try("m1", "198.51.100.1"); d.Outcome != Refused || d.Reason != ReasonSuspended {
		t.Fatalf("%+v", d)
	}
	if len(r.a.Waiting("default")) != 0 {
		t.Fatal("a suspended machine keeps or makes an entry")
	}
	// even an approved address waits for the lift
	if err := r.a.Lift("default", "m1"); err != nil {
		t.Fatal(err)
	}
	if d := r.try("m1", "198.51.100.1"); d.Outcome != Waiting {
		t.Fatalf("%+v", d)
	}
	// the same address refused twice counts once; three outside one day do not suspend
	r2 := newRig(t)
	for i := 1; i <= 3; i++ {
		k := r2.try("m1", fmt.Sprintf("203.0.113.%d", i)).Key
		_, _ = r2.a.Answer("default", "m1", k, Refuse, "alice")
		r2.tick(13 * time.Hour)
	}
	if r2.a.Suspended("default", "m1") {
		t.Fatal("three refusals over more than a day suspended")
	}
}

func TestThisWasNotMeRevokesTheMachineAndEndsItsConnection(t *testing.T) {
	r := newRig(t)
	k := r.try("m1", "203.0.113.7").Key
	_, _ = r.a.Answer("default", "m1", k, Always, "alice")
	live := r.try("m1", "203.0.113.7")
	if live.Outcome != Admitted {
		t.Fatalf("%+v", live)
	}
	k2 := r.try("m1", "198.51.100.1") // a second connection while the first is live is refused, so this one never waits
	if k2.Reason != ReasonLive {
		t.Fatalf("%+v", k2)
	}
	r.a.End(live.Conn)
	w := r.try("m1", "198.51.100.1")
	r.try("m1", "192.0.2.77") // a second entry, which the revoke takes away too
	live = r.try("m1", "203.0.113.7")
	res, err := r.a.Answer("default", "m1", w.Key, Revoke, "alice")
	if err != nil || res.Closed != live.Conn {
		t.Fatalf("%+v %v", res, err)
	}
	for _, addr := range []string{"203.0.113.7", "192.0.2.5"} {
		if d := r.try("m1", addr); d.Outcome != Refused || d.Reason != ReasonRevoked {
			t.Fatalf("%s: %+v", addr, d)
		}
	}
	if len(r.a.Approved("default", "m1")) != 0 || len(r.a.Waiting("default")) != 0 {
		t.Fatal("a revoked machine keeps approvals or entries")
	}
}

func TestOneLiveConnectionPerMachineAndAnAddressThatChangesDuringARun(t *testing.T) {
	r := newRig(t)
	k := r.try("m1", "203.0.113.7").Key
	_, _ = r.a.Answer("default", "m1", k, Always, "alice")
	run := r.try("m1", "203.0.113.7")
	if run.Outcome != Admitted {
		t.Fatalf("%+v", run)
	}
	// the run's connection keeps its address; a connection from a new address (or the same one) does not cancel it
	for _, addr := range []string{"198.51.100.1", "203.0.113.7"} {
		if d := r.try("m1", addr); d.Outcome != Refused || d.Reason != ReasonLive {
			t.Fatalf("%s: %+v", addr, d)
		}
	}
	if run.Conn.Key != k {
		t.Fatal("the live connection's address changed")
	}
	// the owner may replace the live connection; nothing else does
	old, err := r.a.Replace("default", "m1")
	if err != nil || old != run.Conn {
		t.Fatalf("%v %v", old, err)
	}
	// the connection is lost and the machine comes back from a new address: no work until the owner answers
	if d := r.try("m1", "198.51.100.1"); d.Outcome != Waiting || d.Conn != nil {
		t.Fatalf("%+v", d)
	}
	// End of an old connection after a replace frees nothing that belongs to a newer one
	k2 := Key("198.51.100.1")
	_, _ = r.a.Answer("default", "m1", k2, Once, "alice")
	now := r.try("m1", "198.51.100.1")
	r.a.End(run.Conn)
	if d := r.try("m1", "203.0.113.7"); d.Reason != ReasonLive {
		t.Fatalf("an old End freed the new connection's slot: %+v", d)
	}
	r.a.End(now.Conn)
	r.a.End(nil)
}

func TestAnUnknownAddressIsRefusedAndLogged(t *testing.T) {
	r := newRig(t)
	d := r.a.Admit(Attempt{Owner: "default", MachineID: "m1", MachineName: "box", Proven: true, Paired: true})
	if d.Outcome != Refused || d.Reason != ReasonUnknown {
		t.Fatalf("%+v", d)
	}
	if r.count("machine.address_unknown") != 1 || len(r.a.Waiting("default")) != 0 {
		t.Fatalf("%v", r.names())
	}
}

func TestAnswersAreTheOwnersAndBounded(t *testing.T) {
	r := newRig(t)
	k := r.try("m1", "203.0.113.7").Key
	if _, err := r.a.Answer("other", "m1", k, Always, "mallory"); err == nil {
		t.Fatal("another owner answered")
	}
	if _, err := r.a.Answer("default", "m1", k, Answer("maybe"), "alice"); err == nil {
		t.Fatal("an unknown answer was taken")
	}
	if _, err := r.a.Answer("default", "m1", "198.51.100.1", Always, "alice"); err == nil {
		t.Fatal("an address that does not wait was approved")
	}
	if len(r.a.Waiting("default")) != 1 {
		t.Fatal("a refused answer changed the list")
	}
}

func TestAnAuditLineHoldsNoSecretAndNoFreeText(t *testing.T) {
	typ := reflect.TypeOf(Event{})
	for i := 0; i < typ.NumField(); i++ {
		n := strings.ToLower(typ.Field(i).Name)
		for _, bad := range []string{"key", "code", "nonce", "token", "secret", "sig", "text", "message"} {
			if strings.Contains(n, bad) {
				t.Errorf("an audit field named %q", typ.Field(i).Name)
			}
		}
	}
	r := newRig(t)
	k := r.a.Admit(Attempt{Owner: "default", MachineID: "m1", MachineName: "evil\nname=x", Addr: netip.MustParseAddr("203.0.113.7"), Proven: true, Paired: true}).Key
	if e := r.events[0]; e.MachineName != "" {
		t.Fatalf("a name outside the closed shape reached the audit: %q", e.MachineName)
	}
	_, _ = r.a.Answer("default", "m1", k, Once, "alice owner=x")
	if e := r.events[len(r.events)-1]; e.Name != "machine.address_approved" || e.By != "" {
		t.Fatalf("an answerer outside the closed shape reached the audit: %+v", e)
	}
	for _, e := range r.events {
		if !strings.HasPrefix(e.Name, "machine.") {
			t.Fatalf("%+v", e)
		}
	}
}

func TestApprovalsIsAnAdmitter(t *testing.T) {
	var _ Admitter = (*Approvals)(nil)
}
