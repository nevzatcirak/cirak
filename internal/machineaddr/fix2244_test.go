package machineaddr

import (
	"bufio"
	"bytes"
	"errors"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"
)

// FIX-2244 (review #2250).

// P2-1: one key holder's flood must not bury another machine's lines (section 14.4): every repeated line is limited per machine, with the count it stands for.
func TestAFloodOfRefusedOrUnknownAttemptsIsRateLimitedPerMachine(t *testing.T) {
	r := newRig(t)
	r.try("m1", "203.0.113.1")
	r.try("m1", "203.0.113.2") // m1's two entries: the list of m1 is full
	for i := 0; i < 1000; i++ {
		r.try("m1", "198.51.100.7")
		r.a.Admit(Attempt{Owner: "default", MachineID: "m1", MachineName: "box-m1", Proven: true, Paired: true}) // no address
	}
	if n := r.count("machine.address_refused"); n != 1 {
		t.Fatalf("%d refused lines for one flood", n)
	}
	if n := r.count("machine.address_unknown"); n != 1 {
		t.Fatalf("%d unknown lines for one flood", n)
	}
	// another machine's line in the same minute is written
	r.try("m2", "192.0.2.1")
	r.try("m2", "192.0.2.2")
	r.try("m2", "192.0.2.3")
	if n := r.count("machine.address_refused"); n != 2 {
		t.Fatalf("another machine's refusal was hidden: %d", n)
	}
	// the next minute's line carries the count of what it stands for; a flood that varies the address is still one machine
	r.tick(time.Minute)
	r.try("m1", "198.51.100.8")
	var last Event
	for _, e := range r.events {
		if e.Name == "machine.address_refused" && e.MachineID == "m1" {
			last = e
		}
	}
	if last.Suppressed != 999 || last.Address != "198.51.100.8" {
		t.Fatalf("%+v", last)
	}
	r.tick(time.Minute)
	r.a.Admit(Attempt{Owner: "default", MachineID: "m1", Proven: true, Paired: true})
	for i := len(r.events) - 1; i >= 0; i-- {
		if e := r.events[i]; e.Name == "machine.address_unknown" {
			if e.Suppressed != 999 {
				t.Fatalf("%+v", e)
			}
			break
		}
	}
}

// P3-1: a typed nil is not a peer.
func TestATypedNilPeerIsNotTrustedAndDoesNotPanic(t *testing.T) {
	tr := trust(t)
	var tp *net.TCPAddr
	var up *net.UnixAddr
	if tr.Trusted(tp) || tr.Trusted(up) {
		t.Fatal("a nil address was trusted")
	}
	br := bufio.NewReader(bytes.NewReader([]byte(hello)))
	if _, err := ReadProxy(br, tp, tr); !errors.Is(err, ErrNoAddress) {
		t.Fatal(err)
	}
}

// P3-3: an approval that is in use is used: a connection live for longer than ninety days keeps it, and its end is its last use.
func TestALiveConnectionKeepsItsApprovalAlive(t *testing.T) {
	r := newRig(t)
	k := r.try("m1", "203.0.113.7").Key
	_, _ = r.a.Answer("default", "m1", k, Always, "alice")
	live := r.try("m1", "203.0.113.7")
	r.tick(100 * 24 * time.Hour)
	if ap := r.a.Approved("default", "m1"); len(ap) != 1 {
		t.Fatal("the approval of a live connection ended")
	}
	r.a.End(live.Conn)
	ap := r.a.Approved("default", "m1")
	if len(ap) != 1 || !ap[0].LastUsed.Equal(r.now) {
		t.Fatalf("%+v", ap)
	}
	if d := r.try("m1", "203.0.113.7"); d.Outcome != Admitted {
		t.Fatalf("%+v", d)
	}
}

// P3-5: a header from the trusted proxy that names an address no client has, or the proxy itself, is refused.
func TestAHeaderThatNamesNoClientAddressIsRefused(t *testing.T) {
	tr := trust(t)
	for _, src := range []string{"127.0.0.1", "10.9.0.2", "255.255.255.255", "0.1.2.3", "240.0.0.1"} {
		in := "PROXY TCP4 " + src + " 10.9.0.1 5555 443\r\n"
		if _, err, _ := read(t, []byte(in), tcp(traefik+":4000"), tr); !errors.Is(err, ErrNoAddress) {
			t.Errorf("v1 %s: %v", src, err)
		}
		if _, err, _ := read(t, v2tcp4(src, "10.9.0.1", 5555, 443, nil), tcp(traefik+":4000"), tr); !errors.Is(err, ErrNoAddress) {
			t.Errorf("v2 %s: %v", src, err)
		}
	}
	for _, src := range []string{"::1", "fd00::9", "::ffff:10.9.0.2"} {
		in := "PROXY TCP6 " + src + " 2001:db8::1 5555 443\r\n"
		if _, err, _ := read(t, []byte(in), tcp("[fd00::9]:4000"), tr); !errors.Is(err, ErrNoAddress) {
			t.Errorf("v1 %s: %v", src, err)
		}
	}
	// a peer's own address, not trusted, is its own: a loopback peer compares directly (loopback mode)
	if src, err, _ := read(t, []byte(hello), tcp("127.0.0.1:5000"), tr); err != nil || src.Addr() != netip.MustParseAddr("127.0.0.1") {
		t.Fatalf("%v %v", src, err)
	}
}

// P3-6 (M3): an attempt inside the back-off renews nothing, so one every 29 seconds still renews the entry every second attempt.
func TestAnAttemptEvery29SecondsIsRenewedEveryOtherTime(t *testing.T) {
	r := newRig(t)
	r.try("m1", "203.0.113.7")
	for i := 0; i < 4; i++ { // 29, 58 (a renewal), 87, 116 (a renewal, and a minute after the line)
		r.tick(29 * time.Second)
		r.try("m1", "203.0.113.7")
	}
	if n := r.count("machine.address_waiting"); n != 2 {
		t.Fatalf("%d waiting lines: an early attempt renewed the back-off", n)
	}
}

// P3-6 (M5): a version 1 line of 107 characters is read, one of 108 is too long.
func TestVersion1At107And108Characters(t *testing.T) {
	tr := trust(t)
	mk := func(n int) string { return "PROXY TCP4 " + strings.Repeat("9", n-len("PROXY TCP4 ")-2) + "\r\n" }
	if l := mk(107); len(l) != 107 {
		t.Fatal(len(l))
	}
	if _, err, _ := read(t, []byte(mk(107)), tcp(traefik+":4000"), tr); !errors.Is(err, ErrMalformed) {
		t.Fatalf("107: %v", err)
	}
	if _, err, _ := read(t, []byte(mk(108)), tcp(traefik+":4000"), tr); !errors.Is(err, ErrTooLong) {
		t.Fatalf("108: %v", err)
	}
}

// P3-7: the audit callback runs after the lock is released: it may ask the state, and a slow one blocks nobody else's decision.
func TestTheAuditCallbackRunsOutsideTheLock(t *testing.T) {
	now := time.Date(2027, 1, 4, 10, 0, 0, 0, time.UTC)
	var a *Approvals
	asked := 0
	a = New(ProposedPolicy(), func() time.Time { return now }, func(e Event) {
		_ = a.Suspended(e.Owner, e.MachineID)
		asked++
	})
	done := make(chan struct{})
	go func() {
		a.Admit(Attempt{Owner: "default", MachineID: "m1", Addr: netip.MustParseAddr("203.0.113.7"), Proven: true, Paired: true})
		a.Admit(Attempt{Owner: "default", MachineID: "m1"})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the audit callback deadlocked on the state")
	}
	if asked != 2 {
		t.Fatalf("%d lines", asked)
	}
}

// DQ-3 of #2241 (review #2250): "this was not me" has its own line, not the refusal's.
func TestThisWasNotMeHasItsOwnAuditLine(t *testing.T) {
	r := newRig(t)
	k := r.try("m1", "203.0.113.7").Key
	_, _ = r.a.Answer("default", "m1", k, Revoke, "alice")
	last := r.events[len(r.events)-1]
	if last.Name != "machine.revoked" || last.By != "alice" || last.Address != k || r.count("machine.address_refused") != 0 {
		t.Fatalf("%+v", r.events)
	}
}

// A revoke does not reset the rate limit of a machine's lines: the flood goes on as one line a minute.
func TestARevokeKeepsTheRateLimitOfTheMachinesLines(t *testing.T) {
	r := newRig(t)
	k := r.try("m1", "203.0.113.7").Key
	r.a.Admit(Attempt{Owner: "default", MachineID: "m1", Proven: true, Paired: true})
	_, _ = r.a.Answer("default", "m1", k, Revoke, "alice")
	r.a.Admit(Attempt{Owner: "default", MachineID: "m1", Proven: true, Paired: true})
	if n := r.count("machine.address_unknown"); n != 1 {
		t.Fatalf("%d unknown lines in one minute", n)
	}
}
