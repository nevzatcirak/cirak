package machine

import (
	"fmt"
	"net"
	"testing"
	"time"
)

// PAIR-ANSWER-LOST (task #2742): a connection over the limit of its address is closed "without a byte read". It was closed by a goroutine (`go c.Close()`) while the server already read
// its request: the request could be served (a join taken, a code spent) and its answer cut by the close, so a machine used up its code and never heard of it. A connection over the limit
// must now be one whose request is never served at all.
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
