package main

import (
	"net"
	"strings"
)

// FLAKY-5 (#3016). A test that starts the real daemon cannot ask it for a port: it picks one that is free, lets it go and gives it to the daemon, and between the two another
// program (a second test, a browser, the kernel's next ephemeral port) may take it; the daemon then refuses with its second-start sentence and the test fails for nothing. This file
// is the one place that picks the port and the one place that tries again, and only for that exact sentence naming that exact address.

// addrT is what these helpers need of a *testing.T (a stand-in is used to test them).
type addrT interface {
	Helper()
	Logf(format string, args ...any)
	Fatalf(format string, args ...any)
}

// addrTries is how many addresses a start is given at most.
const addrTries = 5

// pickAddr is what freeAddr does; a test of the retry puts a taken address in front of the free one.
var pickAddr = pickFreeAddr

// freeAddr is a loopback address nobody listened on when it was chosen.
func freeAddr(t addrT) string {
	t.Helper()
	return pickAddr(t)
}

func pickFreeAddr(t addrT) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("no free port: %v", err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	return addr
}

// addrTaken says out is the daemon's refusal of a second start (listener.go: secondStartRefusal) for exactly addr. Another refusal, another address, a bind error that is
// not the sentence: all false, so a start that failed for any other reason is never run again.
func addrTaken(out, addr string) bool {
	return strings.Contains(out, "refusing to start: ") && strings.Contains(out, " is already running on "+addr+" (or another program listens there)")
}

// onFreeAddr gives try a free address and runs it again with another when the daemon it started ended with the refusal for that address, at most addrTries times in all. try returns
// what the daemon printed and true when the daemon ended before it listened; it fails the test itself for anything that is not that. Any other end of the daemon fails here at once
// with its output. It returns the address the start succeeded on.
func onFreeAddr(t addrT, try func(addr string) (out string, ended bool)) string {
	t.Helper()
	var out string
	for i := 1; i <= addrTries; i++ {
		addr := freeAddr(t)
		var ended bool
		if out, ended = try(addr); !ended {
			return addr
		}
		if !addrTaken(out, addr) {
			t.Fatalf("the daemon ended before it listened:\n%s", out)
		}
		t.Logf("the address %s was taken before the daemon listened (try %d of %d)", addr, i, addrTries)
	}
	t.Fatalf("the address was taken before the daemon listened, %d times in a row; the last output:\n%s", addrTries, out)
	return ""
}
