package claudewire

import (
	"os"
	"strings"
	"testing"
)

// RUN-LIMITS: the harness asks the executor for the work limits exactly when the session's rights word is "work".
func TestTheHarnessSaysWorkLimitsForWorkRights(t *testing.T) {
	src, err := os.ReadFile("harness.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(src), `h.ex.RunLimits(rights == "work")`) {
		t.Error("Harness.RunLimits does not ask the executor for the work limits by the rights word")
	}
}

func TestTheHarnessCarriesTheJobLimitsOfTheContextToTheExecutor(t *testing.T) {
	src, err := os.ReadFile("harness.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(src), "claudecode.JobLimitsFrom(ctx)") || !strings.Contains(string(src), "MaxTurns: jl.MaxTurns, MaxMinutes: jl.MaxMinutes") {
		t.Error("Harness.Send does not hand the job limits of the context to the executor")
	}
}
