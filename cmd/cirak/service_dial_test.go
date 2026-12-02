package main

import (
	"net"
	"testing"
	"time"
)

// R3-LIVE (#809 P2): `status` right after `start` must not say `listening: no` for a listener that binds a moment later.
func TestDialRetryWaitsForAListenerThatBindsLate(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close() // nothing listens now; the same port is bound again after a delay
	done := make(chan net.Listener, 1)
	go func() {
		time.Sleep(400 * time.Millisecond)
		l2, err := net.Listen("tcp", addr)
		if err != nil {
			done <- nil
			return
		}
		done <- l2
	}()
	err = dialRetry(addr, 3*time.Second, 50*time.Millisecond)
	if l2 := <-done; l2 != nil {
		defer l2.Close()
	} else {
		t.Skip("the port could not be re-bound")
	}
	if err != nil {
		t.Fatalf("a listener that bound after 400 ms was reported down: %v", err)
	}
}

func TestDialRetryGivesUpAfterTheWindowAndStaysQuickWhenListening(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	start := time.Now()
	if err := dialRetry(addr, 3*time.Second, 50*time.Millisecond); err != nil || time.Since(start) > time.Second {
		t.Fatalf("a listening address: %v after %v", err, time.Since(start))
	}
	ln.Close()
	start = time.Now()
	if err := dialRetry(addr, 300*time.Millisecond, 50*time.Millisecond); err == nil {
		t.Fatal("nothing listens: the dial must fail")
	}
	if d := time.Since(start); d < 250*time.Millisecond || d > 2*time.Second {
		t.Fatalf("the window was not honoured: %v", d)
	}
}
