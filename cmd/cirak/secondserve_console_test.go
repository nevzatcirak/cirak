package main

import (
	"bytes"
	"errors"
	"net"
	"os"
	"strings"
	"syscall"
	"testing"
)

// FIX-SECOND-SERVE (incident #2315): `cirak console serve` beside a running console gate refuses at its bind, the first thing it opens (the gate dials the Bridge's
// sockets and binds none), and says so in plain words; it never serves.
func TestASecondConsoleGateRefusesInPlainWords(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	r := newConsoleRig(t, goodConsoleEnv())
	r.fake.busy = busy
	r.deps.ctx = boundedCtx(t)
	if code := runConsole([]string{"serve"}, r.deps); code != 1 {
		t.Fatalf("exit %d, want 1; stderr %q", code, r.errb.String())
	}
	e := r.errb.String()
	if !strings.Contains(e, "the console gate is already running on 10.0.0.2:9443") || !strings.Contains(e, "nothing was changed") {
		t.Fatalf("the refusal does not name the running gate: %q", e)
	}
	select {
	case <-r.fake.served:
		t.Fatal("the second gate served")
	default:
	}
}

// Only a taken address gets the sentence; any other bind error is said as it is. A bare cirak with no terminal at all, or any argument, is not the help.
func TestTheSecondStartSentenceAndTheBareTerminalRule(t *testing.T) {
	other := errors.New("listen tcp: lookup nowhere: no such host")
	if got := secondStartRefusal("the Bridge", "x:1", other); got != other {
		t.Fatalf("another error was rewritten: %v", got)
	}
	inUse := &net.OpError{Op: "listen", Net: "tcp", Err: os.NewSyscallError("bind", syscall.EADDRINUSE)}
	if got := secondStartRefusal("the Bridge", "127.0.0.1:8080", inUse).Error(); !strings.Contains(got, "the Bridge is already running on 127.0.0.1:8080") || !strings.Contains(got, "nothing was changed") {
		t.Fatalf("a taken address: %q", got)
	}
	var b bytes.Buffer
	for _, c := range []struct {
		args          []string
		stdin, stdout bool
		want          bool
	}{
		{nil, true, true, true}, {nil, true, false, true}, {nil, false, true, true}, {nil, false, false, false},
		{[]string{"serve"}, true, true, false}, {[]string{"--config", "/x"}, true, true, false},
	} {
		b.Reset()
		if got := bareOnTerminal(c.args, c.stdin, c.stdout, &b); got != c.want || got != (b.Len() > 0) {
			t.Errorf("%v stdin=%v stdout=%v: %v (printed %d bytes)", c.args, c.stdin, c.stdout, got, b.Len())
		}
		if c.want && !strings.Contains(b.String(), "A bare cirak on a terminal starts nothing. To run the Bridge in the foreground: cirak serve. As a service: cirak start (and cirak status).") {
			t.Errorf("the note is not said (review #2325 P3-3): %q", b.String())
		}
	}
}
