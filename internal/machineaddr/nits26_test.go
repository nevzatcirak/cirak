package machineaddr

import (
	"net/netip"
	"strings"
	"testing"
	"time"
)

// NITS-26 (reviews #2256 P3-1 and #2257 P3-8, P3-3, P3-6).

// The ninth "always" must not replace the approval the live connection uses: its lastUsed is its admission time, which can be old. (Not reachable through the public
// methods today, because a live connection blocks new entries; the state is built directly so that the rule is pinned for the slice that wires it.)
func TestTheNinthAlwaysNeverReplacesTheApprovalOfTheLiveConnection(t *testing.T) {
	r := newRig(t)
	var keys []Key
	for i := 1; i <= 8; i++ {
		d := r.try("m1", "203.0.113."+string(rune('0'+i)))
		if _, err := r.a.Answer("default", "m1", d.Key, Always, "alice"); err != nil {
			t.Fatal(err)
		}
		keys = append(keys, d.Key)
		r.tick(time.Minute)
	}
	k9 := r.try("m1", "203.0.113.99").Key // waits, before the live connection exists
	m := r.a.machines[mkey{"default", "m1"}]
	m.live = &Conn{Owner: "default", MachineID: "m1", Key: keys[0], Answer: Always} // the oldest approval is the one in use
	res, err := r.a.Answer("default", "m1", k9, Always, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if res.Replaced == keys[0] {
		t.Fatalf("the approval of the live connection was replaced: %q", res.Replaced)
	}
	if res.Replaced != keys[1] {
		t.Fatalf("the oldest unused one is %q, got %q", keys[1], res.Replaced)
	}
}

// The ids of an Attempt go into audit lines: an id that is not of the shape of a name is the same as an unpaired one, and no line carries it.
func TestAnAttemptWithAnIdOfNoShapeIsUnpairedAndNeverReachesAnEvent(t *testing.T) {
	r := newRig(t)
	for _, at := range []Attempt{
		{Owner: "default", MachineID: "m1\ninjected", MachineName: "box", Addr: netip.MustParseAddr("203.0.113.7"), Proven: true, Paired: true},
		{Owner: "de fault\n", MachineID: "m1", MachineName: "box", Addr: netip.MustParseAddr("203.0.113.7"), Proven: true, Paired: true},
		{Owner: "default", MachineID: strings.Repeat("a", 65), MachineName: "box", Addr: netip.MustParseAddr("203.0.113.7"), Proven: true, Paired: true},
	} {
		d := r.a.Admit(at)
		if d.Outcome != Refused || d.Reason != ReasonUnpaired {
			t.Fatalf("%q: %+v", at.MachineID, d)
		}
	}
	for _, e := range r.events {
		if strings.ContainsAny(e.MachineID+e.Owner, "\n ") || strings.Contains(e.MachineID, "injected") {
			t.Fatalf("an event carries an id of no shape: %+v", e)
		}
	}
	if len(r.a.machines) != 0 {
		t.Fatalf("a machine was made for an id of no shape: %d", len(r.a.machines))
	}
	if d := r.try("m1", "203.0.113.7"); d.Outcome != Waiting { // a real id still works
		t.Fatalf("%+v", d)
	}
}

// A client's source is never in ::/96 (IPv4-compatible, and ::1 and ::2) nor in 64:ff9b::/96 (a NAT64 prefix is a destination range): those have no key, instead of sharing one.
func TestNoClientAddressSharesAKeyInTheIPv4CompatibleOrTheNAT64Range(t *testing.T) {
	for _, bad := range []string{"::1", "::2", "::1.2.3.4", "::ffff:0:0", "64:ff9b::1.2.3.4", "64:ff9b::c000:201"} {
		if _, err := Normalize(netip.MustParseAddr(bad)); err == nil {
			t.Errorf("%s was normalised", bad)
		}
	}
	// what is next to them is an ordinary address: ::ffff:a.b.c.d is IPv4, and 64:ff9b:1::/48 (local-use NAT64) and 2001:db8:: keep their /64
	for in, want := range map[string]Key{"::ffff:203.0.113.7": "203.0.113.7", "64:ff9b:1::1": "64:ff9b:1::/64", "2001:db8:1:2::1": "2001:db8:1:2::/64"} {
		if got, err := Normalize(netip.MustParseAddr(in)); err != nil || got != want {
			t.Errorf("%s: %q %v, want %q", in, got, err, want)
		}
	}
}
