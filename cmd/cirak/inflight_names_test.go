package main

import (
	"context"
	"fmt"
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
		"started " + started + "; no answer now, and its harness says it is idle",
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
		"started " + started + "; working",
		"--force ends the Bridge's watching",
		"OpenCode run is not aborted and may go on",
		"Claude Code run on this host is sent SIGINT and then SIGTERM",
		"ends with the service, so what it was doing is lost",
		"does not watch it again",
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
	if strings.Contains(out, "; working") || strings.Contains(out, "no answer now") || strings.Contains(out, "its program has ended") {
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
	for _, want := range []string{"opencode:ses_abc123", unresExec, "started " + started + "; no answer now, and its harness says it is idle", "interrupt_execution", "--force", "nothing that works is lost"} {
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

func TestIncompleteInFlightListNeverClaimsNothingThatWorksIsLost(t *testing.T) {
	const started = "2027-01-01T22:15:00Z"
	t.Run("more in flight than listed", func(t *testing.T) {
		h := unresHarness(t)
		h.probeN = 12
		for i := 0; i < 10; i++ {
			h.probeRuns = append(h.probeRuns, execution.InFlightRun{
				SessionID: "opencode:ses_abc", ExecutionID: fmt.Sprintf("%032x", i+1), Started: started, State: execution.InFlightNoAnswer,
			})
		}
		if code := runService("stop", nil, h.deps()); code == 0 {
			t.Fatal("stop proceeded")
		}
		out := h.errb.String() + h.out.String()
		for _, want := range []string{"  and 2 more, not listed", "started " + started + "; no answer now, and its harness says it is idle"} {
			if !strings.Contains(out, want) {
				t.Errorf("output lacks %q:\n%s", want, out)
			}
		}
		if strings.Contains(out, "nothing that works is lost") || strings.Contains(out, "No run is working") {
			t.Errorf("an incomplete list claimed no run is working or nothing is lost:\n%s", out)
		}
	})
	t.Run("an invalid entry is dropped", func(t *testing.T) {
		h := unresHarness(t)
		h.probeN = 2
		h.probeRuns = []execution.InFlightRun{
			{SessionID: "opencode:ses_abc", ExecutionID: unresExec, Started: started, State: execution.InFlightNoAnswer},
			{SessionID: "opencode:ses_abc\n$(id)", ExecutionID: unresExec, Started: started, State: execution.InFlightWorking},
		}
		if code := runService("stop", nil, h.deps()); code == 0 {
			t.Fatal("stop proceeded")
		}
		out := h.errb.String() + h.out.String()
		if !strings.Contains(out, "  and 1 more, not listed") {
			t.Errorf("output lacks the unprinted count:\n%s", out)
		}
		if strings.Contains(out, "nothing that works is lost") || strings.Contains(out, "$(id)") {
			t.Errorf("an invalid entry or a false all-idle claim reached the output:\n%s", out)
		}
	})
}

func TestClaudeNoAnswerSaysItsProgramEndedAndHasNoChatInterruptAdvice(t *testing.T) {
	h := unresHarness(t)
	const started = "2027-01-01T22:15:00Z"
	h.probeN = 1
	h.probeRuns = []execution.InFlightRun{{
		SessionID: unresSession, ExecutionID: unresExec, Started: started, State: execution.InFlightNoAnswer,
	}}
	if code := runService("stop", nil, h.deps()); code == 0 {
		t.Fatal("stop proceeded although a run is in flight")
	}
	out := h.errb.String() + h.out.String()
	for _, want := range []string{
		"started " + started + "; its program has ended and its result is not known",
		"--force", "nothing that works is lost",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("refusal lacks %q:\n%s", want, out)
		}
	}
	for _, not := range []string{"interrupt_execution", "its harness says it is idle"} {
		if strings.Contains(out, not) {
			t.Errorf("a Claude Code no-answer run got %q:\n%s", not, out)
		}
	}
}

func TestMixedInFlightListNamesEachKind(t *testing.T) {
	h := unresHarness(t)
	const started = "2027-01-01T22:15:00Z"
	h.probeN = 3
	h.probeRuns = []execution.InFlightRun{
		{SessionID: "opencode:ses_abc", ExecutionID: "112bc40e64d7f9b9f28cd647847fb2e2", Started: started, State: execution.InFlightNoAnswer},
		{SessionID: unresSession, ExecutionID: "212bc40e64d7f9b9f28cd647847fb2e2", Started: started, State: execution.InFlightNoAnswer},
		{SessionID: "opencode:ses_work", ExecutionID: "312bc40e64d7f9b9f28cd647847fb2e2", Started: started, State: execution.InFlightWorking},
	}
	if code := runService("stop", nil, h.deps()); code == 0 {
		t.Fatal("stop proceeded")
	}
	out := h.errb.String() + h.out.String()
	for _, want := range []string{
		"opencode:ses_abc (execution 112bc40e64d7f9b9f28cd647847fb2e2): started " + started + "; no answer now, and its harness says it is idle",
		unresSession + " (execution 212bc40e64d7f9b9f28cd647847fb2e2): started " + started + "; its program has ended and its result is not known",
		"opencode:ses_work (execution 312bc40e64d7f9b9f28cd647847fb2e2): started " + started + "; working",
		"--force ends the Bridge's watching",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("mixed refusal lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "nothing that works is lost") {
		t.Errorf("a mixed list with a working run claimed nothing that works is lost:\n%s", out)
	}
}

func TestUpgradeGuardPrintsUnresolvedHelpForAClaudeNoAnswer(t *testing.T) {
	const started = "2027-01-01T22:15:00Z"
	h := newUpHarness(t)
	h.buildRelease("v0.3.0", true)
	h.inFlight = 1
	h.inFlightRuns = []execution.InFlightRun{{
		SessionID: unresSession, ExecutionID: unresExec, Started: started, State: execution.InFlightNoAnswer,
	}}
	h.probeUnres = []execution.UnresolvedRun{{SessionID: unresSession, ExecutionID: unresExec}}
	if code := h.run("--from-dir", h.relDir, "--version", "v0.3.0"); code == 0 || h.stopCalls != 0 {
		t.Fatalf("an in-flight upgrade was accepted (exit %d, stop %d):\n%s", code, h.stopCalls, h.all())
	}
	out := h.errb.String()
	for _, want := range []string{
		"started " + started + "; its program has ended and its result is not known",
		"cirak admin release-guard --session " + unresSession + " --execution " + unresExec,
		"--force", "nothing that works is lost",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("upgrade refusal lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "interrupt_execution") {
		t.Errorf("a Claude Code no-answer run got interrupt_execution advice:\n%s", out)
	}
}
