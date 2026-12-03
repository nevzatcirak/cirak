package main

import (
	"fmt"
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
	for _, want := range []string{"1 execution(s) in flight", "as of the child's exit", "cirak admin release-guard --session " + unresSession + " --execution " + unresExec + " --ticket TICKET", "--force"} {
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
	if !strings.Contains(out, "1 execution(s) in flight") || strings.Contains(out, "release-guard") || strings.Contains(out, "as of the child's exit") {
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

// #846 P2-1: once the operator released the guard the server no longer counts the run in flight (probe answers 0 and lists nothing):
// stop proceeds without --force, and the stale command is gone.
func TestStopProceedsAfterTheOperatorReleasedTheGuard(t *testing.T) {
	h := unresHarness(t)
	h.probeN = 0
	if code := runService("stop", nil, h.deps()); code != 0 {
		t.Fatalf("stop exited %d after the release: %s%s", code, h.out.String(), h.errb.String())
	}
	if !h.runner.has("run", "systemctl", "--user", "stop", "cirak.service") {
		t.Fatal("the service was not stopped")
	}
	if strings.Contains(h.errb.String()+h.out.String(), "release-guard") {
		t.Fatal("a stale release command was printed")
	}
}

// #845 P3-2 / #846 P3-1: ids from the socket are validated against the closed forms before they are printed, and the client prints at
// most ten, whatever the server sent.
func TestUnresolvedIDsAreValidatedAndBoundedByTheClient(t *testing.T) {
	h := unresHarness(t)
	h.probeN = 15
	hostile := []execution.UnresolvedRun{
		{SessionID: "claudecode:ee47ece4-ff62-423e-9b27-67c9401e5c60", ExecutionID: "112bc40e64d7f9b9f28cd647847fb2e2; rm -rf /"},
		{SessionID: "claudecode:EE47ECE4-FF62-423E-9B27-67C9401E5C60", ExecutionID: "112bc40e64d7f9b9f28cd647847fb2e2"},
		{SessionID: "opencode:ses_abc", ExecutionID: "112bc40e64d7f9b9f28cd647847fb2e2"},
		{SessionID: "claudecode:ee47ece4-ff62-423e-9b27-67c9401e5c60\x1b[31m", ExecutionID: "112bc40e64d7f9b9f28cd647847fb2e2"},
		{SessionID: "claudecode:ee47ece4-ff62-423e-9b27-67c9401e5c60\n$(id)", ExecutionID: "112bc40e64d7f9b9f28cd647847fb2e2"},
	}
	good := execution.UnresolvedRun{SessionID: unresSession, ExecutionID: unresExec}
	h.probeUnres = append(hostile, good)
	if code := runService("stop", nil, h.deps()); code == 0 {
		t.Fatal("stop proceeded")
	}
	out := h.errb.String() + h.out.String()
	if n := strings.Count(out, "cirak admin release-guard"); n != 1 {
		t.Fatalf("%d commands printed, want only the one valid entry:\n%s", n, out)
	}
	for _, bad := range []string{"rm -rf", "\x1b", "$(id)", "EE47ECE4", "opencode:ses_abc"} {
		if strings.Contains(out, bad) {
			t.Errorf("an unvalidated id reached the output (%q):\n%s", bad, out)
		}
	}
	// the cap: a server that sends 25 valid entries gets at most ten printed
	h2 := unresHarness(t)
	h2.probeN = 25
	for i := 0; i < 25; i++ {
		h2.probeUnres = append(h2.probeUnres, execution.UnresolvedRun{SessionID: fmt.Sprintf("claudecode:aaaaaaaa-aaaa-4aaa-8aaa-%012d", i), ExecutionID: fmt.Sprintf("%032x", i)})
	}
	if code := runService("stop", nil, h2.deps()); code == 0 {
		t.Fatal("stop proceeded")
	}
	if n := strings.Count(h2.errb.String()+h2.out.String(), "cirak admin release-guard"); n != 10 {
		t.Fatalf("printed %d commands, want the client bound of 10", n)
	}
}
