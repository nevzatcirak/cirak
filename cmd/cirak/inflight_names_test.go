package main

import (
	"context"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/execution"
)

func TestStopNamesANoAnswerRunAndSaysWhatToDo(t *testing.T) {
	h := unresHarness(t)
	const started = "2027-01-01T22:15:00Z"
	h.probeN = 1
	h.probeRuns = []execution.InFlightRun{{
		SessionID: "opencode:ses_abc123", ExecutionID: unresExec, Started: started, State: execution.InFlightNoAnswer,
	}}
	if code := runService("stop", nil, h.deps()); code == 0 {
		t.Fatal("stop proceeded although a run is in flight")
	}
	out := h.errb.String() + h.out.String()
	for _, want := range []string{
		"opencode:ses_abc123", unresExec,
		"no answer since " + started + "; its harness says it is idle",
		"interrupt_execution", "Chat", "--force", "nothing that works is lost",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("refusal lacks %q:\n%s", want, out)
		}
	}
}

func TestStopNamesAWorkingRunAndSaysWhatForceDoes(t *testing.T) {
	h := unresHarness(t)
	const started = "2027-01-01T22:15:00Z"
	h.probeN = 1
	h.probeRuns = []execution.InFlightRun{{
		SessionID: "claudecode:ee47ece4-ff62-423e-9b27-67c9401e5c60", ExecutionID: unresExec, Started: started, State: execution.InFlightWorking,
	}}
	if code := runService("stop", nil, h.deps()); code == 0 {
		t.Fatal("stop proceeded although a run is in flight")
	}
	out := h.errb.String() + h.out.String()
	for _, want := range []string{
		"claudecode:ee47ece4-ff62-423e-9b27-67c9401e5c60", unresExec,
		"working since " + started,
		"--force ends the Bridge's watching",
		"OpenCode run is not aborted and may go on",
		"Claude Code run is sent SIGINT and then SIGTERM",
		"never killed",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("refusal lacks %q:\n%s", want, out)
		}
	}
}

func TestInFlightRunLinesAreValidatedAndBoundedByTheClient(t *testing.T) {
	h := unresHarness(t)
	const started = "2027-01-01T22:15:00Z"
	goodClaude := execution.InFlightRun{SessionID: unresSession, ExecutionID: unresExec, Started: started, State: execution.InFlightWorking}
	goodOpenCode := execution.InFlightRun{SessionID: "opencode:ses_abc", ExecutionID: unresExec, Started: started, State: execution.InFlightNoAnswer}
	hostile := []execution.InFlightRun{
		{SessionID: "opencode:ses_abc\n$(id)", ExecutionID: unresExec, Started: started, State: execution.InFlightWorking},
		{SessionID: "opencode:ses_abc; rm -rf /", ExecutionID: unresExec, Started: started, State: execution.InFlightWorking},
		{SessionID: "opencode:ses_abc", ExecutionID: unresExec + "\x1b", Started: started, State: execution.InFlightWorking},
		{SessionID: "opencode:ses_abc", ExecutionID: unresExec, Started: started + "\n", State: execution.InFlightWorking},
		{SessionID: "opencode:ses_abc", ExecutionID: unresExec, Started: started, State: "running"},
		{SessionID: "claudecode:EE47ECE4-FF62-423E-9B27-67C9401E5C60", ExecutionID: unresExec, Started: started, State: execution.InFlightWorking},
	}
	all := append(hostile, goodClaude, goodOpenCode)
	h.probeN = len(all)
	h.probeRuns = all
	if code := runService("stop", nil, h.deps()); code == 0 {
		t.Fatal("stop proceeded")
	}
	out := h.errb.String() + h.out.String()
	if strings.Contains(out, "$(id)") || strings.Contains(out, "rm -rf") || strings.Contains(out, "\x1b") {
		t.Errorf("an unvalidated value reached the output:\n%s", out)
	}
	if n := strings.Count(out, "execution "+unresExec); n != 2 {
		t.Fatalf("%d valid run lines, want 2:\n%s", n, out)
	}
	if !strings.Contains(out, "opencode:ses_abc") || !strings.Contains(out, unresSession) {
		t.Errorf("a valid run was not printed:\n%s", out)
	}

	h2 := unresHarness(t)
	h2.probeN = 25
	for i := 0; i < 25; i++ {
		h2.probeRuns = append(h2.probeRuns, execution.InFlightRun{
			SessionID: "opencode:ses_abc", ExecutionID: unresExec, Started: started, State: execution.InFlightWorking,
		})
	}
	if code := runService("stop", nil, h2.deps()); code == 0 {
		t.Fatal("stop proceeded")
	}
	if n := strings.Count(h2.errb.String()+h2.out.String(), "(execution "+unresExec+")"); n != 10 {
		t.Fatalf("printed %d run lines, want the client bound of 10", n)
	}
}

func TestOldServerWithoutInFlightRunsPrintsAsToday(t *testing.T) {
	h := unresHarness(t)
	h.probeN = 1
	if code := runService("stop", nil, h.deps()); code == 0 {
		t.Fatal("stop proceeded")
	}
	out := h.errb.String() + h.out.String()
	if !strings.Contains(out, "1 execution(s) in flight; use --force to stop anyway") {
		t.Errorf("the old refusal is gone:\n%s", out)
	}
	if strings.Contains(out, "working since") || strings.Contains(out, "no answer since") {
		t.Errorf("a missing list printed run lines:\n%s", out)
	}
}

func TestUpgradeNamesTheInFlightRunAndKeepsForceAndIfIdle(t *testing.T) {
	const started = "2027-01-01T22:15:00Z"
	run := execution.InFlightRun{SessionID: "opencode:ses_abc123", ExecutionID: unresExec, Started: started, State: execution.InFlightNoAnswer}

	h := newUpHarness(t)
	h.buildRelease("v0.3.0", true)
	h.inFlight = 1
	h.inFlightRuns = []execution.InFlightRun{run}
	if code := h.run("--from-dir", h.relDir, "--version", "v0.3.0"); code == 0 || h.stopCalls != 0 {
		t.Fatalf("an in-flight upgrade was accepted (exit %d, stop %d):\n%s", code, h.stopCalls, h.all())
	}
	for _, want := range []string{"opencode:ses_abc123", unresExec, "no answer since " + started, "interrupt_execution", "--force", "nothing that works is lost"} {
		if !strings.Contains(h.errb.String(), want) {
			t.Errorf("upgrade refusal lacks %q:\n%s", want, h.errb.String())
		}
	}

	hf := newUpHarness(t)
	hf.buildRelease("v0.3.0", true)
	hf.inFlight = 1
	hf.inFlightRuns = []execution.InFlightRun{run}
	if code := hf.run("--from-dir", hf.relDir, "--version", "v0.3.0", "--force"); code != 0 || hf.stopCalls != 1 {
		t.Fatalf("--force was refused or did not stop (exit %d, stop %d):\n%s", code, hf.stopCalls, hf.all())
	}

	hi := newUpHarness(t)
	hi.buildRelease("v0.3.0", true)
	hi.inFlight = 1
	hi.inFlightRuns = []execution.InFlightRun{run}
	d := hi.deps()
	d.releases = func(context.Context) ([]releaseInfo, error) {
		return []releaseInfo{rel("v0.3.0", false, false)}, nil
	}
	if code := runUpgrade([]string{"--if-idle", "--from-dir", hi.relDir}, d); code != 0 || hi.stopCalls != 0 {
		t.Fatalf("--if-idle changed behavior (exit %d, stop %d):\n%s", code, hi.stopCalls, hi.all())
	}
	if !strings.Contains(hi.out.String(), "skipped") || !strings.Contains(hi.out.String(), "opencode:ses_abc123") {
		t.Fatalf("--if-idle did not skip and name the run:\n%s", hi.all())
	}
}
