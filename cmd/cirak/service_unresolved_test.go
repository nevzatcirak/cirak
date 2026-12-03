package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/execution"
)

// R4-INFLIGHT (#835, option b of the task): an execution that ended unknown with its child GONE still blocks restart/stop (the
// session guard is held; only the operator releases it, D14 Q3), but the refusal and `status` name that class and print the exact
// operator command. A live child keeps the plain refusal. --force still proceeds.

const (
	unresSession = "claudecode:ee47ece4-ff62-423e-9b27-67c9401e5c60"
	unresExec    = "112bc40e64d7f9b9f28cd647847fb2e2"
)

func unresHarness(t *testing.T) *serviceHarness {
	h := newServiceHarness(t)
	markedUserUnit(t, h)
	h.cfg.AdminSocket = filepath.Join(h.base, "admin.sock")
	h.runner.output["systemctl --user is-active cirak.service"] = "active\n"
	return h
}

func TestStopNamesTheUnresolvedExitedClassAndTheOperatorCommand(t *testing.T) {
	h := unresHarness(t)
	h.probeN = 1
	h.probeUnres = []execution.UnresolvedRun{{SessionID: unresSession, ExecutionID: unresExec}}
	if code := runService("stop", nil, h.deps()); code == 0 {
		t.Fatalf("stop proceeded without --force although the guard is held: %s%s", h.out.String(), h.errb.String())
	}
	if h.runner.has("run", "systemctl", "--user", "stop", "cirak.service") {
		t.Fatal("stop ran although an execution is in flight")
	}
	out := h.errb.String() + h.out.String()
	for _, want := range []string{"1 execution(s) in flight", "child has exited", "cirak admin release-guard --session " + unresSession + " --execution " + unresExec + " --ticket <ticket>", "--force"} {
		if !strings.Contains(out, want) {
			t.Errorf("the refusal lacks %q:\n%s", want, out)
		}
	}
}

func TestALiveChildKeepsThePlainRefusalWithoutTheOperatorHelp(t *testing.T) {
	h := unresHarness(t)
	h.probeN = 1 // in flight, nothing listed as exited: the child may be alive
	if code := runService("stop", nil, h.deps()); code == 0 {
		t.Fatal("stop proceeded with a possibly live child")
	}
	out := h.errb.String() + h.out.String()
	if !strings.Contains(out, "1 execution(s) in flight") || strings.Contains(out, "release-guard") || strings.Contains(out, "child has exited") {
		t.Fatalf("a live child got the exited-class help:\n%s", out)
	}
}

func TestForceStillStopsWithAnUnresolvedExitedRun(t *testing.T) {
	h := unresHarness(t)
	h.probeN = 1
	h.probeUnres = []execution.UnresolvedRun{{SessionID: unresSession, ExecutionID: unresExec}}
	if code := runService("stop", []string{"--force"}, h.deps()); code != 0 {
		t.Fatalf("stop --force exited %d: %s%s", code, h.out.String(), h.errb.String())
	}
	if !h.runner.has("run", "systemctl", "--user", "stop", "cirak.service") {
		t.Fatal("--force did not stop the service")
	}
}

func TestStatusNamesTheUnresolvedExitedClass(t *testing.T) {
	h := unresHarness(t)
	h.probeN = 2
	h.probeUnres = []execution.UnresolvedRun{{SessionID: unresSession, ExecutionID: unresExec}}
	if code := runService("status", nil, h.deps()); code != 0 {
		t.Fatalf("status exited %d: %s%s", code, h.out.String(), h.errb.String())
	}
	out := h.out.String()
	for _, want := range []string{"in-flight: 2", "unresolved (child exited): 1 of the in-flight executions", "release-guard --session " + unresSession} {
		if !strings.Contains(out, want) {
			t.Errorf("status lacks %q:\n%s", want, out)
		}
	}
	// without an unresolved list the status line is unchanged
	h2 := unresHarness(t)
	h2.probeN = 1
	if code := runService("status", nil, h2.deps()); code != 0 {
		t.Fatal(code)
	}
	if o := h2.out.String(); !strings.Contains(o, "in-flight: 1") || strings.Contains(o, "unresolved") {
		t.Fatalf("status without the class:\n%s", o)
	}
}
