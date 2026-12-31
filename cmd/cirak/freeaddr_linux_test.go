package main

import "testing"

// FLAKY-5 (#3016): a rig that is given another address says it to its daemons: its field and the one variable the daemon listens by, nothing else of its environment.
func TestARigTakesAnotherAddressIntoItsEnvironment(t *testing.T) {
	r := &serveRig{t: t, addr: "127.0.0.1:1", env: []string{"A=1", "CIRAK_LISTEN=127.0.0.1:1", "B=2"}}
	r.setAddr("127.0.0.1:9")
	if r.addr != "127.0.0.1:9" || len(r.env) != 3 || r.env[0] != "A=1" || r.env[1] != "CIRAK_LISTEN=127.0.0.1:9" || r.env[2] != "B=2" {
		t.Fatalf("%q %q", r.addr, r.env)
	}
}

// The serve rig's first daemon, with its first address taken: it is refused, started again on another address, and the rig is the one that answers there.
func TestTheRigsFirstDaemonStartsAgainWhenItsPortWasTaken(t *testing.T) {
	r := newServeRig(t)
	asked := takenFirst(t)
	r.startFirst()
	if *asked != 2 || !r.tcpAnswers() || len(r.answering()) != len(r.socks) {
		t.Fatalf("%d addresses asked for; answering %v on %s", *asked, r.answering(), r.addr)
	}
}
