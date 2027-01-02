//go:build linux

package admin

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/execution"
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

// R4-INFLIGHT (#835): a reporter that also lists the executions whose child is gone adds the bounded list to the answer; one that
// does not, answers the count only (an older or OpenCode-only reporter).
type stubStatusUnresolved struct {
	stubStatus
	list []execution.UnresolvedRun
}

func (s stubStatusUnresolved) UnresolvedExited() []execution.UnresolvedRun { return s.list }

func TestAdminStatusCarriesTheUnresolvedExitedList(t *testing.T) {
	h := start(t, os.Geteuid(), &stubReleaser{})
	want := execution.UnresolvedRun{SessionID: "claudecode:ee47ece4-ff62-423e-9b27-67c9401e5c60", ExecutionID: "112bc40e64d7f9b9f28cd647847fb2e2"}
	h.srv.Status = stubStatusUnresolved{stubStatus{n: 1}, []execution.UnresolvedRun{want}}
	st, err := CallStatusDetail(context.Background(), h.socket)
	if err != nil || st.InFlight != 1 || len(st.Unresolved) != 1 || st.Unresolved[0] != want {
		t.Fatalf("CallStatusDetail = %+v, %v", st, err)
	}
	h.srv.Status = stubStatus{n: 1}
	st, err = CallStatusDetail(context.Background(), h.socket)
	if err != nil || st.InFlight != 1 || len(st.Unresolved) != 0 {
		t.Fatalf("a count-only reporter: %+v, %v", st, err)
	}
}

type stubStatusRuns struct {
	stubStatus
	runs []execution.InFlightRun
}

func (s stubStatusRuns) InFlightRuns() []execution.InFlightRun { return s.runs }

func TestAdminStatusCarriesTheInFlightRunList(t *testing.T) {
	h := start(t, os.Geteuid(), &stubReleaser{})
	want := execution.InFlightRun{SessionID: "opencode:ses_abc", ExecutionID: "112bc40e64d7f9b9f28cd647847fb2e2", Started: "2027-01-01T20:00:00Z", State: execution.InFlightNoAnswer}
	h.srv.Status = stubStatusRuns{stubStatus{n: 1}, []execution.InFlightRun{want}}
	st, err := CallStatusDetail(context.Background(), h.socket)
	if err != nil || st.InFlight != 1 || len(st.InFlightRuns) != 1 || st.InFlightRuns[0] != want {
		t.Fatalf("CallStatusDetail = %+v, %v; want the in-flight run list", st, err)
	}
	h.srv.Status = stubStatus{n: 1}
	st, err = CallStatusDetail(context.Background(), h.socket)
	if err != nil || st.InFlight != 1 || len(st.InFlightRuns) != 0 {
		t.Fatalf("an old reporter: %+v, %v", st, err)
	}
}
