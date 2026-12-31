package main

import (
	"fmt"
	"net"
	"strings"
	"testing"
)

// recorder stands in for *testing.T where a helper's failure is the thing under test.
type recorder struct {
	failed string
	logs   int
}

func (r *recorder) Helper()                   {}
func (r *recorder) Logf(string, ...any)       { r.logs++ }
func (r *recorder) Fatalf(f string, a ...any) { r.failed = fmt.Sprintf(f, a...); panic(r) }
func fatalOf(t *testing.T, f func(tb addrT)) (rec *recorder) {
	t.Helper()
	rec = &recorder{}
	defer func() {
		if p := recover(); p != nil && p != rec {
			panic(p)
		}
	}()
	f(rec)
	return rec
}

// the refusal as the daemon prints it (cmd/cirak/listener.go), for an address
func refusal(addr string) string {
	return "cirak: refusing to start: the Bridge is already running on " + addr + " (or another program listens there): see `cirak status`, stop it first with `cirak stop`; nothing was changed\n"
}

// FLAKY-5 (#3016): a port that was free when it was chosen and taken before the daemon listened is tried again with another one, only for exactly that refusal, at most five times.
func TestAPortTakenBeforeTheDaemonListenedIsTriedAgainWithAnotherPort(t *testing.T) {
	var seen []string
	rec := fatalOf(t, func(tb addrT) {
		onFreeAddr(tb, func(addr string) (string, bool) {
			seen = append(seen, addr)
			if len(seen) < 3 {
				return refusal(addr), true // taken twice
			}
			return "", false
		})
	})
	if rec.failed != "" || len(seen) != 3 {
		t.Fatalf("failed %q after %d tries", rec.failed, len(seen))
	}
}

func TestAPortTakenFiveTimesFailsAndSaysSoWithTheLastOutput(t *testing.T) {
	n := 0
	rec := fatalOf(t, func(tb addrT) {
		onFreeAddr(tb, func(addr string) (string, bool) { n++; return refusal(addr), true })
	})
	if n != 5 || !strings.Contains(rec.failed, "5") || !strings.Contains(rec.failed, "already running on") {
		t.Fatalf("%d tries; failure %q", n, rec.failed)
	}
}

// any other end of the daemon is not tried again: a test must never pass because it was started twice.
func TestAnotherRefusalOrAnotherAddressIsNeverTriedAgain(t *testing.T) {
	for name, out := range map[string]func(addr string) string{
		"a bad configuration":           func(string) string { return "cirak: CIRAK_TOKEN must be at least 32 characters\n" },
		"the sentence, another address": func(string) string { return refusal("127.0.0.1:1") },
		"the address, another sentence": func(a string) string { return "listen tcp " + a + ": bind: address already in use\n" },
		"the sentence without its tail": func(a string) string { return "refusing to start: the Bridge is already running on " + a + "\n" },
		"the words of another program": func(a string) string {
			return "the Bridge is already running on " + a + " (or another program listens there)\n"
		},
		"an empty output": func(string) string { return "" },
	} {
		n := 0
		rec := fatalOf(t, func(tb addrT) {
			onFreeAddr(tb, func(addr string) (string, bool) { n++; return out(addr), true })
		})
		if n != 1 || rec.failed == "" {
			t.Errorf("%s: %d tries, failure %q", name, n, rec.failed)
		}
	}
}

// the daemon of this tree says the refusal in the words the helper looks for: a change of the sentence in listener.go shows here, not as a flaky test.
func TestTheRealDaemonRefusesATakenAddressInTheWordsTheHelperKnows(t *testing.T) {
	bin := builtBinary(t)
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	addr := busy.Addr().String()
	out, code := run(t, bin, []string{"CIRAK_TOKEN=" + strings.Repeat("n", 40), "CIRAK_ALLOWED_ROOTS=" + t.TempDir(), "CIRAK_ALLOWED_SESSIONS=ses_h5", "CIRAK_READ_ONLY=1", "CIRAK_LISTEN=" + addr, "OPENCODE_URL=http://127.0.0.1:1"})
	if code == 0 || !addrTaken(out, addr) {
		t.Fatalf("exit %d, addrTaken %v:\n%s", code, addrTaken(out, addr), out)
	}
	if addrTaken(out, "127.0.0.1:1") {
		t.Fatal("the refusal of one address is taken for another's")
	}
}

// freeAddr gives an address on the loopback that nobody listened on when it was chosen.
func TestFreeAddrIsOnTheLoopback(t *testing.T) {
	if a := freeAddr(t); !strings.HasPrefix(a, "127.0.0.1:") {
		t.Fatalf("%q", a)
	}
}

// takenFirst makes the first address freeAddr gives one that somebody listens on, as when another program takes the port between its choice and the daemon's start; the next ones are free.
// It returns how many addresses were asked for. No test of this package runs in parallel, so the swap is safe.
func takenFirst(t *testing.T) *int {
	t.Helper()
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = busy.Close() })
	asked := 0
	old := pickAddr
	pickAddr = func(tb addrT) string {
		asked++
		if asked == 1 {
			return busy.Addr().String()
		}
		return old(tb)
	}
	t.Cleanup(func() { pickAddr = old })
	return &asked
}

// The real daemon, the real boot helper: the first address is taken, the daemon refuses it, the helper starts it again on another one and the boot is the clean one.
func TestBootOnceStartsAgainWhenItsPortWasTaken(t *testing.T) {
	bin := builtBinary(t)
	asked := takenFirst(t)
	log := bootOnce(t, bin, []string{"CIRAK_TOKEN=" + strings.Repeat("n", 40), "CIRAK_ALLOWED_ROOTS=" + t.TempDir(), "CIRAK_ALLOWED_SESSIONS=ses_h5", "CIRAK_READ_ONLY=1"})
	if *asked != 2 || !strings.Contains(log, "Bridge listening on") || strings.Contains(log, "refusing to start") {
		t.Fatalf("%d addresses asked for; log:\n%s", *asked, log)
	}
}

// The same for the root-admission tests' helper: it hands back the address the daemon really listens on, and a stop that ends that daemon.
func TestStartBridgeStartsAgainWhenItsPortWasTaken(t *testing.T) {
	bin := builtBinary(t)
	asked := takenFirst(t)
	addr, stop := startBridge(t, bin, []string{"CIRAK_TOKEN=" + strings.Repeat("n", 40), "CIRAK_ALLOWED_ROOTS=" + t.TempDir(), "CIRAK_ALLOWED_SESSIONS=ses_h5", "CIRAK_READ_ONLY=1", "OPENCODE_URL=http://127.0.0.1:1"})
	defer stop()
	if *asked != 2 {
		t.Fatalf("%d addresses asked for", *asked)
	}
	if c, err := net.Dial("tcp", addr); err != nil {
		t.Fatalf("nothing listens on the address it returned (%s): %v", addr, err)
	} else {
		c.Close()
	}
}
