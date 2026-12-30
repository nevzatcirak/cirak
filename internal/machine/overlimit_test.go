package machine

import (
	"errors"
	"fmt"
	"net"
	"testing"
	"time"
)

// PAIR-ANSWER-LOST (task #2742): a connection over the limit of its address is closed "without a byte read". It was closed by a goroutine (`go c.Close()`) while the server already read
// its request: the request could be served (a join taken, a code spent) and its answer cut by the close, so a machine used up its code and never heard of it. A connection over the limit
// must now be one whose request is never served at all.
// holdLimit opens MaxConnsPerAddress connections and waits (on the hub's count, not a sleep) until the hub has counted them all.
func holdLimit(t *testing.T, r *pairRig) []net.Conn {
	t.Helper()
	var held []net.Conn
	for i := 0; i < MaxConnsPerAddress; i++ {
		c, err := net.Dial("tcp", r.addr)
		if err != nil {
			t.Fatal(err)
		}
		held = append(held, c)
	}
	t.Cleanup(func() {
		for _, c := range held {
			c.Close()
		}
	})
	waitFor(t, func() bool {
		r.h.mu.Lock()
		defer r.h.mu.Unlock()
		return r.h.preCount["127.0.0.1"] >= MaxConnsPerAddress
	}, "the hub did not count the held connections")
	return held
}

func waitFor(t *testing.T, ok func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatal(msg)
		}
		time.Sleep(time.Millisecond)
	}
}

// FIX-2811 P2-1 (E's #2818): a refused connection's entry in h.over is deleted when the connection is closed; without it an attacker could feed the map for the life of the Hub.
func TestTheRecordOfARefusedConnectionIsDroppedWhenItCloses(t *testing.T) {
	r := newPairRig(t)
	holdLimit(t, r)
	var refused []net.Conn
	for i := 0; i < 100; i++ {
		c, err := net.Dial("tcp", r.addr)
		if err != nil {
			t.Fatal(err)
		}
		refused = append(refused, c)
	}
	for i, c := range refused { // each one is closed by the hub: it was refused
		_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
		var ne net.Error
		if n, err := c.Read(make([]byte, 1)); n != 0 || err == nil || (errors.As(err, &ne) && ne.Timeout()) {
			t.Fatalf("connection %d was not refused and closed: %d %v", i, n, err)
		}
		c.Close()
	}
	waitFor(t, func() bool { r.h.mu.Lock(); defer r.h.mu.Unlock(); return len(r.h.over) == 0 }, "the refused connections stay in h.over after they closed")
	r.h.mu.Lock()
	held := r.h.preCount["127.0.0.1"]
	r.h.mu.Unlock()
	if held != MaxConnsPerAddress {
		t.Errorf("the held connections are %d, not %d: the refused ones were counted", held, MaxConnsPerAddress)
	}
}

// FIX-2811 P3-1 (E's #2818): a refused connection that sends nothing is closed by the hub at once, well before the pre-auth timeout.
func TestARefusedConnectionThatSendsNothingIsClosedAtOnce(t *testing.T) {
	r := newPairRig(t)
	holdLimit(t, r)
	c, err := net.Dial("tcp", r.addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	start := time.Now()
	_ = c.SetReadDeadline(start.Add(3 * time.Second))
	n, err := c.Read(make([]byte, 1))
	var ne net.Error
	if n != 0 || err == nil || (errors.As(err, &ne) && ne.Timeout()) {
		t.Fatalf("the refused connection was not closed within 3 s (pre-auth is %v): %d %v", r.h.preAuth, n, err)
	}
	if d := time.Since(start); d >= r.h.preAuth/2 {
		t.Errorf("closed after %v, not at once", d)
	}
}

func TestAConnectionOverTheLimitIsNeverServed(t *testing.T) {
	r := newPairRig(t)
	var held []net.Conn
	for i := 0; i < MaxConnsPerAddress; i++ {
		c, err := net.Dial("tcp", r.addr)
		if err != nil {
			t.Fatal(err)
		}
		held = append(held, c)
	}
	defer func() {
		for _, c := range held {
			c.Close()
		}
	}()
	// the hub has counted all eight when the server has made their state (the server sets StateNew in its accept loop, in order)
	deadline := time.Now().Add(5 * time.Second)
	for {
		r.h.mu.Lock()
		n := r.h.preCount["127.0.0.1"]
		r.h.mu.Unlock()
		if n >= MaxConnsPerAddress {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d connections counted", n)
		}
		time.Sleep(time.Millisecond)
	}
	body := `{"nonce":"` + randHex(16) + `"}`
	req := fmt.Sprintf("POST /v1/pair/hello HTTP/1.1\r\nHost: %s\r\nContent-Type: application/json\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", joinName, len(body), body)
	for i := 0; i < 300; i++ {
		c, err := net.Dial("tcp", r.addr)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = c.Write([]byte(req)) // the whole request goes at once, as a client's does
		buf := make([]byte, 1)
		_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
		if n, _ := c.Read(buf); n != 0 {
			t.Fatalf("attempt %d: a connection over the limit was answered", i)
		}
		c.Close()
		r.p.mu.Lock()
		made := len(r.p.nonces)
		r.p.mu.Unlock()
		if made != 0 {
			t.Fatalf("attempt %d: a request of a connection over the limit was served (%d nonces made)", i, made)
		}
	}
}
