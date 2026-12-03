package main

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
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

// R3-LIVE (#809 R3-1): `restart` after an upgrade, when the running process predates the admin socket, says so plainly.
func TestS3RestartExplainsAProcessThatPredatesTheAdminSocket(t *testing.T) {
	h := newServiceHarness(t)
	markedUserUnit(t, h)
	h.cfg.AdminSocket = filepath.Join(h.base, "admin.sock") // configured, and no such socket: the process never opened it
	h.runner.output["systemctl --user is-active cirak.service"] = "active\n"
	h.probeErr = errors.New("dial unix: connect: no such file or directory")
	if code := runService("restart", nil, h.deps()); code == 0 {
		t.Fatalf("restart passed the guard:\n%s%s", h.out.String(), h.errb.String())
	}
	out := h.errb.String() + h.out.String()
	for _, want := range []string{"predates the admin socket", "no in-flight check is possible", "--force"} {
		if !strings.Contains(out, want) {
			t.Errorf("the message lacks %q: %s", want, out)
		}
	}
	// with the socket present but unreachable the generic message stays (the process is not older than the socket)
	h2 := newServiceHarness(t)
	markedUserUnit(t, h2)
	sock := filepath.Join(h2.base, "admin2.sock")
	if err := os.WriteFile(sock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	h2.cfg.AdminSocket = sock
	h2.runner.output["systemctl --user is-active cirak.service"] = "active\n"
	h2.probeErr = errors.New("connection refused")
	if code := runService("restart", nil, h2.deps()); code == 0 {
		t.Fatal("restart passed the guard")
	}
	if strings.Contains(h2.errb.String()+h2.out.String(), "predates") {
		t.Fatalf("a present socket was blamed on an older process: %s%s", h2.errb.String(), h2.out.String())
	}
	// --force still overrides
	h3 := newServiceHarness(t)
	markedUserUnit(t, h3)
	h3.cfg.AdminSocket = filepath.Join(h3.base, "admin.sock")
	h3.runner.output["systemctl --user is-active cirak.service"] = "active\n"
	h3.probeErr = errors.New("dial unix: no such file")
	if code := runService("restart", []string{"--force"}, h3.deps()); code != 0 {
		t.Fatalf("restart --force exit %d: %s%s", code, h3.out.String(), h3.errb.String())
	}
}
