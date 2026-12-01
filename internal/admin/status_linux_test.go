//go:build linux

package admin

import (
	"context"
	"os"
	"testing"
	"time"
)

// S3 restart guard: a read-only status operation that returns the in-flight
// execution count and never reaches the release path.

type stubStatus struct{ n int }

func (s stubStatus) InFlight() int { return s.n }

func TestAdminStatusReturnsInFlightWithoutRelease(t *testing.T) {
	stub := &stubReleaser{}
	h := start(t, os.Geteuid(), stub)
	h.srv.Status = stubStatus{n: 2}
	r := call(t, h, Request{Op: OpStatus})
	if r.Outcome != "ok" || r.Status == nil || r.Status.InFlight != 2 {
		t.Fatalf("status response: %+v", r)
	}
	if stub.count() != 0 {
		t.Fatalf("status reached ReleaseGuard: %v", stub.calls)
	}
	n, err := CallStatus(context.Background(), h.socket)
	if err != nil || n != 2 {
		t.Fatalf("CallStatus = %d, %v", n, err)
	}
}

func TestAdminStatusRefusesWhenNoReporterIsWired(t *testing.T) {
	h := start(t, os.Geteuid(), &stubReleaser{})
	h.srv.Status = nil
	r := call(t, h, Request{Op: OpStatus})
	if r.Outcome != "refused" || r.Error == nil {
		t.Fatalf("status without a reporter: %+v", r)
	}
}

func TestAdminStatusRespectsThePeerUID(t *testing.T) {
	h := start(t, os.Geteuid()+1, &stubReleaser{})
	h.srv.Status = stubStatus{n: 1}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := CallStatus(ctx, h.socket); err == nil {
		t.Fatal("a foreign peer read the in-flight status")
	}
}
